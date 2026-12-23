package mcpinit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// globalFloorRefillStore seeds the `_global` bucket with four pinned rows, an
// unpinned near-duplicate pair whose loser takes a behavioral-floor slot, two
// high-importance facts, three lower rule rows, and eight fillers. The floor
// has six slots: without refilling, the dropped duplicate leaves five standing
// rules and a fact takes the sixth slot.
func globalFloorRefillStore(t *testing.T) (string, string) {
	t.Helper()
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir ghostDir: %v", err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	st := memory.NewStore(db, nil)
	const stamp = "2026-01-02 03:04:05"
	insert := func(id, cat string, imp float64, pinned bool) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', ?, ?, ?, ?)`,
			id, cat, "content for global row "+id, imp, pinned, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("p1", "gotcha", 0.99, true)
	insert("p2", "convention", 0.98, true)
	insert("p3", "fact", 0.85, true)
	insert("p4", "fact", 0.84, true)
	insert("r1", "gotcha", 0.90, false)
	insert("r2", "gotcha", 0.88, false)
	insert("f1", "fact", 0.96, false)
	insert("f2", "fact", 0.95, false)
	insert("r3", "convention", 0.50, false)
	insert("r4", "preference", 0.49, false)
	insert("r5", "gotcha", 0.48, false)
	for i := 0; i < 8; i++ {
		id := "fill0" + string(rune('0'+i))
		insert(id, "fact", 0.10, false)
	}
	if err := st.CreateLink(t.Context(), "r1", "r2", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	_ = db.Close()

	projectPath := filepath.Join(t.TempDir(), "floorproj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir projectPath: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	db, err = memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenDB: %v", err)
	}
	insertProject(t, db, "p1", canonical, "floorproj")
	_ = db.Close()

	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return dbPath, projectPath
}

// TestSessionStartRefillsTheGlobalBehavioralFloorAfterANearDuplicateDrop:
// the global floor reserves six rule slots, and the near-duplicate loser that
// held one is withheld by the dedup drop. The next rule row must take the freed
// slot instead of a fact.
func TestSessionStartRefillsTheGlobalBehavioralFloorAfterANearDuplicateDrop(t *testing.T) {
	dbPath, projectPath := globalFloorRefillStore(t)
	block := SessionBlockAt(dbPath, projectPath, mustHookConfig(t), time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))
	global := block
	if i := strings.Index(block, "**Global (applies to all projects):**"); i >= 0 {
		global = block[i:]
	}
	for _, id := range []string{"p1", "p2", "p3", "p4", "r1", "r3", "r4", "r5"} {
		if !strings.Contains(global, "`"+id+"`") {
			t.Errorf("global block is missing rule row %s after the floor refill:\n%s", id, global)
		}
	}
	if strings.Contains(global, "`r2`") {
		t.Errorf("the near-duplicate loser r2 is still in the global block:\n%s", global)
	}
	if strings.Contains(global, "`f1`") {
		t.Errorf("fact f1 took the floor slot the dropped duplicate freed:\n%s", global)
	}
}
