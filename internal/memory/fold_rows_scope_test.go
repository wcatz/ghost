package memory

import (
	"context"
	"testing"
)

func TestFoldRowsRefusesScopeConflictWithSurvivor(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	mk := func(scope map[string]string, importance float32) FoldRow {
		t.Helper()
		memID, err := s.Create(ctx, testProject, Memory{
			Category:   "fact",
			Content:    "the api url is https://api.internal",
			Source:     "reflection",
			Importance: importance,
			Scope:      scope,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE memories SET created_at = '2026-01-01 00:00:00' WHERE id = ?`, memID); err != nil {
			t.Fatalf("stamp: %v", err)
		}
		r := FoldRow{ID: memID}
		if err := s.db.QueryRowContext(ctx, `SELECT content, updated_at FROM memories WHERE id = ?`, memID).Scan(&r.Content, &r.UpdatedAt); err != nil {
			t.Fatalf("read: %v", err)
		}
		return r
	}

	survivor := mk(map[string]string{"environment": "production"}, 0.5)
	folded := mk(map[string]string{"environment": "staging"}, 0.9)

	res, err := s.FoldRows(ctx, testProject, []FoldCluster{{Survivor: survivor, Folded: []FoldRow{folded}}}, "")
	if err != nil {
		t.Fatalf("FoldRows: %v", err)
	}
	if len(res.Folded) != 0 || res.Clusters != 0 {
		t.Fatalf("expected no fold across conflicting scopes, got folded=%v clusters=%d skipped=%+v", res.Folded, res.Clusters, res.Skipped)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].ID != folded.ID || res.Skipped[0].Reason != "scope conflicts with survivor" {
		t.Fatalf("unexpected skips: %+v", res.Skipped)
	}

	var gotScope string
	var gotImp float64
	if err := s.db.QueryRowContext(ctx, `SELECT scope, importance FROM memories WHERE id = ?`, survivor.ID).Scan(&gotScope, &gotImp); err != nil {
		t.Fatalf("read survivor: %v", err)
	}
	if gotScope != `{"environment":"production"}` {
		t.Fatalf("survivor scope changed: %s", gotScope)
	}
	if gotImp != 0.5 {
		t.Fatalf("survivor importance changed: %v", gotImp)
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories WHERE id = ?`, folded.ID).Scan(&exists); err != nil {
		t.Fatalf("count folded: %v", err)
	}
	if exists != 1 {
		t.Fatalf("folded row should still exist, count=%d", exists)
	}
}
