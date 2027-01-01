package memory

import (
	"context"
	"testing"
)

func TestReplaceNonManualFreshInsertInheritsVerifiedEvidence(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	a, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "source A", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	b, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "source B", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}

	// Force the legacy/CreateFromCorpus-like shape: verified_at set on the
	// memories row but no verification-stamp-carrying evidence record.
	stamp := "2026-01-02 15:04:05"
	for _, id := range []string{a, b} {
		if _, err := s.db.ExecContext(ctx, `UPDATE memories SET verified_at = ? WHERE id = ?`, stamp, id); err != nil {
			t.Fatalf("set verified_at on %s: %v", id, err)
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM memory_provenance WHERE memory_id = ?`, id); err != nil {
			t.Fatalf("delete provenance for %s: %v", id, err)
		}
	}

	_, _, _, _, err = s.ReplaceNonManual(ctx, testProject, []Memory{
		{Category: "fact", Content: "merged AB", Importance: 0.6, ReplacesIDs: []string{a, b}},
	}, "", nil)
	if err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	all, err := s.GetAll(ctx, testProject, 100)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("project holds %d memories, want 1", len(all))
	}
	got := all[0]
	if got.VerifiedAt == nil || *got.VerifiedAt == "" {
		t.Fatalf("successor verified_at = %v, want inherited stamp", got.VerifiedAt)
	}

	counts, err := s.MemoryEvidenceCounts(ctx, got.ID)
	if err != nil {
		t.Fatalf("MemoryEvidenceCounts: %v", err)
	}
	if counts.Verified == 0 {
		t.Fatalf("successor has verified_at but no verification-stamp-carrying evidence record (counts=%+v)", counts)
	}

	var n int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM memory_provenance
		WHERE memory_id = ? AND (kind = 'verified' OR (verified_at IS NOT NULL AND verified_at != ''))`,
		got.ID,
	).Scan(&n); err != nil {
		t.Fatalf("count verification evidence: %v", err)
	}
	if n == 0 {
		t.Fatalf("expected verification-stamp-carrying provenance row for successor %s", got.ID)
	}
}

func TestReplaceNonManualReuseInheritsVerifiedEvidence(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	// R will be reused (same content as emission). It starts without verified_at.
	r, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "same content", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create R: %v", err)
	}
	// S is absorbed and has verified_at on row but no verification evidence rows.
	sID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "source S", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create S: %v", err)
	}

	stamp := "2026-01-02 15:04:05"
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET verified_at = ? WHERE id = ?`, stamp, sID); err != nil {
		t.Fatalf("set verified_at on S: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM memory_provenance WHERE memory_id = ?`, sID); err != nil {
		t.Fatalf("delete provenance for S: %v", err)
	}
	// Also ensure R has no verification evidence to make the assertion sharp.
	if _, err := s.db.ExecContext(ctx, `UPDATE memories SET verified_at = NULL WHERE id = ?`, r); err != nil {
		t.Fatalf("clear verified_at on R: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM memory_provenance WHERE memory_id = ? AND (kind = 'verified' OR verified_at IS NOT NULL)`, r); err != nil {
		t.Fatalf("clear verified provenance for R: %v", err)
	}

	_, _, _, _, err = s.ReplaceNonManual(ctx, testProject, []Memory{
		{Category: "fact", Content: "same content", Importance: 0.6, ReplacesIDs: []string{sID}},
	}, "", nil)
	if err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	rows, err := s.GetByIDs(ctx, []string{r})
	if err != nil || len(rows) == 0 {
		t.Fatalf("GetByIDs(%s): err=%v len=%d", r, err, len(rows))
	}
	got := rows[0]
	if got.VerifiedAt == nil || *got.VerifiedAt == "" {
		t.Fatalf("reused row verified_at = %v, want inherited stamp", got.VerifiedAt)
	}

	counts, err := s.MemoryEvidenceCounts(ctx, r)
	if err != nil {
		t.Fatalf("MemoryEvidenceCounts: %v", err)
	}
	if counts.Verified == 0 {
		t.Fatalf("reused row has verified_at but no verification-stamp-carrying evidence record (counts=%+v)", counts)
	}

	var n int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM memory_provenance
		WHERE memory_id = ? AND (kind = 'verified' OR (verified_at IS NOT NULL AND verified_at != ''))`,
		r,
	).Scan(&n); err != nil {
		t.Fatalf("count verification evidence: %v", err)
	}
	if n == 0 {
		t.Fatalf("expected verification-stamp-carrying provenance row for reused row %s", r)
	}
}
