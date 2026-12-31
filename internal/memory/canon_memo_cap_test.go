package memory

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestCanonMemoKeepsWarmAbove4096Projects(t *testing.T) {
	ctx := context.Background()
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := NewStore(db, logger)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	// Create >4096 projects to exercise the memo cap.
	const numProjects = 5000
	for i := 0; i < numProjects; i++ {
		dir := filepath.Join(root, fmt.Sprintf("workspace-%05d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll workspace-%05d: %v", i, err)
		}
		if err := s.EnsureProject(ctx, fmt.Sprintf("id-%05d", i), dir, fmt.Sprintf("name-%05d", i)); err != nil {
			t.Fatalf("EnsureProject workspace-%05d: %v", i, err)
		}
	}

	// Resolve a path. This walks every stored path through s.canon.lookup.
	firstWorkspace := filepath.Join(root, "workspace-00001")
	id, _, err := s.ResolveProject(ctx, firstWorkspace)
	if err != nil {
		t.Fatalf("ResolveProject: %v", err)
	}
	if id != "id-00001" {
		t.Fatalf("expected id-00001, got %q", id)
	}

	// The memo must retain entries for all projects after resolving.
	// Before the fix, the cap discarded the whole map on insert once full,
	// leaving only the tail (5000-4096=904) entries.
	s.canon.mu.Lock()
	n := len(s.canon.entries)
	s.canon.mu.Unlock()
	if n < numProjects {
		t.Fatalf("memo has %d entries after resolve, want at least %d (map was discarded by cap)", n, numProjects)
	}
}
