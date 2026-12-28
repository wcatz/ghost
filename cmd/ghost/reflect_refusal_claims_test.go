package main

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

// #2375: a superseded drop hands its row to the successor's emission
// (replacedIDsFor), so the replace folds that row's scope and decision links into
// the successor's and refuses the emission when they do not agree or fit, keeping
// every row it claims. The dry run's accounting checked merges only, over their
// own ids, and reported the keep, rewrite or merge as written and the dropped row
// as deleted — while --apply refused it and deleted nothing. These rounds run the
// real LLM tier, print the accounting, apply through the real write boundary
// with the claims the command passes, and compare the two.

type refusalClaimRow struct {
	content   string
	scope     string
	sourceRef string
}

type refusalClaimRound struct {
	ids       []string
	fixtures  []accountFixture
	section   string
	applied   reflectionApplied
	surviving map[string]bool
}

func seedRefusalClaimRows(t *testing.T, project string, seeded []refusalClaimRow) (*memory.Store, []string) {
	t.Helper()
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	var ids []string
	for _, row := range seeded {
		id, err := store.Create(ctx, project, memory.Memory{Category: "fact", Content: row.content, Importance: 0.6, Source: "mcp"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		// Scope and links straight onto the row: they are the stored state the
		// replace reads back, and writing them is not what these tests are about.
		scope := sql.NullString{String: row.scope, Valid: row.scope != ""}
		if _, err := db.ExecContext(ctx, `UPDATE memories SET scope = ?, source_ref = ? WHERE id = ?`, scope, row.sourceRef, id); err != nil {
			t.Fatalf("stamp %s: %v", id, err)
		}
		ids = append(ids, id)
	}
	return store, ids
}

func runRefusalClaimRound(t *testing.T, project string, seeded []refusalClaimRow, reply func(ids []string) string) refusalClaimRound {
	t.Helper()
	store, ids := seedRefusalClaimRows(t, project, seeded)
	ctx := context.Background()
	out := refusalClaimRound{ids: ids, surviving: map[string]bool{}}
	for i, row := range seeded {
		out.fixtures = append(out.fixtures, accountFixture{id: ids[i], content: row.content})
	}
	input := reflectInputFor(t, store, project)
	result, guarded := reflectRoundForTest(t, input, func() string { return reply(out.ids) }, false)
	if len(guarded) != 0 {
		t.Fatalf("the drop guard flagged %+v, so the round is not the supersession under test", guarded)
	}
	out.section = accountingSection(t, input, result, guarded, false, false)
	projectMems, globalMems := splitByScope(result.Memories)
	clampReflectMemories(projectMems)
	clampReflectMemories(globalMems)
	var err error
	if out.applied, err = applyReflection(ctx, store, project, projectMems, globalMems, "", false, replacedIDsFor(&result), nil); err != nil {
		t.Fatalf("applyReflection: %v", err)
	}
	after, err := store.GetAll(ctx, project, -1)
	if err != nil {
		t.Fatalf("GetAll after apply: %v", err)
	}
	for _, m := range after {
		out.surviving[m.ID] = true
	}
	return out
}

func decisionLinkRef(from, n int) string {
	links := make([]string, 0, n)
	for i := from; i < from+n; i++ {
		links = append(links, fmt.Sprintf("%s%032X", decisionLinkPrefix, i))
	}
	return strings.Join(links, ",")
}

func TestReflectAccountingRefusesWhatTheApplyRefusesForASupersededDrop(t *testing.T) {
	const (
		staging    = `{"environment":"staging"}`
		production = `{"environment":"production"}`
		droppedRow = "the ledger syncs from the relay export staging directory"
		keptRow    = "the ledger syncs from the relay export directory"
		siblingRow = "the relay writes the export directory for the ledger"
		rewritten  = "the ledger syncs from the relay export staging directory nightly"
		merged     = "the ledger syncs from the relay export staging directory the relay writes"
	)
	scopeHeader := "Refused because the sources' scopes disagree ("
	overflowHeader := "Refused because the merge folds more decision links than one source_ref can hold ("
	cases := []struct {
		name     string
		rows     []refusalClaimRow
		reply    func(ids []string) string
		header   string
		line     string
		refused  []int // the seeded rows the refusal names, in line order
		carriers []int // unnamed twin rows carrying the refused emission's clamped text
	}{
		{
			name: "keep plus superseded drop, scopes disagree",
			rows: []refusalClaimRow{{content: droppedRow, scope: staging}, {content: keptRow, scope: production}},
			reply: func(ids []string) string {
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["keep %s","drop %s reason: superseded by %s"]}`, ids[1], ids[0], ids[1])
			},
			header: scopeHeader, line: "the keep is refused because its sources' scopes disagree", refused: []int{1, 0},
		},
		{
			name: "keep plus superseded drop, decision links overflow",
			rows: []refusalClaimRow{{content: droppedRow, sourceRef: decisionLinkRef(0, 7)}, {content: keptRow, sourceRef: decisionLinkRef(7, 7)}},
			reply: func(ids []string) string {
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["keep %s","drop %s reason: superseded by %s"]}`, ids[1], ids[0], ids[1])
			},
			header: overflowHeader, line: "the keep folds 14 decision links", refused: []int{1, 0},
		},
		{
			name: "rewrite plus superseded drop, scopes disagree",
			rows: []refusalClaimRow{{content: droppedRow, scope: staging}, {content: keptRow, scope: production}},
			reply: func(ids []string) string {
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["rewrite %s -> %s","drop %s reason: superseded by %s"]}`, ids[1], rewritten, ids[0], ids[1])
			},
			header: scopeHeader, line: "the rewrite is refused because its sources' scopes disagree", refused: []int{1, 0},
		},
		{
			name: "merge plus a superseded drop beyond its ids, scopes disagree",
			rows: []refusalClaimRow{{content: droppedRow, scope: staging}, {content: keptRow, scope: production}, {content: siblingRow, scope: production}},
			reply: func(ids []string) string {
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["merge %s,%s -> %s","drop %s reason: superseded by %s"]}`, ids[1], ids[2], merged, ids[0], ids[1])
			},
			header: scopeHeader, line: "the merge is refused because its sources' scopes disagree", refused: []int{1, 2, 0},
		},
		{
			name: "scope-refused rewrite with clamped text twin preserves carrier in dry run and apply",
			rows: func() []refusalClaimRow {
				oversized := strings.Repeat(rewritten+" ", 130)
				clamped, _ := memory.ClampContent(oversized)
				return []refusalClaimRow{
					{content: droppedRow, scope: staging},
					{content: keptRow, scope: production},
					{content: clamped},
				}
			}(),
			reply: func(ids []string) string {
				oversized := strings.Repeat(rewritten+" ", 130)
				return fmt.Sprintf(`{"learned_context":"ctx","ops":["rewrite %s -> %s","drop %s reason: superseded by %s"]}`, ids[1], oversized, ids[0], ids[1])
			},
			header: scopeHeader, line: "the rewrite is refused because its sources' scopes disagree", refused: []int{1, 0}, carriers: []int{2},
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := runRefusalClaimRound(t, fmt.Sprintf("refusal%d", i), tc.rows, tc.reply)
			t.Logf("section:\n%s", out.section)

			// The ground truth: the apply refused the emission and kept every row.
			drops := out.applied.ProjectDropped
			if drops.Scope+drops.Overflow != 1 || drops.RefusalKept != len(tc.rows) || out.applied.Deleted != 0 {
				t.Fatalf("apply dropped %+v and deleted %d, want one refusal keeping all %d rows and nothing deleted — the fixture is not the refusal under test",
					drops, out.applied.Deleted, len(tc.rows))
			}
			for _, id := range out.ids {
				if !out.surviving[id] {
					t.Fatalf("the apply removed %s, want every claimed row kept", id)
				}
			}

			// The accounting says the same thing: one refusal line naming every row
			// the apply kept, and no row reported dropped, kept, rewritten or deleted.
			var lineIDs, carrierIDs []string
			for _, n := range tc.refused {
				lineIDs = append(lineIDs, out.ids[n])
			}
			for _, n := range tc.carriers {
				carrierIDs = append(carrierIDs, out.ids[n])
			}
			allKeptIDs := append(append([]string(nil), lineIDs...), carrierIDs...)
			assertAccountsFor(t, out.section, out.fixtures, allKeptIDs, nil, nil, nil)
			if want := fmt.Sprintf("%s%d):", tc.header, len(tc.rows)); !strings.Contains(out.section, want) {
				t.Errorf("the section does not report %q", want)
			}
			if want := "  " + tokenList(lineIDs) + " <- " + tc.line; !strings.Contains(out.section, want) {
				t.Errorf("the refusal line is not %q", want)
			}
			if len(carrierIDs) > 0 {
				if want := ", and so is " + tokenList(carrierIDs) + ", which already carries the "; !strings.Contains(out.section, want) {
					t.Errorf("the refusal line does not list carriers %q", want)
				}
			}
			for _, absent := range []string{"Dropped (0,", "Rewrites (0)", "Merges (0)", "Deleted (0)", "Kept verbatim: 0"} {
				if !strings.Contains(out.section, absent) {
					t.Errorf("the section does not report %q, but the apply wrote and deleted nothing", absent)
				}
			}

			// And the rows the accounting says survive are the rows that did.
			reported := append([]string(nil), allKeptIDs...)
			var live []string
			for id := range out.surviving {
				live = append(live, id)
			}
			sort.Strings(reported)
			sort.Strings(live)
			if strings.Join(reported, ",") != strings.Join(live, ",") {
				t.Errorf("the accounting keeps %v, the apply left %v", reported, live)
			}
		})
	}
}

