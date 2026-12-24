package memory

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

func passiveRefillPolicy() SlicePolicy {
	return SlicePolicy{
		Bucket:             GlobalProjectID,
		Order:              OrderPinnedImportanceUpdated,
		OverFetch:          SessionGlobalOverFetch,
		ItemCap:            SessionGlobalCap,
		TwoPass:            true,
		BehaviorFloor:      SessionGlobalRuleReserve,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		DemotionThreshold:  SessionGlobalDemotionThreshold,
		DropDemotedLosers:  true,
	}
}

// TestCandidatesPassiveRefillsOnlyTheSlotABehaviouralDropFrees: the section cap
// is still met, but the drop takes the behavioural rows below the floor. The
// freed slot refills with the next-ranked row and no deeper row competes.
func TestCandidatesPassiveRefillsOnlyTheSlotABehaviouralDropFrees(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.95-float64(i)*0.001, false)
	}
	for i := 0; i < 6; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("rule%02d", i), "preference", 0.80-float64(i)*0.001, false)
	}
	for i := 0; i < 40; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("deep%02d", i), "preference", 0.30-float64(i)*0.001, false)
	}
	if err := st.CreateLink(ctx, "rule05", "rule00", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	pol := passiveRefillPolicy()
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	got := map[string]Candidate{}
	for _, c := range set.Rows {
		got[c.ID] = c
	}
	if len(set.Rows) != pol.OverFetch {
		t.Fatalf("rows = %d, want %d: %v", len(set.Rows), pol.OverFetch, passiveIDs(set))
	}
	if !got["deep00"].FloorReserved {
		t.Errorf("deep00 must refill the freed slot and hold a floor slot: %v", passiveIDs(set))
	}
	if _, ok := got["deep01"]; ok {
		t.Errorf("deep01 is past the freed slot and must not compete: %v", passiveIDs(set))
	}
	if len(set.DroppedLosers) != 1 || set.DroppedLosers[0].ID != "rule05" {
		t.Errorf("DroppedLosers = %+v, want only rule05", set.DroppedLosers)
	}
	if extra := set.WindowExtra[GlobalProjectID]; extra != 1 {
		t.Errorf("WindowExtra = %d, want 1", extra)
	}
}

// TestCandidatesPassiveDoesNotReportLosersBelowTheRefilledWindow: a duplicate
// pair ranked behind the last row the refill keeps was never in the window, so
// it is neither reported as dropped nor counted in WindowExtra.
func TestCandidatesPassiveDoesNotReportLosersBelowTheRefilledWindow(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	for i := 0; i < 16; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("clu%02d", i), "fact", 0.95-float64(i)*0.001, false)
	}
	for i := 0; i < 100; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("pref%03d", i), "preference", 0.80-float64(i)*0.001, false)
	}
	for i := 1; i < 16; i++ {
		if err := st.CreateLink(ctx, fmt.Sprintf("clu%02d", i), "clu00", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
	}
	if err := st.CreateLink(ctx, "pref090", "pref000", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	set, err := st.Candidates(ctx, passiveRequest("proj", passiveRefillPolicy()))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(set.DroppedLosers) != 15 {
		t.Errorf("DroppedLosers = %d, want the 15 cluster losers only", len(set.DroppedLosers))
	}
	for _, l := range set.DroppedLosers {
		if l.ID == "pref090" {
			t.Errorf("pref090 ranks below the refilled window and must not be reported")
		}
	}
	if extra := set.WindowExtra[GlobalProjectID]; extra != 15 {
		t.Errorf("WindowExtra = %d, want 15", extra)
	}
}

// TestCandidatesPassiveRefillFillsTheCapUpToTheDocumentedClusterSize: a cluster
// ranked first still fills a cap of 8 at 209 rows and no longer does at 210.
func TestCandidatesPassiveRefillFillsTheCapUpToTheDocumentedClusterSize(t *testing.T) {
	// The sizes are the documented figures, written out so that a change to the
	// shipped global shape fails here and the docs get updated with it.
	for cluster, want := range map[int]int{209: SessionGlobalCap, 210: SessionGlobalCap - 1} {
		t.Run(fmt.Sprint(cluster), func(t *testing.T) {
			st := newPassiveRefillStore(t)
			for i := 0; i < cluster; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("clu%03d", i), "fact", 0.95-float64(i)*0.0005, false)
			}
			for i := 0; i < 40; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("pref%03d", i), "preference", 0.50-float64(i)*0.001, false)
			}
			for i := 1; i < cluster; i++ {
				if err := st.CreateLink(context.Background(), fmt.Sprintf("clu%03d", i), "clu000", "duplicate", 1, "manual"); err != nil {
					t.Fatalf("CreateLink: %v", err)
				}
			}
			set, err := st.Candidates(context.Background(), passiveRequest("proj", passiveRefillPolicy()))
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			if got := min(len(set.Rows), SessionGlobalCap); got != want {
				t.Errorf("rows filling the cap = %d, want %d: %v", got, want, passiveIDs(set))
			}
		})
	}
}

