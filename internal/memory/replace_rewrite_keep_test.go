package memory

import (
	"context"
	"testing"
)

// TestReplaceNonManualRewriteDoesNotClaimKeptRow pins the order independence of
// content-keyed reuse: a rewrite whose text equals a kept row's text must leave
// that row to the keep emission, whichever emission comes first, and mint its
// own successor absorbing the rewrite source.
func TestReplaceNonManualRewriteDoesNotClaimKeptRow(t *testing.T) {
	const (
		memcached = "the queue backend is memcached lists"
		redis     = "the queue backend is redis lists"
	)
	for _, tc := range []struct {
		name         string
		rewriteFirst bool
	}{
		{name: "rewrite before keep", rewriteFirst: true},
		{name: "keep before rewrite", rewriteFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			aID, err := s.Create(ctx, testProject, Memory{
				Category: "fact", Content: memcached, Source: "mcp", Importance: 0.5,
				Tags: []string{}, Agent: "claude-code",
			})
			if err != nil {
				t.Fatalf("Create A: %v", err)
			}
			bID, err := s.Create(ctx, testProject, Memory{
				Category: "fact", Content: redis, Source: "mcp", Importance: 0.5,
				Tags: []string{}, Agent: "codex",
			})
			if err != nil {
				t.Fatalf("Create B: %v", err)
			}
			if _, err := s.db.ExecContext(ctx,
				`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`,
				"2026-01-02 00:00:00", "2026-01-02 00:00:00", bID); err != nil {
				t.Fatalf("backdate B: %v", err)
			}
			if _, err := s.db.ExecContext(ctx,
				`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`,
				"2026-01-01 00:00:00", "2026-01-01 00:00:00", aID); err != nil {
				t.Fatalf("backdate A: %v", err)
			}

			rewrite := Memory{
				Category: "fact", Content: redis, Importance: 0.5, Tags: []string{},
				ReplacesIDs: []string{aID},
			}
			keep := Memory{Category: "fact", Content: redis, Importance: 0.5, Tags: []string{}, RestatesID: bID}
			emitted := []Memory{rewrite, keep}
			if !tc.rewriteFirst {
				emitted = []Memory{keep, rewrite}
			}
			if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, emitted, "", nil); err != nil {
				t.Fatalf("ReplaceNonManual: %v", err)
			}

			all, err := s.GetAll(ctx, testProject, -1)
			if err != nil {
				t.Fatalf("GetAll: %v", err)
			}
			if len(all) != 2 {
				t.Fatalf("project holds %d rows, want the kept row and one successor: %+v", len(all), all)
			}
			kept := getOne(t, s, bID)
			if kept.Content != redis || kept.Source != "mcp" || kept.Agent != "codex" {
				t.Errorf("kept row = {content %q, source %q, agent %q}, want its own text, mcp and codex",
					kept.Content, kept.Source, kept.Agent)
			}
			if kept.CreatedAt != "2026-01-02 00:00:00" || kept.UpdatedAt != "2026-01-02 00:00:00" {
				t.Errorf("kept row stamps = {created %q, updated %q}, want both 2026-01-02 00:00:00",
					kept.CreatedAt, kept.UpdatedAt)
			}
			var successor *Memory
			for i := range all {
				if all[i].ID != bID {
					successor = &all[i]
				}
			}
			if successor == nil {
				t.Fatalf("the rewrite produced no successor row: %+v", all)
			}
			if successor.Content != redis || successor.Source != "reflection" || successor.Agent != "claude-code" {
				t.Errorf("rewrite successor = {content %q, source %q, agent %q}, want redis, reflection and claude-code",
					successor.Content, successor.Source, successor.Agent)
			}
		})
	}
}

// TestReplaceNonManualRestatedRowWithChangedContentInvalidatesCaches pins that a
// keep/pass-through emission can restate a row by id while carrying different
// content (for example after clamping). Reusing the row must not leave derived
// caches computed for the old content behind.
func TestReplaceNonManualRestatedRowWithChangedContentInvalidatesCaches(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	oldContent := "the queue backend is redis lists and this is the original long note"
	newContent := "the queue backend is redis lists and this is the clamped note"
	id, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: oldContent, Source: "mcp", Importance: 0.5,
		Tags: []string{"queue"}, Agent: "codex",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	vec := []float32{1, 0, 0}
	if err := s.StoreEmbedding(ctx, id, vec, "test-model"); err != nil {
		t.Fatalf("StoreEmbedding: %v", err)
	}
	if err := s.MarkLinkScanned(ctx, id, vec); err != nil {
		t.Fatalf("MarkLinkScanned: %v", err)
	}

	_, _, _, _, err = s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "fact", Content: newContent, Importance: 0.5, Tags: []string{"queue"},
		RestatesID: id,
	}}, "", nil)
	if err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	got := getOne(t, s, id)
	if got.Content != newContent {
		t.Fatalf("content = %q, want %q", got.Content, newContent)
	}
	if _, err := s.GetEmbedding(ctx, id); err == nil {
		t.Error("embedding should be deleted after content change during restated reuse")
	}
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM link_scans WHERE memory_id = ?`, id).Scan(&n); err != nil {
		t.Fatalf("count link_scans: %v", err)
	}
	if n != 0 {
		t.Error("link_scans row should be deleted after content change during restated reuse")
	}
}