// A refusal whose sources another line already lists accounts only for the row
// holding its text, so its line opens with that row rather than with no id.
func TestReflectAccountingRefusalLineWithOnlyACarrierNamesIt(t *testing.T) {
	const (
		srcA = "CAFE00000000000000000000000000A7"
		srcB = "CAFE00000000000000000000000000B7"
		twin = "CAFE00000000000000000000000000C7"
		text = "the relay export path, second wording"
	)
	ids := []string{srcA, srcB}
	section := accountingSection(t, reflection.ReflectionInput{ProjectName: "ledger", ExistingMemories: []memory.Memory{
		{ID: srcA, Category: "fact", Content: "staging relay export path", Scope: map[string]string{"environment": "staging"}},
		{ID: srcB, Category: "fact", Content: "production relay export path", Scope: map[string]string{"environment": "production"}},
		{ID: twin, Category: "fact", Content: text},
	}}, reflection.ReflectionResult{Memories: []reflection.ReflectMemory{
		{Category: "fact", Content: "the relay export path, first wording", SourceIDs: ids},
		{Category: "fact", Content: text, SourceIDs: ids},
	}}, nil, false, false)

	if want := "sources' scopes disagree (3):"; !strings.Contains(section, want) {
		t.Errorf("the section does not report %q:\n%s", want, section)
	}
	var line string
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "  "+twin+" <- ") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no refusal line opens with the carrier %s:\n%s", twin, section)
	}
	for _, want := range []string{"staging", "production", "kept unchanged, already carrying the merge's text"} {
		if !strings.Contains(line, want) {
			t.Errorf("the carrier's line lacks %q: %s", want, line)
		}
	}
}