// TestCandidatesPassiveRefillNeverDropsAWindowRowForARowNotShown: a low-ranked
// rule row far down the widened read duplicates a row near the top. It is never
// shown, so it must not take that row out, even though the behavioral floor
// would rank a rule row first.
func TestCandidatesPassiveRefillNeverDropsAWindowRowForARowNotShown(t *testing.T) {
	for name, cluster := range map[string]int{"victim inside the first window": 15, "victim just behind it": 16} {
		t.Run(name, func(t *testing.T) {
			st := newPassiveRefillStore(t)
			for i := 0; i < cluster; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("clu%02d", i), "fact", 0.95-float64(i)*0.001, false)
			}
			insertPassiveRefillRow(t, st, "victim", "fact", 0.90, false)
			for i := 0; i < 100; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("fill%03d", i), "fact", 0.80-float64(i)*0.001, false)
			}
			insertPassiveRefillRow(t, st, "deeprule", "preference", 0.20, false)
			for i := 1; i < cluster; i++ {
				if err := st.CreateLink(context.Background(), fmt.Sprintf("clu%02d", i), "clu00", "duplicate", 1, "manual"); err != nil {
					t.Fatalf("CreateLink: %v", err)
				}
			}
			if err := st.CreateLink(context.Background(), "deeprule", "victim", "duplicate", 1, "manual"); err != nil {
				t.Fatalf("CreateLink: %v", err)
			}
			set, err := st.Candidates(context.Background(), passiveRequest("proj", passiveRefillPolicy()))
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			if !slices.Contains(passiveIDs(set), "victim") {
				t.Errorf("victim is absent from the rows: %v", passiveIDs(set))
			}
			for _, l := range set.DroppedLosers {
				if l.ID == "victim" {
					t.Errorf("victim was dropped, lost to %v", l.LostTo)
				}
			}
		})
	}
}

// TestCandidatesPassiveDoesNotWidenAShortWindow: a bucket smaller than the
// over-fetch has no rows behind the window, so a drop that leaves it under the
// cap and the floor reads the bucket once.
func TestCandidatesPassiveDoesNotWidenAShortWindow(t *testing.T) {
	st := newPassiveRefillStore(t)
	for i := 0; i < 5; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("rule%02d", i), "preference", 0.80-float64(i)*0.001, false)
	}
	if err := st.CreateLink(context.Background(), "rule04", "rule00", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	resetPassiveKeyScan()
	set, err := st.Candidates(context.Background(), passiveRequest("proj", passiveRefillPolicy()))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	visited := passiveKeyScanReads()
	if len(set.Rows) != 4 || len(set.DroppedLosers) != 1 {
		t.Fatalf("rows = %v, dropped = %d, want 4 rows and 1 dropped", passiveIDs(set), len(set.DroppedLosers))
	}
	if visited != 5 {
		t.Errorf("key scan visited %d rows, want 5: a short window must not be rescanned", visited)
	}
}
