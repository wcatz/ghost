package memory

import (
	"context"
	"reflect"
	"slices"
	"sort"
	"testing"
)

// TestPassiveLinksAgreeWithTheSearchDemotionRules runs the link readers search
// uses and the ones the passive read uses over one linked fixture.
func TestPassiveLinksAgreeWithTheSearchDemotionRules(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	ids := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n"}
	rows := make([]Memory, len(ids))
	for i, id := range ids {
		insertPassiveRefillRow(t, st, id, "fact", 0.9, false)
		rows[i] = Memory{ID: id}
	}
	link := func(from, to, relation string, strength float32) {
		t.Helper()
		if err := st.CreateLink(ctx, from, to, relation, strength, "manual"); err != nil {
			t.Fatalf("CreateLink %s %s %s: %v", from, relation, to, err)
		}
	}
	link("a", "b", "related", 0.95) // strong
	link("c", "d", "related", 0.50) // weak
	link("f", "e", "duplicate", 0.10)
	link("g", "h", "duplicate", 1) // scope conflict
	link("i", "j", "duplicate", 1) // protected lower end
	link("k", "l", "supersedes", 1)
	link("g", "h", "supersedes", 1) // scope conflict
	link("m", "j", "supersedes", 1) // protected target
	link("m", "n", "contradicts", 1)
	link("a", "n", "duplicate", 1) // withdrawn
	if _, err := st.InvalidateLink(ctx, "a", "n", "duplicate"); err != nil {
		t.Fatalf("InvalidateLink: %v", err)
	}
	for id, scope := range map[string]string{"g": `{"os":"linux"}`, "h": `{"os":"darwin"}`} {
		if _, err := st.db.Exec("UPDATE memories SET scope = ? WHERE id = ?", scope, id); err != nil {
			t.Fatalf("scope %s: %v", id, err)
		}
	}
	protected := map[string]bool{"j": true}
	links := st.loadPassiveLinks(ctx, rows)

	sorted := func(pairs []demotionPairs) []string {
		out := make([]string, len(pairs))
		for i, p := range pairs {
			out[i] = p.loser + " loses to " + p.winner
		}
		sort.Strings(out)
		return out
	}
	found, err := nearDuplicatePenaltyRows(ctx, st.db, ids, protected, 0.85)
	if err != nil {
		t.Fatalf("nearDuplicatePenaltyRows: %v", err)
	}
	want := []string{"b loses to a", "f loses to e", "i loses to j"}
	if got := sorted(found); !slices.Equal(got, want) {
		t.Errorf("search near-duplicates = %v, want %v", got, want)
	}
	if got := sorted(links.nearDuplicates(ids, protected, 0.85)); !slices.Equal(got, want) {
		t.Errorf("passive near-duplicates = %v, want %v", got, want)
	}

	superseded, err := supersedePenaltyRows(ctx, st.db, ids, protected)
	if err != nil {
		t.Fatalf("supersedePenaltyRows: %v", err)
	}
	if got := links.supersededBy(ids, protected); !reflect.DeepEqual(got, superseded) {
		t.Errorf("passive supersededBy = %v, search = %v", got, superseded)
	}

	contradicted, err := contradictingIDs(ctx, st.db, ids)
	if err != nil {
		t.Fatalf("contradictingIDs: %v", err)
	}
	if got := links.contradicting(ids); !reflect.DeepEqual(got, contradicted) {
		t.Errorf("passive contradicting = %v, search = %v", got, contradicted)
	}
}
