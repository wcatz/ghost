package memory

import (
	"context"
	"testing"
)

func TestGlobalPromotionFailurePreservesValidityAndVerified(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_insert BEFORE INSERT ON memories
		WHEN NEW.project_id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global promotion failure'); END
	`); err != nil {
		t.Fatal(err)
	}
	vfrom := "2026-01-01T00:00:00Z"
	vuntil := "2027-01-01T00:00:00Z"
	verified := "2026-06-01T00:00:00Z"
	_, _, _, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		nil,
		[]Memory{{Category: "fact", Content: "global fact", Source: "reflection", Importance: 0.6,
			ValidFrom: &vfrom, ValidUntil: &vuntil, VerifiedAt: &verified}},
		"", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	rows, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatal(err)
	}
	var got *Memory
	for i := range rows {
		if rows[i].Content == "global fact" {
			got = &rows[i]
			break
		}
	}
	if got == nil {
		t.Fatal("memory not found")
	}
	if got.ValidFrom == nil || *got.ValidFrom != vfrom {
		t.Fatalf("ValidFrom=%v want %q", got.ValidFrom, vfrom)
	}
	if got.ValidUntil == nil || *got.ValidUntil != vuntil {
		t.Fatalf("ValidUntil=%v want %q", got.ValidUntil, vuntil)
	}
	if got.VerifiedAt == nil || *got.VerifiedAt != verified {
		t.Fatalf("VerifiedAt=%v want %q", got.VerifiedAt, verified)
	}
	if counts, cerr := s.MemoryEvidenceCounts(ctx, got.ID); cerr != nil || counts.Verified == 0 {
		t.Fatalf("returned row %s has verified_at but no verification record (counts=%+v err=%v)", got.ID, counts, cerr)
	}
}

func TestGlobalEnsureFailurePreservesValidityAndVerified(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatal(err)
	}
	vfrom := "2026-01-01T00:00:00Z"
	vuntil := "2027-01-01T00:00:00Z"
	verified := "2026-06-01T00:00:00Z"
	_, _, _, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		nil,
		[]Memory{{Category: "fact", Content: "global fact", Source: "reflection", Importance: 0.6,
			ValidFrom: &vfrom, ValidUntil: &vuntil, VerifiedAt: &verified}},
		"", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	rows, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatal(err)
	}
	var got *Memory
	for i := range rows {
		if rows[i].Content == "global fact" {
			got = &rows[i]
			break
		}
	}
	if got == nil {
		t.Fatal("memory not found")
	}
	if got.ValidFrom == nil || *got.ValidFrom != vfrom {
		t.Fatalf("ValidFrom=%v want %q", got.ValidFrom, vfrom)
	}
	if got.ValidUntil == nil || *got.ValidUntil != vuntil {
		t.Fatalf("ValidUntil=%v want %q", got.ValidUntil, vuntil)
	}
	if got.VerifiedAt == nil || *got.VerifiedAt != verified {
		t.Fatalf("VerifiedAt=%v want %q", got.VerifiedAt, verified)
	}
	if counts, cerr := s.MemoryEvidenceCounts(ctx, got.ID); cerr != nil || counts.Verified == 0 {
		t.Fatalf("returned row %s has verified_at but no verification record (counts=%+v err=%v)", got.ID, counts, cerr)
	}
}
