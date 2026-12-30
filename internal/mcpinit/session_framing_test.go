package mcpinit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// seedLongSessionStore writes a store with one project, 20 project memories of
// 200 bytes and 3 global memories, plus a project name and/or id the caller
// chooses.
func seedLongSessionStore(t *testing.T, projectID, projectName string) (dbPath, projectPath string) {
	t.Helper()
	return seedLongSessionStoreAt(t, filepath.Join(t.TempDir(), "ghost"), projectID, projectName)
}

func seedLongSessionStoreAt(t *testing.T, ghostDir, projectID, projectName string) (dbPath, projectPath string) {
	t.Helper()
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir ghost dir: %v", err)
	}
	dbPath = filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck

	projectPath = filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatal(err)
	}
	projectPath = canonical

	insertProject(t, db, "_global", "_global", "global")
	insertProject(t, db, projectID, projectPath, projectName)

	ts := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05")
	insert := func(id, project, prefix string) {
		t.Helper()
		content := prefix + strings.Repeat("x", 200-len(prefix))
		if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, ?, 'fact', ?, 'manual', 0.5, ?, ?)`, id, project, content, ts, ts); err != nil {
			t.Fatalf("insert memory %s: %v", id, err)
		}
	}
	for i := 0; i < 20; i++ {
		insert(fmt.Sprintf("projmem%02d", i), projectID, fmt.Sprintf("project row %02d ", i))
	}
	for i := 0; i < 3; i++ {
		insert(fmt.Sprintf("globmem%02d", i), "_global", fmt.Sprintf("global row %02d ", i))
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dbPath, projectPath
}

// TestNormalSessionStartClampsLongProjectName reproduces the normal
// session-start block with a 6,000-byte stored project name: the heading and
// the project_id line must not repeat the name past the 9,000-byte cap.
func TestNormalSessionStartClampsLongProjectName(t *testing.T) {
	name := strings.Repeat("n", 6000)
	dbPath, projectPath := seedLongSessionStore(t, "proj-00", name)
	cfg := mustHookConfig(t)
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

	block := SessionBlockAt(dbPath, projectPath, cfg, now)
	if len(block) > sessionStartByteCap {
		t.Errorf("block is %d bytes, over the %d-byte cap", len(block), sessionStartByteCap)
	}
	if strings.Contains(block, name) {
		t.Error("block repeats the 6,000-byte stored project name")
	}
	if !strings.HasPrefix(block, "## Ghost context: nn") {
		t.Errorf("block heading does not carry the clamped name:\n%s", block[:min(len(block), 200)])
	}
	if !strings.Contains(block, "\nUse project_id: proj-00 for all ghost_* tool calls.\n") {
		t.Errorf("block does not print the usable project_id handle:\n%s", block[:min(len(block), 300)])
	}
}

// TestGhostContextClampsLongProjectName covers the ghost context surface, which
// renders the same ordinary session-start block through RenderSessionContext.
func TestGhostContextClampsLongProjectName(t *testing.T) {
	dataHome := isolatedHome(t)
	name := strings.Repeat("n", 6000)
	_, projectPath := seedLongSessionStoreAt(t, filepath.Join(dataHome, "ghost"), "proj-00", name)

	block := RenderSessionContext(projectPath)
	if len(block) > sessionStartByteCap {
		t.Errorf("ghost context block is %d bytes, over the %d-byte cap", len(block), sessionStartByteCap)
	}
	if strings.Contains(block, name) {
		t.Error("ghost context block repeats the 6,000-byte stored project name")
	}
	if !strings.Contains(block, "\nUse project_id: proj-00 for all ghost_* tool calls.\n") {
		t.Errorf("ghost context block does not print the usable project_id handle:\n%s", block[:min(len(block), 300)])
	}
}

// TestNormalSessionStartClampsLongProjectHandleWhenNameIsWithheld covers the
// other long field: a token-shaped stored name with a 6,000-byte stored id must
// not print the id on the project_id line.
func TestNormalSessionStartClampsLongProjectHandleWhenNameIsWithheld(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 32)
	longID := strings.Repeat("i", 6000)
	dbPath, projectPath := seedLongSessionStore(t, longID, token)
	cfg := mustHookConfig(t)
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

	block := SessionBlockAt(dbPath, projectPath, cfg, now)
	if len(block) > sessionStartByteCap {
		t.Errorf("block is %d bytes, over the %d-byte cap", len(block), sessionStartByteCap)
	}
	if strings.Contains(block, longID) {
		t.Error("block printed the 6,000-byte stored project id")
	}
	if got := printedProjectHandle(t, block); got != projectPath {
		t.Errorf("printed project_id is %q, want the session directory handle %q", got, projectPath)
	}
}
