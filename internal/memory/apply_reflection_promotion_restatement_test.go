package memory

import (
	"context"
	"testing"
)

func TestPromotedRestatementInheritsSourceState(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	title, decision, rationale := "Ship the relay through the bastion", "route every relay deployment via ssh to bastion", "it is the only egress path"
	decID, compID, _, err := s.RecordDecision(ctx, testProject, title, decision, rationale, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET retention='session', expires_at=datetime('now','+1 day'), agent='claude-code' WHERE id=?`, compID); err != nil {
		t.Fatal(err)
	}
	other, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "the local build uses make", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	compContent, _ := decisionCompanionContent(title, decision, rationale)
	global := Memory{Category: "decision", Content: compContent, Importance: 0.9, Source: "reflection", RestatesID: compID}
	project := Memory{Category: "fact", Content: "the local build uses make", Importance: 0.5, RestatesID: other}
	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, []Memory{project}, []Memory{global}, "", true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if promoted != 1 || len(kept) != 0 {
		t.Fatalf("promoted=%d kept=%d", promoted, len(kept))
	}
	if rowExists(t, s, compID) {
		t.Fatal("restated companion still live in project")
	}
	var id, retention, agent, ref string
	if err := s.db.QueryRowContext(ctx, `SELECT id, retention, COALESCE(agent,''), COALESCE(source_ref,'') FROM memories WHERE project_id='_global' AND content=?`, compContent).Scan(&id, &retention, &agent, &ref); err != nil {
		t.Fatal(err)
	}
	if retention != RetentionSession {
		t.Errorf("retention=%q want session", retention)
	}
	if agent != "claude-code" {
		t.Errorf("agent=%q want claude-code", agent)
	}
	if !sourceRefNamesDecision(ref, decID) {
		t.Errorf("source_ref=%q want decision:%s", ref, decID)
	}
	var rel string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(related_id,'') FROM memory_history WHERE memory_id=? AND phase='delete' ORDER BY rowid DESC LIMIT 1`, compID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	if rel != id {
		t.Errorf("delete successor=%q want %s", rel, id)
	}
	var carried int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memory_provenance WHERE memory_id=? AND carried_from=?`, id, compID).Scan(&carried); err != nil {
		t.Fatal(err)
	}
	if carried == 0 {
		t.Errorf("no evidence carried from companion")
	}
	newDec, _, _, err := s.RecordDecision(ctx, testProject, "Ship the relay through the bastion v2", "use tailscale", "cheaper", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := s.SupersedeDecisionReport(ctx, testProject, decID, newDec)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Retired) != 1 || rep.Retired[0] != id {
		t.Errorf("retirement=%+v want promoted %s retired", rep, id)
	}
}
func TestCarryEvidenceTxDoesNotDuplicateOnRerun(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	source, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "source fact", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "target fact", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	padEvidence(t, s, source, 2)

	carry := func() {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback() //nolint:errcheck
		if err := carryEvidenceTx(ctx, tx, target, []string{source}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	carry()
	carry()

	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memory_provenance WHERE memory_id=? AND carried_from=?`, target, source).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("carried rows = %d, want 2 (no duplicates on rerun)", n)
	}
}

func TestCarryEvidenceTxCarriesNewSourceEvidenceOnce(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	source, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "source fact", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "target fact", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	padEvidence(t, s, source, 2)

	carry := func() {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback() //nolint:errcheck
		if err := carryEvidenceTx(ctx, tx, target, []string{source}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}

	carry()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO memory_provenance (memory_id, kind, agent, observed_at) VALUES (?, 'verified', 'agent-new', datetime('now'))`, source); err != nil {
		t.Fatal(err)
	}
	carry()

	var carried, newRows int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memory_provenance WHERE memory_id=? AND carried_from=?`, target, source).Scan(&carried); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memory_provenance WHERE memory_id=? AND carried_from=? AND agent='agent-new'`, target, source).Scan(&newRows); err != nil {
		t.Fatal(err)
	}
	if carried != 3 || newRows != 1 {
		t.Fatalf("carried rows=%d new rows=%d, want 3 and 1", carried, newRows)
	}
}
