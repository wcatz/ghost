package memory

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestMoveLinksToSuccessorDoesNotResurrectWithdrawnSupersedes(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	a := makeMemory(t, s, "A")
	b := makeMemory(t, s, "B")
	c := makeMemory(t, s, "C")

	// A --supersedes--> B (live), then withdrawn.
	if err := s.CreateLink(ctx, a, b, "supersedes", 0.9, "llm"); err != nil {
		t.Fatalf("CreateLink A->B: %v", err)
	}
	if n, err := s.InvalidateLink(ctx, a, b, "supersedes"); err != nil || n != 1 {
		t.Fatalf("InvalidateLink A->B = %d, %v", n, err)
	}

	// C --supersedes--> B (live).
	if err := s.CreateLink(ctx, c, b, "supersedes", 0.8, "llm"); err != nil {
		t.Fatalf("CreateLink C->B: %v", err)
	}

	// Move C's links to successor A (the ReplaceNonManual/fold rewrite path).
	s.mu.Lock()
	tx, lock, err := s.beginWrite(ctx, "test-move-links")
	if err != nil {
		s.mu.Unlock()
		t.Fatalf("beginWrite: %v", err)
	}
	if err := moveLinksToSuccessorTx(ctx, tx, c, a); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		t.Fatalf("moveLinksToSuccessorTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		t.Fatalf("Commit: %v", err)
	}
	lock.reportHold("test-move-links", time.Now())
	s.mu.Unlock()

	// A->B supersedes must remain withdrawn.
	var invalidatedAt sql.NullString
	var strength float64
	err = s.db.QueryRowContext(ctx, `
		SELECT strength, invalidated_at
		FROM memory_links
		WHERE source_id = ? AND target_id = ? AND relation = 'supersedes'
	`, a, b).Scan(&strength, &invalidatedAt)
	if err != nil {
		t.Fatalf("query A->B link: %v", err)
	}
	if !invalidatedAt.Valid {
		t.Fatalf("withdrawn A->B supersedes was resurrected (strength=%v invalidated_at=NULL)", strength)
	}
}
