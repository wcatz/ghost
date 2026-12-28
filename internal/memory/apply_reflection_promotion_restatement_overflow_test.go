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

func TestGlobalOnlyRestatementPromotionInheritsNothing(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	title, decision, rationale := "Ship the relay through the bastion", "route every relay deployment via ssh to bastion", "it is the only egress path"
	_, compID, _, err := s.RecordDecision(ctx, testProject, title, decision, rationale, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET retention='session', expires_at=datetime('now','+1 day'), agent='claude-code' WHERE id=?`, compID); err != nil {
		t.Fatal(err)
	}
	compContent, _ := decisionCompanionContent(title, decision, rationale)
	global := Memory{Category: "decision", Content: compContent, Importance: 0.9, Source: "reflection", RestatesID: compID}
	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, nil, []Memory{global}, "", true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if promoted != 1 || len(kept) != 0 {
		t.Fatalf("promoted=%d kept=%d want 1/0", promoted, len(kept))
	}
	if !rowExists(t, s, compID) {
		t.Fatal("global-only promotion consumed the source row")
	}
	var id, retention, agent, ref string
	if err := s.db.QueryRowContext(ctx, `SELECT id, retention, COALESCE(agent,''), COALESCE(source_ref,'') FROM memories WHERE project_id='_global' AND content=?`, compContent).Scan(&id, &retention, &agent, &ref); err != nil {
		t.Fatal(err)
	}
	if retention != "project" {
		t.Errorf("retention=%q want project (no inherited tier)", retention)
	}
	if agent != "" {
		t.Errorf("agent=%q want empty (no inherited claim)", agent)
	}
	if ref != "" {
		t.Errorf("source_ref=%q want empty (no inherited link)", ref)
	}
	var carried int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memory_provenance WHERE memory_id=? AND carried_from=?`, id, compID).Scan(&carried); err != nil {
		t.Fatal(err)
	}
	if carried != 0 {
		t.Errorf("carried evidence rows=%d want 0", carried)
	}
}
