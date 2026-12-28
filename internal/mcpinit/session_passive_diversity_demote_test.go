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

// TestSessionStartKeepsDemotedNearDuplicateBehindUnpairedRows reproduces the
// session-start project slice case: the duplicate pair is in an underrepresented
// category, the unpaired rows are in an overrepresented one, and diversity must
// not promote the demoted loser back ahead of the deferred unpaired rows.
func TestSessionStartKeepsDemotedNearDuplicateBehindUnpairedRows(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	projectPath := filepath.Join(t.TempDir(), "diversity-demote")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	insertProject(t, db, "p1", canonical, "diversity-demote")

	const stamp = "2026-01-02 03:04:05"
	insert := func(id, category, content string, importance float64) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'p1', ?, ?, 'manual', ?, ?, ?)`,
			id, category, content, importance, stamp, stamp); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	for i := 0; i < 20; i++ {
		insert(fmt.Sprintf("fact%02d", i), "fact", fmt.Sprintf("distinct fact number %02d", i), 0.90-float64(i)*0.01)
	}
	dupContent := "shared duplicate gotcha text for the retriever pair"
	insert("dupA", "gotcha", dupContent, 0.50)
	insert("dupB", "gotcha", dupContent, 0.49)
	st := memory.NewStore(db, sessionLog())
	if err := st.CreateLink(t.Context(), "dupB", "dupA", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	block := SessionBlockAt(dbPath, projectPath, mustHookConfig(t), time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(block, "`dupA`") {
		t.Errorf("the duplicate winner dupA is missing:\n%s", block)
	}
	if strings.Contains(block, "`dupB`") {
		t.Errorf("the demoted duplicate loser dupB was promoted ahead of unpaired rows:\n%s", block)
	}
	if !strings.Contains(block, "`fact13`") {
		t.Errorf("unpaired row fact13 was cut where the duplicate loser should have been:\n%s", block)
	}
}
