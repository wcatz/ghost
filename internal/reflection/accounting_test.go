package reflection

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestClaimedRowsClaimsRestatedRowsBeforeTextReuse pins the accounting mirror of
// the store's reuse order: a kept emission claims the row it restates by id
// before text-keyed reuse runs for the rest, so the two agree on which candidate
// ids survive and which are reported deleted.
func TestClaimedRowsClaimsRestatedRowsBeforeTextReuse(t *testing.T) {
	input := []memory.Memory{
		{ID: "a1", Category: "fact", Content: "same text", CreatedAt: "2026-01-01 00:00:00"},
		{ID: "a2", Category: "fact", Content: "same text", CreatedAt: "2026-01-02 00:00:00"},
		{ID: "a3", Category: "preference", Content: "same text", CreatedAt: "2026-01-03 00:00:00"},
		{ID: "a4", Category: "fact", Content: "same text", CreatedAt: "2026-01-04 00:00:00"},
	}
	emitted := []emission{
		{content: "same text", category: "fact"},
		{content: "same text", category: "fact", restates: "a4"},
	}
	claimed := claimedRows(input, emitted)
	if !claimed[memIDKey("a1")] || !claimed[memIDKey("a4")] ||
		claimed[memIDKey("a2")] || claimed[memIDKey("a3")] {
		t.Errorf("claimedRows = %v, want a1 and a4 claimed and a2, a3 left for deletion", claimed)
	}
}

// TestClaimedRowsPrefersOwnSourceRowBeforeTextReuse pins the next step of the
// store's reuse order: an emission takes a row among the sources it names
// before falling back to the category-or-oldest pick from every row with the
// same text.
func TestClaimedRowsPrefersOwnSourceRowBeforeTextReuse(t *testing.T) {
	input := []memory.Memory{
		{ID: "a1", Category: "fact", Content: "same text", CreatedAt: "2026-01-01 00:00:00"},
		{ID: "a2", Category: "fact", Content: "same text", CreatedAt: "2026-01-02 00:00:00"},
		{ID: "a3", Category: "fact", Content: "other text", CreatedAt: "2026-01-03 00:00:00"},
	}
	emitted := []emission{
		{content: "same text", category: "fact", replaces: []string{"a2", "a3"}},
	}
	claimed := claimedRows(input, emitted)
	if !claimed[memIDKey("a2")] || claimed[memIDKey("a1")] || claimed[memIDKey("a3")] {
		t.Errorf("claimedRows = %v, want only a2 claimed: it is the emission's own source with the same text", claimed)
	}
}

// decisionLinks is n distinct decision links joined the way a consolidation
// successor stores them, starting at from so two rows can carry disjoint sets.
func decisionLinks(from, n int) string {
	links := make([]string, 0, n)
	for i := from; i < from+n; i++ {
		links = append(links, fmt.Sprintf("decision:%032X", i))
	}
	return strings.Join(links, ",")
}

