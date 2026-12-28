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

func runRefusalClaimRound(t *testing.T, project string, seeded []refusalClaimRow, reply func(ids []string) string) refusalClaimRound {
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
	out := refusalClaimRound{surviving: map[string]bool{}}
	for _, row := range seeded {
		id, err := store.Create(ctx, project, memory.Memory{Category: "fact", Content: row.content, Importance: 0.6, Source: "mcp"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		// Scope and links straight onto the row: they are the stored state the
		// replace reads back, and writing them is not what this test is about.
		scope := sql.NullString{String: row.scope, Valid: row.scope != ""}
		if _, err := db.ExecContext(ctx, `UPDATE memories SET scope = ?, source_ref = ? WHERE id = ?`, scope, row.sourceRef, id); err != nil {
			t.Fatalf("stamp %s: %v", id, err)
		}
		out.ids = append(out.ids, id)
		out.fixtures = append(out.fixtures, accountFixture{id: id, content: row.content})
	}
	input := reflectInputFor(t, store, project)
	result, guarded := reflectRoundForTest(t, input, func() string { return reply(out.ids) }, false)
	if len(guarded) != 0 {
		t.Fatalf("the drop guard flagged %+v, so the round is not the supersession under test", guarded)
	}
	out.section = accountingSection(t, input, result, guarded, false, false)
	projectMems, globalMems := splitByScope(result.Memories)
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
		name    string
		rows    []refusalClaimRow
		reply   func(ids []string) string
		header  string
		line    string
		refused []int // the seeded rows the refusal keeps, in line order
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
			var lineIDs []string
			for _, n := range tc.refused {
				lineIDs = append(lineIDs, out.ids[n])
			}
			assertAccountsFor(t, out.section, out.fixtures, lineIDs, nil, nil, nil)
			if want := fmt.Sprintf("%s%d):", tc.header, len(tc.rows)); !strings.Contains(out.section, want) {
				t.Errorf("the section does not report %q", want)
			}
			if want := "  " + tokenList(lineIDs) + " <- " + tc.line; !strings.Contains(out.section, want) {
				t.Errorf("the refusal line is not %q", want)
			}
			for _, absent := range []string{"Dropped (0,", "Rewrites (0)", "Merges (0)", "Deleted (0)", "Kept verbatim: 0"} {
				if !strings.Contains(out.section, absent) {
					t.Errorf("the section does not report %q, but the apply wrote and deleted nothing", absent)
				}
			}

			// And the rows the accounting says survive are the rows that did.
			reported := append([]string(nil), lineIDs...)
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
