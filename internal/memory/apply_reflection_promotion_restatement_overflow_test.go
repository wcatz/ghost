package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestPromotedRestatementOverflowRecountsRestatedSourceLinks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	makeDecisions := func(n int, prefix string) []string {
		refs := make([]string, 0, n)
		for i := 0; i < n; i++ {
			decID, _, _, err := s.RecordDecision(ctx, testProject, fmt.Sprintf("%s %d", prefix, i), fmt.Sprintf("choice %d", i), "because", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			refs = append(refs, "decision:"+decID)
		}
		return refs
	}
	targetRefs := makeDecisions(7, "target overflow")
	sourceRefs := makeDecisions(7, "source overflow")

	const text = "restated fact promoted into an existing global row"
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ghost_state (project_id) VALUES ('_global')`); err != nil {
		t.Fatal(err)
	}
	globalID, err := s.Create(ctx, GlobalProjectID, Memory{Category: "fact", Content: text, Source: "reflection", Importance: 0.9})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET source_ref=? WHERE id=?`, strings.Join(targetRefs, ","), globalID); err != nil {
		t.Fatal(err)
	}

	sourceID, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "project source row", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET source_ref=? WHERE id=?`, strings.Join(sourceRefs, ","), sourceID); err != nil {
		t.Fatal(err)
	}

	global := Memory{Category: "fact", Content: text, Importance: 0.9, Source: "reflection", RestatesID: sourceID}
	project := Memory{Category: "fact", Content: "unrelated project fact", Importance: 0.5}
	_, promoted, kept, _, globalDropped, _, _, _, err := s.ApplyReflection(ctx, testProject, []Memory{project}, []Memory{global}, "", true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if promoted != 0 || len(kept) != 0 {
		t.Fatalf("promoted=%d kept=%d want refused", promoted, len(kept))
	}
	if globalDropped.Overflow != 1 {
		t.Fatalf("globalDropped=%+v want one overflow", globalDropped)
	}
	if globalDropped.OverflowLinks != 14 {
		t.Fatalf("overflow links=%d want 14", globalDropped.OverflowLinks)
	}
}

func TestGlobalOnlyPromotionOverflowIsRefused(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	makeDecisions := func(n int, prefix string) []string {
		refs := make([]string, 0, n)
		for i := 0; i < n; i++ {
			decID, _, _, err := s.RecordDecision(ctx, testProject, fmt.Sprintf("%s %d", prefix, i), fmt.Sprintf("choice %d", i), "because", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			refs = append(refs, "decision:"+decID)
		}
		return refs
	}
	targetRefs := makeDecisions(7, "global target overflow")
	sourceRefs := makeDecisions(7, "global source overflow")

	const text = "global-only restatement promoted into an existing global row"
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ghost_state (project_id) VALUES ('_global')`); err != nil {
		t.Fatal(err)
	}
	globalID, err := s.Create(ctx, GlobalProjectID, Memory{Category: "fact", Content: text, Source: "reflection", Importance: 0.9})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET source_ref=? WHERE id=?`, strings.Join(targetRefs, ","), globalID); err != nil {
		t.Fatal(err)
	}
	sourceID, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "global-only project source row", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET source_ref=? WHERE id=?`, strings.Join(sourceRefs, ","), sourceID); err != nil {
		t.Fatal(err)
	}

	global := Memory{Category: "fact", Content: text, Importance: 0.9, Source: "reflection", RestatesID: sourceID}
	preserved, promoted, kept, _, globalDropped, _, _, _, err := s.ApplyReflection(ctx, testProject, nil, []Memory{global}, "", true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if promoted != 0 || len(kept) != 0 {
		t.Fatalf("promoted=%d kept=%d want refused", promoted, len(kept))
	}
	if globalDropped.Overflow != 1 || globalDropped.OverflowLinks != 14 {
		t.Fatalf("globalDropped=%+v want one overflow of 14 links", globalDropped)
	}
	if !rowExists(t, s, sourceID) {
		t.Fatal("claimed source was not kept live")
	}
	found := false
	for _, id := range preserved {
		if id == sourceID {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("claimed source %s missing from preserved %v", sourceID, preserved)
	}
	if globalDropped.RefusalKept != 1 {
		t.Errorf("RefusalKept=%d want 1", globalDropped.RefusalKept)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE project_id=? AND content=?`, testProject, text).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("refused candidate written back to project %d time(s)", n)
	}
}
