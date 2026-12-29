package assemble

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

type asOfSupersedeFixture struct {
	target     string
	superseder string
	res        Result
}

func runAsOfSupersedeFixture(t *testing.T, fillers int, supersederImportance float32, pinned bool, cutoff float64) asOfSupersedeFixture {
	t.Helper()
	ctx := context.Background()
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := memory.NewStore(db, nil)
	if err := s.EnsureProject(ctx, "proj", "/src/proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	mk := func(content string, importance float32) string {
		t.Helper()
		id, err := s.Create(ctx, "proj", memory.Memory{
			Category: "fact", Content: content, Source: "manual", Importance: importance,
		})
		if err != nil {
			t.Fatalf("Create(%q): %v", content, err)
		}
		return id
	}
	target := mk("zebra target claim", 0.9)
	for i := 0; i < fillers; i++ {
		mk(fmt.Sprintf("zebra filler %02d", i), 0.8)
	}
	superseder := mk("zebra replacement claim", supersederImportance)
	if pinned {
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, superseder); err != nil {
			t.Fatalf("pin superseder: %v", err)
		}
	}
	if err := s.CreateLink(ctx, superseder, target, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	now := time.Now().UTC()
	at := now.Add(time.Hour)
	res := run(t, s, Request{
		ProjectID: "proj", Query: "zebra", Source: SourceSearch,
		Condition: CondFTSOnly, Now: now, AsOf: &at,
		Budget: Budget{MaxItems: 40}, RelevanceCutoff: cutoff,
	})
	return asOfSupersedeFixture{target: target, superseder: superseder, res: res}
}

func itemIndex(res Result, id string) int {
	for i, it := range res.Items {
		if it.ID == id {
			return i
		}
	}
	return -1
}

// TestAsOfSupersedeTailDemotesTargetOnThePage: a superseder that ranked past
// the retrieval window joins the answer as backfill tail. The target stays in
// the answer and ranks behind its live superseder when both are rendered.
func TestAsOfSupersedeTailDemotesTargetOnThePage(t *testing.T) {
	f := runAsOfSupersedeFixture(t, 39, 0.1, true, 0.63)
	targetPos, supersederPos := itemIndex(f.res, f.target), itemIndex(f.res, f.superseder)
	if targetPos < 0 || supersederPos < 0 {
		t.Fatalf("items missing target or superseder: target=%d superseder=%d items=%v", targetPos, supersederPos, itemIDs(f.res.Items))
	}
	if targetPos < supersederPos {
		t.Errorf("target at %d ranks above its live superseder at %d in %v", targetPos, supersederPos, itemIDs(f.res.Items))
	}
}

// TestAsOfSupersedeKeepsTargetInsideItemBudget: demotion must not push a
// target out of the item bound, and a superseder that is not rendered must not
// move its target off the page.
func TestAsOfSupersedeKeepsTargetInsideItemBudget(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		fillers              int
		supersederImportance float32
		pinned               bool
		cutoff               float64
		wantSuperseder       bool
	}{
		{"superseder and target in window", 60, 0.85, false, 0, true},
		{"pinned superseder past budget", 60, 0.1, true, 0, false},
		{"unpinned superseder past budget", 60, 0.1, false, 0, false},
		{"issue store with cutoff zero", 39, 0.1, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := runAsOfSupersedeFixture(t, tc.fillers, tc.supersederImportance, tc.pinned, tc.cutoff)
			targetPos, supersederPos := itemIndex(f.res, f.target), itemIndex(f.res, f.superseder)
			if targetPos < 0 {
				t.Fatalf("target missing from items=%v", itemIDs(f.res.Items))
			}
			if tc.wantSuperseder && supersederPos < 0 {
				t.Fatalf("superseder missing from items=%v", itemIDs(f.res.Items))
			}
			if !tc.wantSuperseder && supersederPos >= 0 {
				t.Errorf("superseder unexpectedly rendered at %d in %v", supersederPos, itemIDs(f.res.Items))
			}
			if supersederPos >= 0 && targetPos < supersederPos {
				t.Errorf("target at %d ranks above its live superseder at %d in %v", targetPos, supersederPos, itemIDs(f.res.Items))
			}
		})
	}
}
