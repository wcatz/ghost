package assemble

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestAsOfSupersedeTailDemotesTargetOnThePage: a superseder that ranks just
// past the retrieval window is carried into the answer as tail and survives
// the relevance cutoff because it is pinned. When it is on the same page as
// its target, the target must be demoted behind it rather than ranking first
// above the live replacement.
func TestAsOfSupersedeTailDemotesTargetOnThePage(t *testing.T) {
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
	for i := 0; i < 39; i++ {
		mk(fmt.Sprintf("zebra filler %02d", i), 0.8)
	}
	superseder := mk("zebra replacement claim", 0.1)
	if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, superseder); err != nil {
		t.Fatalf("pin superseder: %v", err)
	}
	if err := s.CreateLink(ctx, superseder, target, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	now := time.Now().UTC()
	at := now.Add(time.Hour)
	res := run(t, s, Request{
		ProjectID: "proj", Query: "zebra", Source: SourceSearch,
		Condition: CondFTSOnly, Now: now, AsOf: &at,
		Budget: Budget{MaxItems: 40}, RelevanceCutoff: 0.63,
	})
	ids := itemIDs(res.Items)
	targetPos, supersederPos := -1, -1
	for i, id := range ids {
		switch id {
		case target:
			targetPos = i
		case superseder:
			supersederPos = i
		}
	}
	if targetPos < 0 || supersederPos < 0 {
		t.Fatalf("items missing target or superseder: target=%d superseder=%d items=%v", targetPos, supersederPos, ids)
	}
	if targetPos < supersederPos {
		t.Errorf("target at %d ranks above its live superseder at %d in %v", targetPos, supersederPos, ids)
	}
}
