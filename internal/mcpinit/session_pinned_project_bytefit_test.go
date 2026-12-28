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

// TestSessionStartKeepsPinnedProjectRowsUnderByteFit is the regression for
// #2367: pinned project rows admitted by the project slice's item cap must not
// be cut by the response byte fit while pinned rows of the other bucket remain
// reserved in full.
func TestSessionStartKeepsPinnedProjectRowsUnderByteFit(t *testing.T) {
	const projectPins = 25
	dbPath, projectPath := seedPinnedProjectPressure(t)
	cfg := mustHookConfig(t)
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	projectID, _, memories, globals, _, _, _, _, tally :=
		loadSessionContextFrom(dbPath, projectPath, cfg, func() time.Time { return now }, "", nil, "")

	block := SessionBlockAt(dbPath, projectPath, cfg, now)
	pinned := 0
	for _, m := range memories {
		if m.Pinned {
			pinned++
		}
	}
	globalPinned := 0
	for _, m := range globals {
		if m.Pinned {
			globalPinned++
		}
	}
	if len(block) > sessionStartByteCap {
		t.Fatalf("block is %d bytes, want at most %d", len(block), sessionStartByteCap)
	}
	if pinned != sessionMemoriesCap {
		t.Errorf("kept %d pinned project rows of %d, want %d (the bucket cap): project pinned rows were cut by the response byte fit",
			pinned, projectPins, sessionMemoriesCap)
	}
	if globalPinned != 8 {
		t.Errorf("kept %d pinned global rows of 8, want 8: pinned globals must not be cut before project pins", globalPinned)
	}
	if tally.project.ByteCut != 0 {
		t.Errorf("project ByteCut = %d, want 0: response_fit cut project rows after budget admission", tally.project.ByteCut)
	}
	if tally.globals.ByteCut != 0 {
		t.Errorf("globals ByteCut = %d, want 0: pinned globals must not be cut by response_fit in this case", tally.globals.ByteCut)
	}
	if projectID != "p1" {
		t.Fatalf("resolved project = %q, want p1", projectID)
	}
}

func seedPinnedProjectPressure(t *testing.T) (string, string) {
	t.Helper()
	ghostDir := filepath.Join(t.TempDir(), "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck

	projectPath := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir project: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	ts := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05")
	exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`)
	exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'proj')`, projectPath)
	exec(`INSERT INTO ghost_state (project_id, learned_context) VALUES ('p1', ?)`,
		strings.Repeat("Learned context sentence with detail for pressure. ", 100))
	for i := 0; i < 25; i++ {
		exec(`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, 'p1', 'convention', ?, 'manual', 1.0, 1, ?, ?)`,
			fmt.Sprintf("pin%02d", i), strings.Repeat(fmt.Sprintf("Pinned project convention %02d detail. ", i), 20), ts, ts)
	}
	for i := 0; i < 1000; i++ {
		exec(`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, 'p1', 'architecture', ?, 'manual', ?, 0, ?, ?)`,
			fmt.Sprintf("mem%04d", i), strings.Repeat(fmt.Sprintf("Project memory %04d content. ", i), 20), 0.9-float64(i)*0.0001, ts, ts)
	}
	for i := 0; i < 340; i++ {
		pinned := 0
		if i < 8 {
			pinned = 1
		}
		exec(`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, '_global', 'preference', ?, 'manual', ?, ?, ?, ?)`,
			fmt.Sprintf("glob%03d", i), strings.Repeat(fmt.Sprintf("Global preference %03d detail. ", i), 20), 0.95-float64(i)*0.0001, pinned, ts, ts)
	}
	for i := 0; i < 5; i++ {
		exec(`INSERT INTO tasks (id, project_id, title, description, status, priority) VALUES (?, 'p1', ?, ?, 'pending', 1)`,
			fmt.Sprintf("task%02d", i), strings.Repeat("Task title words for session-start pressure ", 18), strings.Repeat("Task description text for session-start framing. ", 20))
	}
	for i := 0; i < 3; i++ {
		exec(`INSERT INTO decisions (id, project_id, title, decision, rationale, status) VALUES (?, 'p1', ?, ?, 'why', 'active')`,
			fmt.Sprintf("dec%02d", i), strings.Repeat("Decision title words for session-start pressure ", 16), strings.Repeat("Decision body text for session-start framing and budget. ", 20))
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	return dbPath, projectPath
}