// A merge whose sources fold more decision links than one source_ref can hold is
// refused at the write with every source kept, so the accounting lists it in its
// own bucket with the link count and the bound, and not under Merges. The
// replace asks the overflow before the scopes, so a merge that would fail both
// is listed as an overflow and only as one; a merge under the bound is still a
// merge. A row the merge does not name whose text is already the merge's text is
// kept by the replace too (memory.EmissionClaimsRow), so the refusal line owns
// it even though the response dropped it.
func TestAccountInputsListsALinkOverflowAsTheApplyRefusesIt(t *testing.T) {
	const (
		overText = "the consumer and the retry path both use the measured option"
		okText   = "the queue drains on shutdown"
	)
	rows := []memory.Memory{
		{ID: "CAFE0000000000000000000000000001", Category: "fact", Content: "the consumer uses the measured option",
			SourceRef: decisionLinks(0, 7), Scope: map[string]string{"environment": "production"}},
		{ID: "CAFE0000000000000000000000000002", Category: "fact", Content: "the retry path uses the measured option",
			SourceRef: decisionLinks(7, 7), Scope: map[string]string{"environment": "staging"}},
		{ID: "CAFE0000000000000000000000000003", Category: "fact", Content: "the queue drains on shutdown, always",
			SourceRef: decisionLinks(14, 1)},
		{ID: "CAFE0000000000000000000000000004", Category: "fact", Content: "the queue drains before it stops",
			SourceRef: decisionLinks(15, 1)},
		{ID: "CAFE0000000000000000000000000005", Category: "fact", Content: overText},
	}
	input := ReflectionInput{ProjectName: "queue", ExistingMemories: rows}
	result := ReflectionResult{
		Memories: []ReflectMemory{
			{Category: "fact", Content: overText, Importance: 0.6},
			{Category: "fact", Content: okText, Importance: 0.6},
		},
		Merges: []Merge{
			{IDs: []string{rows[0].ID, rows[1].ID}, Text: overText},
			{IDs: []string{rows[2].ID, rows[3].ID}, Text: okText},
		},
		Drops: []Drop{{ID: rows[4].ID, Reason: "obsolete"}},
	}

	// The fixture has to be the case under test by the write's own rule, or the
	// assertions below are about a merge the apply would write.
	links, over := memory.DecisionLinksOverflow([]string{rows[0].SourceRef, rows[1].SourceRef})
	if !over || links != 14 {
		t.Fatalf("fixture: the first merge folds %d links, over=%v; want 14 and over the bound", links, over)
	}
	if _, err := memory.FoldSourceScopes([]memory.SourceScope{{ID: rows[0].ID, Scope: rows[0].Scope}, {ID: rows[1].ID, Scope: rows[1].Scope}}); !memory.IsScopeConflict(err) {
		t.Fatalf("fixture: the first merge's scopes agree (%v), so it does not test the order", err)
	}

	acc := AccountInputs(input, result, nil)
	if len(acc.LinkOverflows) != 1 {
		t.Fatalf("LinkOverflows = %+v, want the one overflowing merge", acc.LinkOverflows)
	}
	got := acc.LinkOverflows[0]
	if strings.Join(got.IDs, ",") != rows[0].ID+","+rows[1].ID || got.Links != 14 || got.Bound != memory.MaxSourceRefLen {
		t.Errorf("LinkOverflows[0] = %+v, want both sources, 14 links and the %d-byte bound", got, memory.MaxSourceRefLen)
	}
	if strings.Join(got.Carriers, ",") != rows[4].ID {
		t.Errorf("LinkOverflows[0].Carriers = %v, want the text twin %s the replace keeps", got.Carriers, rows[4].ID)
	}
	if len(acc.Drops) != 0 {
		t.Errorf("Drops = %+v: the replace keeps the twin when it drops the merge, so no drop line describes it", acc.Drops)
	}
	if len(acc.ScopeRefusals) != 0 {
		t.Errorf("ScopeRefusals = %+v: the replace drops the overflow before it folds the scopes, so the merge is listed once", acc.ScopeRefusals)
	}
	if len(acc.Merges) != 1 || strings.Join(acc.Merges[0].IDs, ",") != rows[2].ID+","+rows[3].ID {
		t.Errorf("Merges = %+v, want only the merge under the bound", acc.Merges)
	}
	if len(acc.Kept)+len(acc.Passed)+len(acc.Deleted) != 0 {
		t.Errorf("kept %v, passed %v, deleted %+v: every input is owned by a line", acc.Kept, acc.Passed, acc.Deleted)
	}
}

// supersededDrop is what the op parser records for `drop <dropped> reason:
// superseded by <successor>`: the drop, and the synthetic replacement carrying
// the successor's text, which is the claim the apply's ReplacesIDs hand to the
// successor (ReplacedIDs).
func supersededDrop(dropped, successor memory.Memory, successorText string) ([]Drop, []Replacement) {
	return []Drop{{ID: dropped.ID, Reason: "superseded by", Successor: successor.ID}},
		[]Replacement{{ID: dropped.ID, Text: successorText}}
}

