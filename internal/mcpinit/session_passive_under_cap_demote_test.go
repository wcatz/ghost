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

// TestSessionStartDemotesAnUnderCapNearDuplicateBeforeTheByteCapCuts is the
// session-start arm of the same under-cap byte-cut case: the project slice is
// under its item cap, and the near-duplicate loser must be ranked behind the
// unpaired rows so the response byte cap cuts it rather than a distinct row.
func TestSessionStartDemotesAnUnderCapNearDuplicateBeforeTheByteCapCuts(t *testing.T) {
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
	projectPath := filepath.Join(t.TempDir(), "under-cap")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	insertProject(t, db, "p1", canonical, "under-cap")

	tags := `["` + strings.Repeat("t", 50) + `","` + strings.Repeat("u", 50) + `"]`
	scope := `{"area":"` + strings.Repeat("s", 100) + `"}`
	agent := strings.Repeat("g", 120)
	sourceRef := strings.Repeat("r", 350)
	insert := func(id string, importance float64, content string) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, tags, scope, agent, source_ref, created_at, updated_at)
			VALUES (?, 'p1', 'fact', ?, 'manual', ?, 0, ?, ?, ?, ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
			id, content, importance, tags, scope, agent, sourceRef); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	dupContent := "shared duplicate " + strings.Repeat("d", 200)
	insert("dupA", 0.95, dupContent)
	insert("dupB", 0.94, dupContent)
	for i := 0; i < 7; i++ {
		insert(fmt.Sprintf("solo%d", i), 0.90-float64(i)*0.001, fmt.Sprintf("distinct solo %d %s", i, strings.Repeat("s", 180)))
	}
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
	if len(block) > sessionStartByteCap {
		t.Fatalf("block is %d bytes, over the %d-byte cap:\n%s", len(block), sessionStartByteCap, block)
	}
	if !strings.Contains(block, "`dupA`") {
		t.Errorf("the winner dupA is missing:\n%s", block)
	}
	if strings.Contains(block, "`dupB`") {
		t.Errorf("the near-duplicate loser dupB was rendered ahead of unpaired rows:\n%s", block)
	}
	if !strings.Contains(block, "`solo3`") {
		t.Errorf("a distinct row solo3 was cut where the duplicate loser should have been:\n%s", block)
	}
}
