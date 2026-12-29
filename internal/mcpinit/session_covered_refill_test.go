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

// TestSessionStartRefillsGlobalWindowPastCoveredRows: covered global rows do
// not consume the passive over-fetch window. With 12 or 20 covered rows ahead
// of 40 uncovered facts, the block still fills all 8 global slots with the
// highest-ranked uncovered rows and counts the covered rows as withheld.
func TestSessionStartRefillsGlobalWindowPastCoveredRows(t *testing.T) {
	const rule = "NEVER commit generated files to the repository. Build output stays in the build directory."
	for _, coveredN := range []int{12, 20} {
		t.Run(fmt.Sprintf("%d covered", coveredN), func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "ghost.db")
			db, err := memory.OpenDB(dbPath)
			if err != nil {
				t.Fatalf("OpenDB: %v", err)
			}
			projectPath := filepath.Join(dir, "proj")
			if err := os.MkdirAll(projectPath, 0o755); err != nil {
				t.Fatal(err)
			}
			canonical, err := filepath.EvalSymlinks(projectPath)
			if err != nil {
				t.Fatal(err)
			}
			insertProject(t, db, "p1", canonical, "proj")
			if _, err := db.Exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
				t.Fatalf("insert _global: %v", err)
			}
			const stamp = "2026-12-29 11:00:00"
			for i := 0; i < coveredN; i++ {
				if _, err := db.Exec(`
					INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
					VALUES (?, '_global', 'preference', ?, 'manual', ?, ?, ?)`,
					fmt.Sprintf("cov%02d", i), rule, 0.99-float64(i)*0.001, stamp, stamp); err != nil {
					t.Fatalf("insert covered: %v", err)
				}
			}
			for i := 0; i < 40; i++ {
				if _, err := db.Exec(`
					INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
					VALUES (?, '_global', 'fact', ?, 'manual', ?, ?, ?)`,
					fmt.Sprintf("uncov%02d", i),
					fmt.Sprintf("uncovered global fact %02d with distinctwords%02d", i, i),
					0.5-float64(i)*0.001, stamp, stamp); err != nil {
					t.Fatalf("insert uncovered: %v", err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}

			blocks := instructionBlocks("# Rules\n\n- " + rule + "\n")
			now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
			_, _, memories, globals, _, _, _, _, tally := loadSessionContextFrom(
				dbPath, canonical, mustHookConfig(t), func() time.Time { return now }, "",
				func(c memory.Candidate) bool { return coveredByInstructions(c.Content, blocks) }, "")

			var ids []string
			for _, g := range globals {
				ids = append(ids, g.ID)
			}
			if len(ids) != 8 || ids[0] != "uncov00" || ids[7] != "uncov07" {
				t.Fatalf("globals = %v, want uncov00..uncov07", ids)
			}
			if len(memories) != 0 {
				t.Errorf("project rows = %v, want none", memories)
			}
			if tally.globals.Shown != 8 || tally.globals.Withheld != coveredN || tally.globals.RankedOut != 32 {
				t.Errorf("global tally = %+v, want 8 shown, %d withheld, 32 ranked out",
					tally.globals, coveredN)
			}
			if tally.globals.Reason != "in_host_instructions" {
				t.Errorf("global tally reason = %q, want %q", tally.globals.Reason, "in_host_instructions")
			}

			block := formatSessionContext("p1", "proj", nil, memories, "", nil, nil, 0, globals, tally, canonical)
			if strings.Contains(block, "Every candidate in this block restates a rule") {
				t.Errorf("block claims every candidate is covered despite uncovered rows:\n%s", block)
			}
			for i := 0; i < 8; i++ {
				if !strings.Contains(block, fmt.Sprintf("`uncov%02d`", i)) {
					t.Errorf("block is missing uncovered global row %02d:\n%s", i, block)
				}
			}
		})
	}
}

// TestSessionStartRefillsProjectWindowPastCoveredRows: the project slice's
// wider over-fetch window is refilled the same way when covered rows fill it.
func TestSessionStartRefillsProjectWindowPastCoveredRows(t *testing.T) {
	const rule = "NEVER commit generated files to the repository. Build output stays in the build directory."
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	projectPath := filepath.Join(dir, "proj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatal(err)
	}
	insertProject(t, db, "p1", canonical, "proj")
	if _, err := db.Exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	const stamp = "2026-12-29 11:00:00"
	for i := 0; i < 40; i++ {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'p1', 'preference', ?, 'manual', ?, ?, ?)`,
			fmt.Sprintf("cov%02d", i), rule, 0.99-float64(i)*0.001, stamp, stamp); err != nil {
			t.Fatalf("insert covered: %v", err)
		}
	}
	for i := 0; i < 40; i++ {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'p1', 'fact', ?, 'manual', ?, ?, ?)`,
			fmt.Sprintf("uncov%02d", i),
			fmt.Sprintf("uncovered project fact %02d with distinctwords%02d", i, i),
			0.5-float64(i)*0.001, stamp, stamp); err != nil {
			t.Fatalf("insert uncovered: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	blocks := instructionBlocks("# Rules\n\n- " + rule + "\n")
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	_, _, memories, _, _, _, _, _, tally := loadSessionContextFrom(
		dbPath, canonical, mustHookConfig(t), func() time.Time { return now }, "",
		func(c memory.Candidate) bool { return coveredByInstructions(c.Content, blocks) }, "")

	if len(memories) != 15 {
		t.Fatalf("shown project rows = %d, want 15", len(memories))
	}
	for i, m := range memories {
		if want := fmt.Sprintf("uncov%02d", i); m.ID != want {
			t.Errorf("project row %d = %s, want %s", i, m.ID, want)
		}
	}
	if tally.project.Withheld != 40 || tally.project.RankedOut != 25 {
		t.Errorf("project tally = %+v, want 40 withheld and 25 ranked out", tally.project)
	}
}
