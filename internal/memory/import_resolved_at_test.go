package memory

import (
	"context"
	"testing"
)

// An empty resolved_at is no resolution claim and is stored as NULL, exactly
// as an absent one is: queries that test resolved_at IS NULL must keep the row.
func TestImportMemoryStoresAnEmptyResolvedAtAsNull(t *testing.T) {
	for _, tc := range []struct {
		name       string
		resolvedAt *string
	}{
		{"empty stamps no claim", stampPtr("")},
		{"absent stamps no claim", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, err := importStampFixture(t, PortableMemory{
				ID:         "m-blank-resolved",
				ResolvedAt: tc.resolvedAt,
			}, true)
			if err != nil {
				t.Fatalf("ImportMemory: %v", err)
			}
			if row == nil {
				t.Fatal("no row was written")
			}
			if row.ResolvedAt != nil {
				t.Errorf("stored resolved_at = %q, want NULL", derefStamp(row.ResolvedAt))
			}
		})
	}
}

// A stated resolved_at is a real claim, in the stored layout, and stays
// resolved: the empty-stamp rule must not eat a genuine stamp.
func TestImportMemoryKeepsAStatedResolvedAt(t *testing.T) {
	row, err := importStampFixture(t, PortableMemory{
		ID:         "m-resolved",
		ResolvedAt: stampPtr("2026-01-01 00:00:00"),
	}, true)
	if err != nil {
		t.Fatalf("ImportMemory: %v", err)
	}
	if row == nil {
		t.Fatal("no row was written")
	}
	if derefStamp(row.ResolvedAt) != "2026-01-01 00:00:00" {
		t.Errorf("stored resolved_at = %q, want %q", derefStamp(row.ResolvedAt), "2026-01-01 00:00:00")
	}
}

// The empty stamp must not read as resolved to the real query: the passive
// slice binds resolved_at IS NULL, so a row stored with "" would leave every
// ranked read while looking present.
func TestImportMemoryEmptyResolvedAtStaysInRankedContext(t *testing.T) {
	ctx := context.Background()
	s := portableTestStore(t)
	if err := s.EnsureProject(ctx, "p1", "/src/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	m := PortableMemory{
		ID:         "m-blank-rank",
		ProjectID:  "p1",
		Category:   "fact",
		Content:    "empty resolved stamp",
		Source:     "mcp",
		ResolvedAt: stampPtr(""),
	}
	if _, _, _, err := s.ImportMemory(ctx, m, ImportOptions{Apply: true, TrustProvenance: true}); err != nil {
		t.Fatalf("ImportMemory: %v", err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memories WHERE id = 'm-blank-rank' AND resolved_at IS NULL`).Scan(&n); err != nil {
		t.Fatalf("query: %v", err)
	}
	if n != 1 {
		t.Errorf("empty resolved_at row is not NULL-stamped: resolved_at IS NULL count = %d, want 1", n)
	}
}
