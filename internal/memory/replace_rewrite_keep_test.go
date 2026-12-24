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
