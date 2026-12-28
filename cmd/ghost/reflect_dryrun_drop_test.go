package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// A dry run must surface the same token-drop disposition that --apply enforces,
// so the preview does not present a proposal as applicable when apply will
// refuse it at the write boundary.
func TestRunReflectDryRunReportsTokenDropDisposition(t *testing.T) {
	dataHome := isolatedLifecycleEnv(t)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	s := openReflectStore(t, dataHome, "drydrop")
	id, err := s.Create(ctx, "drydrop", memory.Memory{
		Category:   "fact",
		Source:     "mcp",
		Importance: 0.6,
		Content:    "the queue consumer drains the backlog in one pass",
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}
	if err := execBackdateAges(dataHome, "drydrop"); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("GHOST_CLI_CLAUDE_BINARY", opsReflectHarness(t, calls, []string{
		"rewrite " + id + " -> " + reductionToken(),
	}))
	t.Setenv("GHOST_SCRATCH_DIR", t.TempDir())

	var out, errOut strings.Builder
	captureOutput(t, &out, &errOut, func() {
		runReflectArgs(t, "reflect", "drydrop", "--tier", "cli")
	})

	combined := out.String() + errOut.String()
	if !strings.Contains(combined, "Dry run complete. Re-run with --apply to save these results.") {
		t.Fatalf("dry run did not complete: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if !strings.Contains(combined, "<withheld:") {
		t.Errorf("dry run should redact the token-shaped proposal: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "note: consolidation proposal not applied") {
		t.Errorf("dry run missing token-drop disposition warning; stderr=%q stdout=%q", errOut.String(), out.String())
	}
	if n := countLines(t, calls); n != 1 {
		t.Fatalf("the harness answered %d rounds, want 1", n)
	}

	// Dry run must not mutate the store.
	got := readColumn(t, dataHome,
		`SELECT content FROM memories WHERE project_id = ? AND resolved_at IS NULL`, "drydrop")
	if got != "the queue consumer drains the backlog in one pass" {
		t.Errorf("dry run mutated content: %q", got)
	}
}
