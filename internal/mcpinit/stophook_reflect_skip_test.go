package mcpinit

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// seedHookMemory inserts one memory row into the project in the hook store.
func seedHookMemory(t *testing.T, dataHome, projectID, content, source string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	if _, err := memory.NewStore(db, nil).Create(context.Background(), projectID, memory.Memory{
		Category:   "fact",
		Content:    content,
		Source:     source,
		Importance: 0.5,
	}); err != nil {
		t.Fatalf("seed memory: %v", err)
	}
}

// setupNoLLMHookProject plants a project whose sessions map to id and makes
// every CLI binary unavailable on the hook's PATH.
func setupNoLLMHookProject(t *testing.T, id string) (string, string) {
	t.Helper()
	dataHome := isolatedHome(t)
	writeGhostConfigFile(t, "reflection:\n  auto_reflect: true\n")
	t.Setenv("PATH", t.TempDir())
	for _, k := range []string{"GHOST_CLI_CLAUDE_BINARY", "GHOST_CLI_OPENCODE_BINARY", "GHOST_CLI_CODEX_BINARY", "GHOST_CLI_GOOSE_BINARY"} {
		t.Setenv(k, filepath.Join(t.TempDir(), "missing-"+strings.ToLower(k)))
	}
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	seedProject(t, dataHome, id, canonical, "Reflect Project")
	return dataHome, canonical
}

func TestSpawnLifecycleReflectNoBackendFrozenOnlyProjectRecordsNoMarker(t *testing.T) {
	const id = "frozen-hook"
	dataHome, projDir := setupNoLLMHookProject(t, id)
	seedHookMemory(t, dataHome, id, "the user wrote this by hand", "manual")

	seen := captureLifecycleChild(t)
	spawnLifecycleIfConfigured(projDir, "claude-code", io.Discard)

	if len(*seen) != 0 {
		t.Errorf("lifecycle child was started for a frozen-only project: %v", *seen)
	}
	marker := filepath.Join(dataHome, "ghost", projectMarkerFile(id))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		b, _ := os.ReadFile(marker) //nolint:gosec // a path this test chose
		t.Errorf("the hook recorded a no-backend failure for a frozen-only project (stat err = %v):\n%s", err, b)
	}
}

// seedHookConsolidatableRows fills the already-seeded project with n rows that
// reflect may consolidate, in one transaction so a few thousand cost little.
func seedHookConsolidatableRows(t *testing.T, dataHome, projectID string, n int) {
	t.Helper()
	db, err := memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at)
			 VALUES (?, 'fact', ?, 'mcp', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			projectID, "note "+strings.Repeat("x", i%5)); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnLifecycleReflectNoBackendOverBoundProjectRecordsNoMarker(t *testing.T) {
	const id = "overbound-hook"
	dataHome, projDir := setupNoLLMHookProject(t, id)
	seedHookConsolidatableRows(t, dataHome, id, 2001)

	seen := captureLifecycleChild(t)
	spawnLifecycleIfConfigured(projDir, "claude-code", io.Discard)

	if len(*seen) != 0 {
		t.Errorf("lifecycle child was started without a CLI binary: %v", *seen)
	}
	marker := filepath.Join(dataHome, "ghost", projectMarkerFile(id))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		b, _ := os.ReadFile(marker) //nolint:gosec // a path this test chose
		t.Errorf("the hook recorded a no-backend failure for an over-bound project (stat err = %v):\n%s", err, b)
	}
}

func TestSpawnLifecycleReflectNoBackendWithInputStillRecordsMarker(t *testing.T) {
	const id = "input-hook"
	dataHome, projDir := setupNoLLMHookProject(t, id)
	seedHookMemory(t, dataHome, id, "a consolidatable note", "mcp")

	seen := captureLifecycleChild(t)
	spawnLifecycleIfConfigured(projDir, "claude-code", io.Discard)

	if len(*seen) != 0 {
		t.Errorf("lifecycle child was started without a CLI binary: %v", *seen)
	}
	marker := filepath.Join(dataHome, "ghost", projectMarkerFile(id))
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the hook recorded no failure marker for a project with input: %v", err)
	}
	if !strings.Contains(string(b), NoLLMBackendError) {
		t.Errorf("marker %q does not record the missing backend", b)
	}
}
