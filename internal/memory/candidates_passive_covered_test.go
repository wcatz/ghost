package memory

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// TestCandidatesPassiveReportsCoveredSupersederFetchedBeyondWideRead: a covered
// replacement of a pinned window row fetched only by the replacement lookup
// (ranked past the widened scan) must still be reported as withheld.
func TestCandidatesPassiveReportsCoveredSupersederFetchedBeyondWideRead(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("cov%d", i), "preference", 0.99-float64(i)*0.001, true)
	}
	insertPassiveRefillRow(t, st, "pin", "fact", 0.5, true)
	for i := 0; i < 210; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fill%03d", i), "fact", 0.95-float64(i)*0.001, false)
	}
	insertPassiveRefillRow(t, st, "cov_repl", "preference", 0.1, false)
	if err := st.CreateLink(ctx, "cov_repl", "pin", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	pol := SlicePolicy{
		Bucket:             GlobalProjectID,
		Order:              OrderPinnedImportanceUpdated,
		OverFetch:          4,
		ItemCap:            2,
		DemotionThreshold:  0.85,
		DropDemotedLosers:  true,
		BehaviorCategories: nil,
	}
	req := passiveRequest("proj", pol)
	req.Covered = func(m Memory) bool {
		return m.ID == "cov0" || m.ID == "cov1" || m.ID == "cov2" || m.ID == "cov3" || m.ID == "cov_repl"
	}
	set, err := st.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !slices.Contains(passiveIDs(set), "cov_repl") {
		t.Errorf("covered replacement cov_repl is missing from the set: %v", passiveIDs(set))
	}
}

// TestReserveCoveredPinnedReplacementsOnlyMarksCoveredTargets: the helper only
// reserves rows that supersede a covered pinned row, not every selected row that
// supersedes another selected row.
func TestReserveCoveredPinnedReplacementsOnlyMarksCoveredTargets(t *testing.T) {
	selected := []Candidate{
		{Memory: Memory{ID: "ordinary_old"}},
		{Memory: Memory{ID: "ordinary_new"}},
		{Memory: Memory{ID: "covered_new"}},
	}
	covered := []Memory{{ID: "covered_pin", Pinned: true}}
	links := passiveLinks{
		{LinkEdge: LinkEdge{From: "ordinary_new", To: "ordinary_old", Relation: "supersedes", Strength: 1}},
		{LinkEdge: LinkEdge{From: "covered_new", To: "covered_pin", Relation: "supersedes", Strength: 1}},
	}

	got := reserveCoveredPinnedReplacements(selected, covered, links)
	reserved := make(map[string]bool, len(got))
	for _, c := range got {
		reserved[c.ID] = c.SupersederReserved
	}
	if !reserved["covered_new"] {
		t.Errorf("covered_new SupersederReserved = false, want true")
	}
	if reserved["ordinary_new"] {
		t.Errorf("ordinary_new SupersederReserved = true, want false: its target is not a covered pinned row")
	}
	if reserved["ordinary_old"] {
		t.Errorf("ordinary_old SupersederReserved = true, want false")
	}
}

// TestCandidatesPassiveRefillsWhenCoveredBehavioralReplacementLeavesFloorShort:
// a covered behavioral replacement fetched for a pinned row leaves the floor
// short even when no covered row sat in the first window, and the refill still
// widens the read past that window.
func TestCandidatesPassiveRefillsWhenCoveredBehavioralReplacementLeavesFloorShort(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	insertPassiveRefillRow(t, st, "pin", "fact", 0.9, true)
	for i, imp := range []float64{0.8, 0.7, 0.6} {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%d", i), "fact", imp, false)
	}
	insertPassiveRefillRow(t, st, "pref_repl", "preference", 0.1, false)
	if err := st.CreateLink(ctx, "pref_repl", "pin", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	for i := 0; i < 40; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("tail%02d", i), "preference", 0.5-float64(i)*0.001, false)
	}

	pol := SlicePolicy{
		Bucket:             GlobalProjectID,
		Order:              OrderPinnedImportanceUpdated,
		OverFetch:          4,
		ItemCap:            10,
		TwoPass:            true,
		BehaviorFloor:      1,
		BehaviorCategories: []string{"preference"},
		DemotionThreshold:  0.85,
		DropDemotedLosers:  true,
	}
	req := passiveRequest("proj", pol)
	req.Covered = func(m Memory) bool { return m.ID == "pref_repl" }

	resetPassiveKeyScan()
	set, err := st.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if visited := passiveKeyScanReads(); visited <= 10 {
		t.Errorf("key scan visited %d rows, want the refill to widen past the first window: %v", visited, passiveIDs(set))
	}
}
