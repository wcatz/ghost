package assemble

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestPassiveGlobalWindowRefillsAfterANearDuplicateDrop: a near-duplicate
// cluster ranking above every distinct global must not spend the whole
// `_global` window and leave the section with its one winner. The window
// refills from the ranked rows behind the cluster, so the section renders its
// cap and still reports every removed loser.
func TestPassiveGlobalWindowRefillsAfterANearDuplicateDrop(t *testing.T) {
	ctx := context.Background()
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := memory.NewStore(db, nil)
	if err := s.EnsureProject(ctx, "proj", "/src/proj", "proj"); err != nil {
		t.Fatalf("EnsureProject proj: %v", err)
	}
	if err := s.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	const stamp = "2026-01-02 00:00:00"
	insert := func(id, project, cat string, imp float64) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'manual', ?, ?, ?)`,
			id, project, cat, "content for "+id, imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	for i := 0; i < 3; i++ {
		insert(fmt.Sprintf("proj%02d", i), "proj", "fact", 0.90)
	}
	for i := 0; i < 16; i++ {
		insert(fmt.Sprintf("clu%02d", i), memory.GlobalProjectID, "fact", 0.95-float64(i)*0.002)
	}
	for i := 0; i < 320; i++ {
		insert(fmt.Sprintf("pref%03d", i), memory.GlobalProjectID, "preference", 0.80-float64(i)*0.0005)
	}
	for i := 1; i < 16; i++ {
		if err := s.CreateLink(ctx, fmt.Sprintf("clu%02d", i), "clu00", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink clu%02d: %v", i, err)
		}
	}

	req := passiveRequest()
	req.Now = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	req.Budget.Slices = []Slice{{
		Bucket:             memory.GlobalProjectID,
		MaxItems:           memory.SessionGlobalCap,
		OverFetch:          memory.SessionGlobalOverFetch,
		Order:              memory.OrderPinnedImportanceUpdated,
		TwoPass:            true,
		BehaviorFloor:      memory.SessionGlobalRuleReserve,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		DemotionThreshold:  memory.SessionGlobalDemotionThreshold,
		DropDemotedLosers:  true,
	}}
	res := run(t, s, req)
	shown := make([]string, 0, memory.SessionGlobalCap)
	losers := map[string]bool{}
	for i := 1; i < 16; i++ {
		losers[fmt.Sprintf("clu%02d", i)] = true
	}
	for _, it := range res.Items {
		if it.Bucket != memory.GlobalProjectID {
			continue
		}
		if losers[it.ID] {
			t.Errorf("dropped near-duplicate loser %s rendered in the global section", it.ID)
		}
		shown = append(shown, it.ID)
	}
	if len(shown) != memory.SessionGlobalCap {
		t.Fatalf("global rows shown = %d, want %d after window refill: %v", len(shown), memory.SessionGlobalCap, shown)
	}
	tally := CountsFor(res.Trace, memory.GlobalProjectID, len(shown))
	if tally.Shown != memory.SessionGlobalCap || tally.Deduped != 15 {
		t.Errorf("global tally = %+v, want shown %d deduped 15", tally, memory.SessionGlobalCap)
	}
}

// TestPassiveGlobalSectionIsUnchangedByADuplicateThatNeverRenders: one duplicate
// link between two rows outside the rendered section must not let rows from
// behind the window take over the section.
func TestPassiveGlobalSectionIsUnchangedByADuplicateThatNeverRenders(t *testing.T) {
	ctx := context.Background()
	render := func(linked bool) []string {
		db, err := memory.OpenDB(":memory:")
		if err != nil {
			t.Fatalf("OpenDB: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		s := memory.NewStore(db, nil)
		if err := s.EnsureProject(ctx, "proj", "/src/proj", "proj"); err != nil {
			t.Fatalf("EnsureProject proj: %v", err)
		}
		if err := s.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
			t.Fatalf("EnsureProject _global: %v", err)
		}
		insert := func(id, cat string, imp float64) {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, '_global', ?, ?, 'manual', ?, '2026-01-02 00:00:00', '2026-01-02 00:00:00')`,
				id, cat, "content for "+id, imp,
			); err != nil {
				t.Fatalf("insert %s: %v", id, err)
			}
		}
		for i := 0; i < 16; i++ {
			insert(fmt.Sprintf("fact%02d", i), "fact", 0.95-float64(i)*0.001)
		}
		for i := 0; i < 320; i++ {
			insert(fmt.Sprintf("pref%03d", i), "preference", 0.30-float64(i)*0.0005)
		}
		if linked {
			if err := s.CreateLink(ctx, "fact15", "fact00", "duplicate", 1, "manual"); err != nil {
				t.Fatalf("CreateLink: %v", err)
			}
		}
		req := passiveRequest()
		req.Now = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
		req.Budget.Slices = []Slice{{
			Bucket:             memory.GlobalProjectID,
			MaxItems:           memory.SessionGlobalCap,
			OverFetch:          memory.SessionGlobalOverFetch,
			Order:              memory.OrderPinnedImportanceUpdated,
			TwoPass:            true,
			BehaviorFloor:      memory.SessionGlobalRuleReserve,
			BehaviorCategories: []string{"gotcha", "convention", "preference"},
			DemotionThreshold:  memory.SessionGlobalDemotionThreshold,
			DropDemotedLosers:  true,
		}}
		var ids []string
		for _, it := range run(t, s, req).Items {
			ids = append(ids, it.ID)
		}
		return ids
	}
	plain, linked := render(false), render(true)
	if len(plain) != memory.SessionGlobalCap || !slices.Equal(plain, linked) {
		t.Errorf("rendered ids changed with one unrelated duplicate link:\n without %v\n with    %v", plain, linked)
	}
}