// #2375: the replace refuses an emission over every row it claims — the row it
// restates, its own sources, and every row a superseded drop hands to it — and
// keeps all of them. The dry run's accounting checked merges only, over the
// merge's own ids, so a keep, rewrite or merge that a superseded drop pushed
// into a scope conflict or a link overflow was reported as kept, rewritten or
// merged with the drop deleted, while the apply refused it and deleted nothing.
func TestAccountInputsRefusesASurvivorItsSupersededDropConflicts(t *testing.T) {
	staging := map[string]string{"environment": "staging"}
	production := map[string]string{"environment": "production"}
	dropped := memory.Memory{ID: "CAFE00000000000000000000000000A1", Category: "fact",
		Content: "the ledger syncs from the relay export staging directory", Scope: staging}
	successor := memory.Memory{ID: "CAFE00000000000000000000000000B2", Category: "fact",
		Content: "the ledger syncs from the relay export directory", Scope: production}
	sibling := memory.Memory{ID: "CAFE00000000000000000000000000C3", Category: "fact",
		Content: "the relay writes the export directory for the ledger", Scope: production}
	const rewritten = "the ledger syncs nightly from the relay export directory"
	const merged = "the ledger syncs from the export directory the relay writes"

	type want struct {
		scope, overflow []string
		links           int
	}
	cases := []struct {
		name   string
		rows   []memory.Memory
		result func() ReflectionResult
		want   want
	}{
		{
			name: "keep plus superseded drop, scopes disagree",
			rows: []memory.Memory{dropped, successor},
			result: func() ReflectionResult {
				drops, repl := supersededDrop(dropped, successor, successor.Content)
				return ReflectionResult{
					Memories:     []ReflectMemory{{Category: "fact", Content: successor.Content, RestatesID: successor.ID}},
					Kept:         []string{successor.ID},
					Drops:        drops,
					Replacements: repl,
				}
			},
			want: want{scope: []string{successor.ID, dropped.ID}},
		},
		{
			name: "keep plus superseded drop, decision links overflow",
			rows: func() []memory.Memory {
				d, s := dropped, successor
				d.Scope, s.Scope = nil, nil
				d.SourceRef, s.SourceRef = decisionLinks(0, 7), decisionLinks(7, 7)
				return []memory.Memory{d, s}
			}(),
			result: func() ReflectionResult {
				drops, repl := supersededDrop(dropped, successor, successor.Content)
				return ReflectionResult{
					Memories:     []ReflectMemory{{Category: "fact", Content: successor.Content, RestatesID: successor.ID}},
					Kept:         []string{successor.ID},
					Drops:        drops,
					Replacements: repl,
				}
			},
			want: want{overflow: []string{successor.ID, dropped.ID}, links: 14},
		},
		{
			name: "rewrite plus superseded drop, scopes disagree",
			rows: []memory.Memory{dropped, successor},
			result: func() ReflectionResult {
				drops, repl := supersededDrop(dropped, successor, rewritten)
				return ReflectionResult{
					Memories:     []ReflectMemory{{Category: "fact", Content: rewritten, SourceIDs: []string{successor.ID}}},
					Drops:        drops,
					Replacements: append([]Replacement{{ID: successor.ID, Text: rewritten}}, repl...),
				}
			},
			want: want{scope: []string{successor.ID, dropped.ID}},
		},
		{
			name: "merge plus a superseded drop beyond its ids, scopes disagree",
			rows: []memory.Memory{dropped, successor, sibling},
			result: func() ReflectionResult {
				drops, repl := supersededDrop(dropped, successor, merged)
				ids := []string{successor.ID, sibling.ID}
				return ReflectionResult{
					Memories:     []ReflectMemory{{Category: "fact", Content: merged, SourceIDs: ids}},
					Merges:       []Merge{{IDs: ids, Text: merged}},
					Drops:        drops,
					Replacements: repl,
				}
			},
			want: want{scope: []string{successor.ID, sibling.ID, dropped.ID}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			acc := AccountInputs(ReflectionInput{ProjectName: "ledger", ExistingMemories: tc.rows}, tc.result(), nil)
			var scope, overflow []string
			for _, r := range acc.ScopeRefusals {
				scope = append(scope, r.IDs...)
			}
			links := 0
			for _, r := range acc.LinkOverflows {
				overflow = append(overflow, r.IDs...)
				overflow = append(overflow, r.Carriers...)
				links = r.Links
			}
			if strings.Join(scope, ",") != strings.Join(tc.want.scope, ",") {
				t.Errorf("ScopeRefusals name %v, want %v: the replace folds every claimed row's scope and keeps them all", scope, tc.want.scope)
			}
			if strings.Join(overflow, ",") != strings.Join(tc.want.overflow, ",") || links != tc.want.links {
				t.Errorf("LinkOverflows name %v with %d links, want %v with %d", overflow, links, tc.want.overflow, tc.want.links)
			}
			if len(acc.Merges)+len(acc.Rewrites)+len(acc.Drops)+len(acc.Kept)+len(acc.Passed)+len(acc.Deleted) != 0 {
				t.Errorf("merges %+v, rewrites %+v, drops %+v, kept %v, passed %v, deleted %+v: the refused emission's rows belong to its refusal line alone",
					acc.Merges, acc.Rewrites, acc.Drops, acc.Kept, acc.Passed, acc.Deleted)
			}
		})
	}
}

