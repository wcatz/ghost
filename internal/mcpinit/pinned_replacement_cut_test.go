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

// TestSessionPinnedReplacementBeyondWindowIsCutOnce: a pinned replacement
// fetched past the over-fetch window is carried in the set, so it is not also
// counted among the pinned rows the window left out. The header's cut count
// must stay a subset of its not-shown count and never exceed the pinned total.
func TestSessionPinnedReplacementBeyondWindowIsCutOnce(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	projectPath := filepath.Join(t.TempDir(), "pinnedproj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir projectPath: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	insertProject(t, db, "p1", canonical, "pinnedproj")

	const stamp = "2026-12-20 12:00:00"
	insert := func(id string, importance float64) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, 'p1', 'fact', ?, 'manual', ?, 1, ?, ?)`,
			id, "content of "+id, importance, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	const pinnedRows = 51
	for i := 0; i < 50; i++ {
		insert(fmt.Sprintf("p%02d", i), 0.99-float64(i)*0.005)
	}
	insert("pnew", 0.01)
	if _, err := db.Exec(`
		INSERT INTO memory_links (source_id, target_id, relation, strength, source, created_at)
		VALUES ('pnew', 'p00', 'supersedes', 1, 'manual', ?)`, stamp); err != nil {
		t.Fatalf("insert supersedes link: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	_, _, memories, _, _, _, _, _, tally := loadSessionContextFrom(
		dbPath, canonical, mustHookConfig(t), func() time.Time { return now }, "", nil, "")

	shownPinned := 0
	for _, m := range memories {
		if m.Pinned {
			shownPinned++
		}
	}
	wantShown := min(pinnedRows, sessionMemoriesCap)
	if shownPinned != wantShown {
		t.Fatalf("shown pinned rows = %d, want %d", shownPinned, wantShown)
	}
	wantCut := pinnedRows - wantShown
	project := tally.project
	if project.Total() != pinnedRows {
		t.Errorf("Total() = %d, want %d", project.Total(), pinnedRows)
	}
	if project.PinnedCut != wantCut {
		t.Errorf("PinnedCut = %d, want %d (%d pinned rows less %d shown): the fetched replacement was counted twice",
			project.PinnedCut, wantCut, pinnedRows, shownPinned)
	}
	if project.PinnedCut > project.RankedOut {
		t.Errorf("PinnedCut = %d exceeds RankedOut = %d: PinnedCut must be a subset of RankedOut",
			project.PinnedCut, project.RankedOut)
	}

	block := SessionBlockAt(dbPath, canonical, mustHookConfig(t), now)
	if wantHeader := fmt.Sprintf("%d shown of %d total — %d not shown", wantShown, pinnedRows, wantCut); !strings.Contains(block, wantHeader) {
		t.Errorf("header counts must be %q; block:\n%s", wantHeader, block)
	}
	if wantCutLine := fmt.Sprintf("%d pinned memories cut", wantCut); !strings.Contains(block, wantCutLine) {
		t.Errorf("header must report %q, not a double-counted total; block:\n%s", wantCutLine, block)
	}
}
