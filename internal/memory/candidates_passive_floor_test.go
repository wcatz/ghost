package memory

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// TestCandidatesPassiveRefillsTheBehavioralFloorAfterANearDuplicateDrop: a
// behavioral-floor pick later removed as a near-duplicate loser frees its slot,
// and the selection must hand that slot to the next eligible behavioral row
// rather than letting a higher-ranked fact take it.
func TestCandidatesPassiveRefillsTheBehavioralFloorAfterANearDuplicateDrop(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "floor.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	const stamp = "2026-01-02 00:00:00"
	rows := []struct {
		id, cat string
		imp     float64
	}{
		{"r1", "gotcha", 0.90},
		{"r2", "gotcha", 0.80},
		{"r3", "convention", 0.70},
		{"f1", "fact", 0.99},
	}
	for _, r := range rows {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', ?, ?, ?)`,
			r.id, r.cat, "distinct content for "+r.id, r.imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	if err := st.CreateLink(ctx, "r1", "r2", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	pol := SlicePolicy{
		Bucket:             GlobalProjectID,
		Order:              OrderPinnedImportanceUpdated,
		OverFetch:          10,
		ItemCap:            2,
		TwoPass:            true,
		BehaviorFloor:      2,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		DemotionThreshold:  0.85,
		DropDemotedLosers:  true,
	}
	req := CandidateRequest{
		ProjectID: "proj",
		Mode:      ProjectScoped,
		Now:       time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
		Fetch:     Fetch{Limit: 1},
		Params:    DefaultSearchParams(),
		Condition: CondHybrid,
		Passive:   []SlicePolicy{pol},
	}
	set, err := st.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if got := passiveIDs(set); len(got) != 3 || got[0] != "r1" || got[1] != "r3" || got[2] != "f1" {
		t.Fatalf("rows = %v, want [r1 r3 f1]: r3 must refill the floor slot r2 lost", got)
	}
	floor := map[string]bool{}
	for _, c := range set.Rows {
		floor[c.ID] = c.FloorReserved
	}
	if !floor["r1"] || !floor["r3"] {
		t.Errorf("FloorReserved = %v, want r1 and r3 reserved", floor)
	}
	if floor["f1"] {
		t.Errorf("FloorReserved = %v, want the fact f1 outside the floor", floor)
	}
	if len(set.DroppedLosers) != 1 || set.DroppedLosers[0].ID != "r2" || set.DroppedLosers[0].LostTo[0] != "r1" {
		t.Errorf("DroppedLosers = %+v, want r2 lost to r1", set.DroppedLosers)
	}
}

// TestCandidatesPassiveRefillsTheBehavioralFloorUntilNoPickIsDropped: the row
// that refills a freed floor slot can itself be a near-duplicate loser, so the
// selection must refill again rather than stop after one pass.
func TestCandidatesPassiveRefillsTheBehavioralFloorUntilNoPickIsDropped(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "floor-repeat.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	const stamp = "2026-01-02 00:00:00"
	rows := []struct {
		id, cat string
		imp     float64
	}{
		{"r1", "gotcha", 0.90},
		{"r2", "gotcha", 0.80},
		{"r3", "convention", 0.70},
		{"r4", "gotcha", 0.60},
		{"f1", "fact", 0.99},
	}
	for _, r := range rows {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', ?, ?, ?)`,
			r.id, r.cat, "distinct content for "+r.id, r.imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	for _, loser := range []string{"r2", "r3"} {
		if err := st.CreateLink(ctx, "r1", loser, "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink r1 %s: %v", loser, err)
		}
	}

	pol := SlicePolicy{
		Bucket:             GlobalProjectID,
		Order:              OrderPinnedImportanceUpdated,
		OverFetch:          10,
		ItemCap:            1,
		TwoPass:            true,
		BehaviorFloor:      2,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		DemotionThreshold:  0.85,
		DropDemotedLosers:  true,
	}
	req := CandidateRequest{
		ProjectID: "proj",
		Mode:      ProjectScoped,
		Now:       time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
		Fetch:     Fetch{Limit: 1},
		Params:    DefaultSearchParams(),
		Condition: CondHybrid,
		Passive:   []SlicePolicy{pol},
	}
	set, err := st.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if got, want := passiveIDs(set), []string{"r1", "r4", "f1"}; !eqStrings(got, want) {
		t.Fatalf("rows = %v, want %v: r4 must refill the floor slot r2 and then r3 lost", got, want)
	}
	var lost []string
	for _, l := range set.DroppedLosers {
		lost = append(lost, l.ID)
	}
	if want := []string{"r2", "r3"}; !eqStrings(lost, want) {
		t.Errorf("DroppedLosers = %v, want %v", lost, want)
	}
}

// TestCandidatesPassiveSupersedeSinkSurvivesFloorRefill: a near-duplicate
// loser that is also a superseder still sinks its superseded target when the
// floor refills from the remaining rows.
func TestCandidatesPassiveSupersedeSinkSurvivesFloorRefill(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "floor-supersede.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	const stamp = "2026-01-02 00:00:00"
	rows := []struct {
		id  string
		imp float64
	}{
		{"keep", 0.95},
		{"dupe", 0.90},
		{"stale", 0.85},
		{"next", 0.70},
		{"last", 0.60},
	}
	for _, r := range rows {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', 'gotcha', ?, 'manual', ?, ?, ?)`,
			r.id, "distinct content for "+r.id, r.imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	if err := st.CreateLink(ctx, "keep", "dupe", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink duplicate: %v", err)
	}
	if err := st.CreateLink(ctx, "dupe", "stale", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink supersedes: %v", err)
	}

	pol := SlicePolicy{
		Bucket:             GlobalProjectID,
		Order:              OrderPinnedImportanceUpdated,
		OverFetch:          10,
		ItemCap:            3,
		TwoPass:            true,
		BehaviorFloor:      3,
		BehaviorCategories: []string{"gotcha"},
		DemotionThreshold:  0.85,
		DropDemotedLosers:  true,
	}
	req := CandidateRequest{
		ProjectID: "proj",
		Mode:      ProjectScoped,
		Now:       time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
		Fetch:     Fetch{Limit: 1},
		Params:    DefaultSearchParams(),
		Condition: CondHybrid,
		Passive:   []SlicePolicy{pol},
	}
	set, err := st.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	got := passiveIDs(set)
	want := []string{"keep", "next", "last", "stale"}
	if len(got) != len(want) || got[len(got)-1] != want[len(want)-1] {
		t.Fatalf("rows = %v, want the last row to be the superseded target: %v", got, want)
	}
	if got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("rows = %v, want %v", got, want)
	}
	for _, id := range []string{"keep", "next", "last"} {
		if !containsStr(got, id) {
			t.Errorf("row %s missing from %v", id, got)
		}
	}
}

// TestCandidatesPassiveReorderRefillsTheBehavioralFloorAfterDemotion: a
// reorder-only bucket keeps the demoted floor pick behind the unpaired rows,
// but its floor slot must pass to the next eligible behavioral row so a fact
// does not take it.
func TestCandidatesPassiveReorderRefillsTheBehavioralFloorAfterDemotion(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "reorder-floor.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "proj", "proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	const stamp = "2026-01-02 00:00:00"
	rows := []struct {
		id, cat string
		imp     float64
	}{
		{"r1", "gotcha", 0.90},
		{"r2", "gotcha", 0.80},
		{"r3", "convention", 0.70},
		{"f1", "fact", 0.99},
	}
	for _, r := range rows {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'proj', ?, ?, 'manual', ?, ?, ?)`,
			r.id, r.cat, "distinct content for "+r.id, r.imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	if err := st.CreateLink(ctx, "r1", "r2", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	pol := SlicePolicy{
		Bucket:             "proj",
		Order:              OrderDecay,
		OverFetch:          10,
		ItemCap:            2,
		TwoPass:            true,
		BehaviorFloor:      2,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		DemotionThreshold:  0.85,
		DropDemotedLosers:  false,
	}
	req := CandidateRequest{
		ProjectID: "proj",
		Mode:      ProjectScoped,
		Now:       time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC),
		Fetch:     Fetch{Limit: 1},
		Params:    DefaultSearchParams(),
		Condition: CondHybrid,
		Passive:   []SlicePolicy{pol},
	}
	set, err := st.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	got := passiveIDs(set)
	want := []string{"r1", "r3", "f1", "r2"}
	if !eqStrings(got, want) {
		t.Fatalf("rows = %v, want %v: r3 refills the floor slot and r2 stays demoted", got, want)
	}
	if len(set.DroppedLosers) != 0 {
		t.Errorf("DroppedLosers = %+v, want none in a reorder-only bucket", set.DroppedLosers)
	}
	for _, c := range set.Rows {
		switch c.ID {
		case "r1", "r3":
			if !c.FloorReserved {
				t.Errorf("%s FloorReserved = false, want true", c.ID)
			}
		case "f1":
			if c.FloorReserved {
				t.Errorf("fact f1 FloorReserved = true, want false")
			}
		case "r2":
			if c.FloorReserved {
				t.Errorf("demoted r2 FloorReserved = true, want false")
			}
			if !c.NearDuplicateDemoted {
				t.Errorf("r2 NearDuplicateDemoted = false, want true")
			}
		}
	}
}