// A refused output's text twin is kept only while nothing else in the round takes
// it. When a surviving operation merges it, rewrites it, or keeps it while
// superseding another row, the dry run lists that operation and the apply writes
// it, with promotion on and off. The apply gets the corpus the round read, as
// runReflect passes it: with a nil corpus the concurrent-edit guard is off and
// the disagreement this pins cannot show.
func TestReflectAccountingAgreesWithTheApplyOverARefusedOutputsTwin(t *testing.T) {
	const (
		staging    = `{"environment":"staging"}`
		production = `{"environment":"production"}`
		twinText   = "the export job runs nightly across all projects"
		olderText  = "the export job runs nightly"
		// Every word of the twin, without a phrase that makes the output global.
		projectText = "the export job runs nightly for projects across the fleet, all of them"
		globalText  = "the export job runs nightly across all projects after the backup"
	)
	const srcA, srcB, twin, older = 0, 1, 2, 3
	refusals := map[string]func(rows []refusalClaimRow){
		"scopes disagree": func(rows []refusalClaimRow) {
			rows[srcA].scope, rows[srcB].scope = staging, production
		},
		"decision links overflow": func(rows []refusalClaimRow) {
			rows[srcA].sourceRef, rows[srcB].sourceRef = decisionLinkRef(0, 7), decisionLinkRef(7, 7)
		},
	}
	ops := []struct {
		name    string
		ops     func(ids []string) []string
		removed []int
	}{
		{"keep superseding a row", func(ids []string) []string {
			return []string{"keep " + ids[twin], "drop " + ids[older] + " reason: superseded by " + ids[twin]}
		}, []int{older}},
		{"merge into a project output", func(ids []string) []string {
			return []string{"merge " + ids[twin] + "," + ids[older] + " -> " + projectText}
		}, []int{twin, older}},
		{"merge into a global output", func(ids []string) []string {
			return []string{"merge " + ids[twin] + "," + ids[older] + " -> " + globalText}
		}, []int{twin, older}},
		{"rewrite", func(ids []string) []string {
			return []string{"rewrite " + ids[twin] + " -> " + projectText}
		}, []int{twin}},
		{"not mentioned", func([]string) []string { return nil }, nil},
	}
	for refusal, stamp := range refusals {
		for _, op := range ops {
			for _, promote := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/promote=%v", refusal, op.name, promote), func(t *testing.T) {
					rows := []refusalClaimRow{
						{content: "the export runs nightly across projects"}, {content: "the job runs across all projects"},
						{content: twinText}, {content: olderText}, {content: "the relay keeps its own log"},
					}
					stamp(rows)
					const project = "twinround"
					store, ids := seedRefusalClaimRows(t, project, rows)
					ctx := context.Background()
					input := reflectInputFor(t, store, project)
					result, guarded := reflectRoundForTest(t, input, func() string {
						lines := append([]string{"merge " + ids[srcA] + "," + ids[srcB] + " -> " + twinText}, op.ops(ids)...)
						return `{"learned_context":"ctx","ops":["` + strings.Join(lines, `","`) + `"]}`
					}, false)
					if len(guarded) != 0 {
						t.Fatalf("the drop guard flagged %+v, so the round is not the one under test", guarded)
					}
					projectMems, globalMems := splitByScope(result.Memories)
					if len(globalMems) == 0 {
						t.Fatal("the refused merge is not a cross-project candidate, so promotion is not exercised")
					}

					acc := reflection.AccountInputs(input, result, guarded)
					var reported []string
					for _, m := range acc.Merges {
						reported = append(reported, m.IDs...)
					}
					for _, r := range acc.Rewrites {
						reported = append(reported, r.ID)
					}
					for _, d := range acc.Drops {
						reported = append(reported, d.ID)
					}
					for _, d := range acc.Deleted {
						reported = append(reported, d.ID)
					}

					var fed []memory.CorpusRow
					for _, m := range input.ExistingMemories {
						fed = append(fed, memory.CorpusRow{
							ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
							Category: m.Category, Importance: m.Importance, Tags: m.Tags,
						})
					}
					applied, err := applyReflection(ctx, store, project, projectMems, globalMems, "", promote, replacedIDsFor(&result), fed)
					if err != nil {
						t.Fatalf("applyReflection: %v", err)
					}
					drops := applied.ProjectDropped
					if g := applied.GlobalDropped; drops.Total()+g.Total() != 1 || g.Scope+g.Overflow != 1 {
						t.Errorf("dropped project=%+v global=%+v, want only the refused merge", drops, g)
					}

					after, err := store.GetAll(ctx, project, -1)
					if err != nil {
						t.Fatalf("GetAll after apply: %v", err)
					}
					live := make(map[string]bool, len(after))
					for _, m := range after {
						live[m.ID] = true
					}
					var want, removed []string
					for _, n := range op.removed {
						want = append(want, ids[n])
					}
					for _, id := range ids {
						if !live[id] {
							removed = append(removed, id)
						}
					}
					for _, list := range [][]string{want, reported, removed} {
						sort.Strings(list)
					}
					if strings.Join(removed, ",") != strings.Join(want, ",") {
						t.Errorf("the apply removed %v, want %v", removed, want)
					}
					if strings.Join(reported, ",") != strings.Join(removed, ",") {
						t.Errorf("the accounting reports %v removed, the apply removed %v", reported, removed)
					}
				})
			}
		}
	}
}
