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

// projectFloorRefillStore seeds one project with thirteen rule rows and ten
// facts. r2 is a near-duplicate loser of r1, so the project slice's reorder-only
// demotion sinks it behind the unpaired rows. The floor reserves ten rule slots;
// r11 must take the slot r2 no longer fills rather than letting a fact take it.
func projectFloorRefillStore(t *testing.T) (string, string) {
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
	projectPath := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir projectPath: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'proj')`, canonical); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	const stamp = "2026-01-02 03:04:05"
	insert := func(id, category string, imp float64) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'p1', ?, ?, 'manual', ?, ?, ?)`,
			id, category, "content for project row "+id, imp, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	cats := []string{"gotcha", "convention", "preference"}
	insert("r1", "gotcha", 0.95)
	insert("r2", "gotcha", 0.94)
	for i := 0; i < 11; i++ {
		insert(fmt.Sprintf("r%d", i+3), cats[i%len(cats)], 0.60-float64(i)*0.01)
	}
	for i := 0; i < 10; i++ {
		insert(fmt.Sprintf("f%02d", i), "fact", 0.90-float64(i)*0.01)
	}
	st := memory.NewStore(db, nil)
	if err := st.CreateLink(t.Context(), "r1", "r2", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return dbPath, projectPath
}

func renderedBlockRows(block string) []string {
	var ids []string
	for _, line := range strings.Split(block, "\n") {
		if !strings.HasPrefix(line, "- [") {
			continue
		}
		start := strings.Index(line, "`")
		if start < 0 {
			continue
		}
		end := strings.Index(line[start+1:], "`")
		if end < 0 {
			continue
		}
		ids = append(ids, line[start+1:start+1+end])
	}
	return ids
}

func TestSessionStartProjectSliceRefillsFloorPastDemotedDuplicate(t *testing.T) {
	dbPath, projectPath := projectFloorRefillStore(t)
	block := SessionBlockAt(dbPath, projectPath, mustHookConfig(t), time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))
	ids := renderedBlockRows(block)

	rules, facts := 0, 0
	for _, id := range ids {
		switch {
		case strings.HasPrefix(id, "r"):
			rules++
		case strings.HasPrefix(id, "f"):
			facts++
		}
	}
	if rules != 10 || facts != 5 {
		t.Fatalf("rendered rows = %v (rules=%d facts=%d), want 10 rules and 5 facts:\n%s", ids, rules, facts, block)
	}
	if containsString(ids, "r2") {
		t.Errorf("demoted near-duplicate r2 is rendered: %v", ids)
	}
	if !containsString(ids, "r11") {
		t.Errorf("r11 did not take the floor slot r2 stopped filling: %v", ids)
	}
	if containsString(ids, "f05") {
		t.Errorf("fact f05 took the floor slot r2 stopped filling: %v", ids)
	}
}
