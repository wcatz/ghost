package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestRunReflectMixedScopeRefusalAndConcurrentEditReportsActionableCount drives
// the real command path with a round that has one concurrently edited row and
// two scope-refused sources. The kept-untouched note must count only the
// actionable row (1), not the refusal-kept sources.
func TestRunReflectMixedScopeRefusalAndConcurrentEditReportsActionableCount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake harness requires a POSIX shell")
	}
	dataHome := isolatedLifecycleEnv(t)
	const project = "scopegatemixed"
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s := openReflectStore(t, dataHome, project)
	prod, err := s.Create(ctx, project, memory.Memory{Category: "fact", Source: "mcp", Importance: 0.6, Content: scopeGateProdRow, Scope: map[string]string{"environment": "production"}})
	if err != nil {
		t.Fatalf("create prod: %v", err)
	}
	staging, err := s.Create(ctx, project, memory.Memory{Category: "fact", Source: "mcp", Importance: 0.6, Content: scopeGateStagingRow, Scope: map[string]string{"environment": "staging"}})
	if err != nil {
		t.Fatalf("create staging: %v", err)
	}
	edited, err := s.Create(ctx, project, memory.Memory{Category: "fact", Source: "mcp", Importance: 0.5, Content: scopeUnrelatedRow})
	if err != nil {
		t.Fatalf("create edited: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}
	if err := execBackdate(dataHome, project); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")
	harness := gatedReflectHarness(t, calls, started, release, []string{
		"merge " + prod + "," + staging + " -> " + scopeGateMergeText,
		"keep " + edited,
	})
	t.Setenv("GHOST_CLI_CLAUDE_BINARY", harness)
	t.Setenv("GHOST_SCRATCH_DIR", t.TempDir())

	report := captureStderr(t, func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			runReflectArgs(t, "reflect", project, "--tier", "cli", "--apply", "--skip-unchanged")
		}()
		waitForFile(t, started)
		db, err := openRawDB(dataHome)
		if err != nil {
			t.Errorf("open to edit: %v", err)
		} else {
			if _, err := db.Exec(`UPDATE memories SET content = ?, updated_at = datetime('now') WHERE id = ?`,
				scopeUnrelatedRow+" and on a restart", edited); err != nil {
				t.Errorf("edit the kept row: %v", err)
			}
			_ = db.Close()
		}
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Errorf("release the harness: %v", err)
		}
		<-done
	})
	t.Logf("report:\n%s", report)

	// Both refusal reasons are the precondition: one edited row plus two
	// scope-refused sources.
	if !strings.Contains(report, "1 merge(s) were refused because their sources' scopes disagree") {
		t.Fatalf("the round did not hit the scope refusal, so it is not the mix under test:\n%s", report)
	}
	if !strings.Contains(report, "1 emission(s) claiming a row that changed or was deleted were dropped") {
		t.Fatalf("the round did not drop a claim on an edited row, so it is not the mix under test:\n%s", report)
	}
	if !strings.Contains(report, "note: 1 memory(ies) were kept untouched") {
		t.Errorf("expected the note to count the one actionable kept row, got:\n%s", report)
	}
	if strings.Contains(report, "note: 3 memory(ies) were kept untouched") {
		t.Errorf("the note counted the two refusal-kept sources as actionable:\n%s", report)
	}
	if got := readReflectSignature(t, dataHome); got != "" {
		t.Errorf("a skip fingerprint was recorded over a round with an edited row: %q", got)
	}
}
