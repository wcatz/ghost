package memory

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// TestCandidatesPassiveRefillsTheWindowAfterANearDuplicateDrop: a near-duplicate
// cluster that fills the whole `_global` window loses its losers to the drop;
// the window must refill those slots from the next-ranked rows instead of
// handing the section one surviving row.
func TestCandidatesPassiveRefillsTheWindowAfterANearDuplicateDrop(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "refill-window.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, GlobalProjectID, GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	const stamp = "2026-01-02 00:00:00"
	insert := func(id, cat string, imp float64) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', ?, ?, ?)`,
			id, cat, "content for "+id, imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	for i := 0; i < 16; i++ {
		insert(fmt.Sprintf("clu%02d", i), "fact", 0.95-float64(i)*0.002)
	}
	for i := 0; i < 320; i++ {
		insert(fmt.Sprintf("pref%03d", i), "preference", 0.80-float64(i)*0.0005)
	}
	for i := 1; i < 16; i++ {
		if err := st.CreateLink(ctx, fmt.Sprintf("clu%02d", i), "clu00", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink clu%02d: %v", i, err)
		}
	}

	pol := SlicePolicy{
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
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(set.Rows) != pol.OverFetch {
		t.Fatalf("rows = %d, want the window refilled to %d survivors: %v", len(set.Rows), pol.OverFetch, passiveIDs(set))
	}
	if len(set.DroppedLosers) != 15 {
		t.Fatalf("DroppedLosers = %d, want 15", len(set.DroppedLosers))
	}
	losers := map[string]bool{}
	for _, l := range set.DroppedLosers {
		losers[l.ID] = true
		if len(l.LostTo) != 1 || l.LostTo[0] != "clu00" {
			t.Errorf("loser %s LostTo = %v, want [clu00]", l.ID, l.LostTo)
		}
	}
	seen := map[string]bool{}
	for _, c := range set.Rows {
		if losers[c.ID] {
			t.Errorf("a dropped near-duplicate loser %s is still in the refilled rows", c.ID)
		}
		if seen[c.ID] {
			t.Errorf("row %s appears twice in the refilled rows", c.ID)
		}
		seen[c.ID] = true
	}
	if !seen["clu00"] {
		t.Errorf("the near-duplicate winner clu00 is absent from the refilled rows: %v", passiveIDs(set))
	}
	prefs := 0
	for i := 0; i < 15; i++ {
		if !seen[fmt.Sprintf("pref%03d", i)] {
			t.Errorf("pref%03d did not refill the window: %v", i, passiveIDs(set))
		}
		prefs++
	}
	if prefs != 15 {
		t.Errorf("refilled preference rows = %d, want 15", prefs)
	}
	if got := set.WindowExtra[GlobalProjectID]; got != 15 {
		t.Errorf("WindowExtra = %d, want the 15 refilled slots", got)
	}
}

func newPassiveRefillStore(t *testing.T) *Store {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "passive-refill.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	if err := st.EnsureProject(context.Background(), GlobalProjectID, GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	return st
}

func insertPassiveRefillRow(t *testing.T, st *Store, id, cat string, imp float64, pinned bool) {
	t.Helper()
	if _, err := st.db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
		VALUES (?, '_global', ?, ?, 'manual', ?, ?, '2026-01-02 00:00:00', '2026-01-02 00:00:00')`,
		id, cat, "content for "+id, imp, pinned,
	); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}

// TestCandidatesPassiveDoesNotRefillWhenTheWindowFillsTheSection: the window
// already carries more surviving rows than the section cap and the behavioural
// floor needs, so a near-duplicate drop must not trigger a wider refill.
func TestCandidatesPassiveDoesNotRefillWhenTheWindowFillsTheSection(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	for i := 0; i < 14; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("lead%02d", i), "preference", 0.99-float64(i)*0.0001, false)
	}
	for i := 0; i < 300; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("clu%03d", i), "fact", 0.90-float64(i)*0.0001, false)
	}
	for i := 0; i < 320; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("tail%03d", i), "preference", 0.50-float64(i)*0.0001, false)
	}
	for i := 1; i < 300; i++ {
		if err := st.CreateLink(ctx, fmt.Sprintf("clu%03d", i), "clu000", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink clu%03d: %v", i, err)
		}
	}
	pol := SlicePolicy{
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
	resetPassiveKeyScan()
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	visited := passiveKeyScanReads()
	if got := len(passiveIDs(set)); got != 15 {
		t.Fatalf("rows = %d, want the 15 surviving window rows: %v", got, passiveIDs(set))
	}
	if len(set.DroppedLosers) != 1 || set.DroppedLosers[0].ID != "clu001" {
		first := ""
		if len(set.DroppedLosers) > 0 {
			first = set.DroppedLosers[0].ID
		}
		t.Errorf("DroppedLosers = %d (first %q), want only clu001: the full section must not widen the refill",
			len(set.DroppedLosers), first)
	}
	if limit := int64(2*pol.OverFetch + 2); visited > limit {
		t.Errorf("key scan visited %d rows, want at most %d: a full window must not refetch", visited, limit)
	}
}

// TestCandidatesPassiveKeepsADroppedLoserSupersedeMarkerAcrossRefill: the
// dropped near-duplicate loser still supersedes the pinned row, and its marker
// survives the refill round that excludes the loser from the candidate set.
func TestCandidatesPassiveKeepsADroppedLoserSupersedeMarkerAcrossRefill(t *testing.T) {
	for name, capN := range map[string]int{"full section cap": 8, "forced refill": 16} {
		t.Run(name, func(t *testing.T) {
			st := newPassiveRefillStore(t)
			ctx := context.Background()
			insertPassiveRefillRow(t, st, "pin", "fact", 0.50, true)
			insertPassiveRefillRow(t, st, "win", "fact", 0.95, true)
			insertPassiveRefillRow(t, st, "los", "fact", 0.90, false)
			for i := 0; i < 30; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("fill%02d", i), "preference", 0.20-float64(i)*0.001, false)
			}
			if err := st.CreateLink(ctx, "los", "win", "duplicate", 1, "manual"); err != nil {
				t.Fatalf("CreateLink duplicate: %v", err)
			}
			if err := st.CreateLink(ctx, "los", "pin", "supersedes", 1, "manual"); err != nil {
				t.Fatalf("CreateLink supersedes: %v", err)
			}
			pol := SlicePolicy{
				Bucket:             GlobalProjectID,
				Order:              OrderPinnedImportanceUpdated,
				OverFetch:          SessionGlobalOverFetch,
				ItemCap:            capN,
				TwoPass:            true,
				BehaviorFloor:      SessionGlobalRuleReserve,
				BehaviorCategories: []string{"gotcha", "convention", "preference"},
				DemotionThreshold:  SessionGlobalDemotionThreshold,
				DropDemotedLosers:  true,
			}
			set, err := st.Candidates(ctx, passiveRequest("proj", pol))
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			foundLoser := false
			for _, l := range set.DroppedLosers {
				if l.ID == "los" {
					foundLoser = true
				}
			}
			if !foundLoser {
				t.Fatalf("los is not reported as a dropped loser: %+v", set.DroppedLosers)
			}
			for _, c := range set.Rows {
				if c.ID != "pin" {
					continue
				}
				if len(c.SupersededBy) != 1 || c.SupersededBy[0] != "los" {
					t.Errorf("pin SupersededBy = %v, want [los]: the dropped loser's supersede edge must keep its marker", c.SupersededBy)
				}
				return
			}
			t.Errorf("pinned row pin is absent from the set: %v", passiveIDs(set))
		})
	}
}

// TestCandidatesPassiveBoundsRefillOnAClusterBeyondTheLimit: the refill widens
// once to OverFetch+maxPassiveRefillExtra, so a cluster past that bound still
// leaves its one survivor while the key scan stays bounded instead of reading
// per-loser.
func TestCandidatesPassiveBoundsRefillOnAClusterBeyondTheLimit(t *testing.T) {
	st := newPassiveRefillStore(t)
	ctx := context.Background()
	for i := 0; i < 217; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("clu%03d", i), "fact", 0.95-float64(i)*0.0005, false)
	}
	for i := 1; i < 217; i++ {
		if err := st.CreateLink(ctx, fmt.Sprintf("clu%03d", i), "clu000", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink clu%03d: %v", i, err)
		}
	}
	pol := SlicePolicy{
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
	resetPassiveKeyScan()
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	visited := passiveKeyScanReads()
	if got := passiveIDs(set); len(got) != 1 || got[0] != "clu000" {
		t.Fatalf("rows = %v, want the one survivor clu000", got)
	}
	if len(set.DroppedLosers) != 215 {
		t.Errorf("DroppedLosers = %d, want 215: the refill must reach the widened limit in one step", len(set.DroppedLosers))
	}
	if limit := 2*int64(pol.OverFetch+maxPassiveRefillExtra) + int64(2*pol.OverFetch) + 2; visited > limit {
		t.Errorf("key scan visited %d rows, want at most %d: the refill must not rescan per loser", visited, limit)
	}
}