// The control for the test above: the same keep and superseded drop with scopes
// that agree and links that fit is written, so the accounting still reports the
// keep and the drop rather than refusing every survivor that carries a drop.
func TestAccountInputsKeepsASupersessionWhoseClaimsAgree(t *testing.T) {
	scope := map[string]string{"environment": "production"}
	dropped := memory.Memory{ID: "CAFE00000000000000000000000000D4", Category: "fact",
		Content: "the ledger syncs from the relay export staging directory", Scope: scope, SourceRef: decisionLinks(0, 3)}
	successor := memory.Memory{ID: "CAFE00000000000000000000000000E5", Category: "fact",
		Content: "the ledger syncs from the relay export directory", Scope: scope, SourceRef: decisionLinks(3, 3)}
	drops, repl := supersededDrop(dropped, successor, successor.Content)
	acc := AccountInputs(ReflectionInput{ProjectName: "ledger", ExistingMemories: []memory.Memory{dropped, successor}}, ReflectionResult{
		Memories:     []ReflectMemory{{Category: "fact", Content: successor.Content, RestatesID: successor.ID}},
		Kept:         []string{successor.ID},
		Drops:        drops,
		Replacements: repl,
	}, nil)
	if len(acc.ScopeRefusals)+len(acc.LinkOverflows) != 0 {
		t.Errorf("scope refusals %+v, overflows %+v: the claims agree and fit, so the replace writes the keep", acc.ScopeRefusals, acc.LinkOverflows)
	}
	if len(acc.Drops) != 1 || acc.Drops[0].ID != dropped.ID || strings.Join(acc.Kept, ",") != successor.ID {
		t.Errorf("drops %+v, kept %v; want %s dropped and %s kept", acc.Drops, acc.Kept, dropped.ID, successor.ID)
	}
}

// A scope-refused emission whose clamped text matches an unnamed input row
// keeps that twin in the replace too; AccountInputs must record it
// on AccountScopeRefusal.Carriers (never indexing LinkOverflows) and match
// twins against the clamped emission text just as the apply does.
func TestAccountInputsScopeRefusalRecordsClampedTextTwinCarrier(t *testing.T) {
	staging := map[string]string{"environment": "staging"}
	production := map[string]string{"environment": "production"}
	oversized := strings.Repeat("the ledger syncs from the relay export directory ", 220)
	clampedText, wasClamped := memory.ClampContent(oversized)
	if !wasClamped {
		t.Fatalf("fixture: %d bytes was not clamped above %d", len(oversized), memory.MaxContentLen)
	}
	srcA := memory.Memory{ID: "CAFE00000000000000000000000000F1", Category: "fact", Content: "staging relay export path", Scope: staging}
	srcB := memory.Memory{ID: "CAFE00000000000000000000000000F2", Category: "fact", Content: "production relay export path", Scope: production}
	twin := memory.Memory{ID: "CAFE00000000000000000000000000F3", Category: "fact", Content: clampedText}

	acc := AccountInputs(ReflectionInput{
		ProjectName:      "ledger",
		ExistingMemories: []memory.Memory{srcA, srcB, twin},
	}, ReflectionResult{
		Memories: []ReflectMemory{{Category: "fact", Content: oversized, SourceIDs: []string{srcA.ID, srcB.ID}}},
		Merges:   []Merge{{IDs: []string{srcA.ID, srcB.ID}, Text: oversized}},
	}, nil)

	if len(acc.LinkOverflows) != 0 {
		t.Fatalf("LinkOverflows = %+v, want none", acc.LinkOverflows)
	}
	if len(acc.ScopeRefusals) != 1 {
		t.Fatalf("ScopeRefusals = %+v, want 1", acc.ScopeRefusals)
	}
	got := acc.ScopeRefusals[0]
	if strings.Join(got.IDs, ",") != srcA.ID+","+srcB.ID {
		t.Errorf("ScopeRefusals[0].IDs = %v, want [%s %s]", got.IDs, srcA.ID, srcB.ID)
	}
	if strings.Join(got.Carriers, ",") != twin.ID {
		t.Errorf("ScopeRefusals[0].Carriers = %v, want [%s]", got.Carriers, twin.ID)
	}
	if len(acc.Merges)+len(acc.Rewrites)+len(acc.Drops)+len(acc.Kept)+len(acc.Passed)+len(acc.Deleted) != 0 {
		t.Errorf("unexpected non-refusal buckets: merges=%+v rewrites=%+v drops=%+v kept=%v passed=%v deleted=%+v",
			acc.Merges, acc.Rewrites, acc.Drops, acc.Kept, acc.Passed, acc.Deleted)
	}
}

// Two refused emissions can claim the same rows. The first line lists them, so
// the second has only the row holding its text left to account for: that row must
// not fall through to a drop or pass-through line, and the line still states
// every disagreeing scope rather than the scopes of the ids it happens to list.
func TestAccountInputsScopeRefusalWithOnlyACarrierLeftKeepsItsLine(t *testing.T) {
	staging := map[string]string{"environment": "staging"}
	production := map[string]string{"environment": "production"}
	srcA := memory.Memory{ID: "CAFE00000000000000000000000000A6", Category: "fact", Content: "staging relay export path", Scope: staging}
	srcB := memory.Memory{ID: "CAFE00000000000000000000000000B6", Category: "fact", Content: "production relay export path", Scope: production}
	twin := memory.Memory{ID: "CAFE00000000000000000000000000C6", Category: "fact", Content: "the relay export path, second wording"}
	ids := []string{srcA.ID, srcB.ID}

	acc := AccountInputs(ReflectionInput{
		ProjectName:      "ledger",
		ExistingMemories: []memory.Memory{srcA, srcB, twin},
	}, ReflectionResult{
		Memories: []ReflectMemory{
			{Category: "fact", Content: "the relay export path, first wording", SourceIDs: ids},
			{Category: "fact", Content: twin.Content, SourceIDs: ids},
		},
		Drops: []Drop{{ID: twin.ID, Reason: "obsolete"}},
	}, nil)

	if len(acc.ScopeRefusals) != 2 {
		t.Fatalf("ScopeRefusals = %+v, want both refused emissions", acc.ScopeRefusals)
	}
	first, second := acc.ScopeRefusals[0], acc.ScopeRefusals[1]
	if strings.Join(first.IDs, ",") != strings.Join(ids, ",") || len(first.Carriers) != 0 {
		t.Errorf("ScopeRefusals[0] = %+v, want both sources and no carrier", first)
	}
	if len(second.IDs) != 0 || strings.Join(second.Carriers, ",") != twin.ID {
		t.Errorf("ScopeRefusals[1] = %+v, want only the carrier %s", second, twin.ID)
	}
	if len(second.Scopes) != 2 {
		t.Errorf("ScopeRefusals[1].Scopes = %v, want both sources' scopes", second.Scopes)
	}
	if len(acc.Drops) != 0 {
		t.Errorf("Drops = %+v: the replace keeps the carrier, so no drop line describes it", acc.Drops)
	}
}
