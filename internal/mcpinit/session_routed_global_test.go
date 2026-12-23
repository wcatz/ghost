package mcpinit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestSessionStartRoutedToGlobalKeepsGlobalMemories is the regression for
// #2247: a home-directory session routed to `_global` through
// routing.default_project resolved to `_global` and sessionPassiveBudget then
// built two slices naming that bucket, so assemble.Run refused the request and
// the block carried no rows. The global preference the store holds must still
// reach the block.
func TestSessionStartRoutedToGlobalKeepsGlobalMemories(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GHOST_ROUTING_DEFAULT_PROJECT", memory.GlobalProjectID)

	ghostDir := filepath.Join(xdgData, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	db, err := memory.OpenDB(filepath.Join(ghostDir, "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert global project: %v", err)
	}
	const preference = "always use nerdctl for local container work"
	if _, err := db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
		VALUES ('gpref01', '_global', 'preference', ?, 'manual', 0.8, '2026-01-02 12:00:00', '2026-01-02 12:00:00')`,
		preference); err != nil {
		t.Fatalf("insert preference: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Resolve the home session through the same helper the block uses, then
	// render it; both must name `_global`.
	storeDB, err := memory.OpenReadDB(filepath.Join(ghostDir, "ghost.db"))
	if err != nil {
		t.Fatalf("OpenReadDB: %v", err)
	}
	if id, _ := resolveSessionProject(context.Background(), sessionStore(storeDB), home); id != memory.GlobalProjectID {
		_ = storeDB.Close()
		t.Fatalf("resolveSessionProject(home) = %q, want %q", id, memory.GlobalProjectID)
	}
	_ = storeDB.Close()

	block := RenderSessionContext(home)
	if !strings.Contains(block, preference) {
		t.Fatalf("session-start block dropped the global preference:\n%s", block)
	}
	if !strings.Contains(block, "**Global (applies to all projects):**") {
		t.Fatalf("session-start block has no Global section:\n%s", block)
	}
}

// TestSessionStartRoutedToGlobalCountsGlobalsBeyondWindow holds the routed
// bucket's header to the global slice: its eligible rows past the over-fetch
// window must be counted in the Global section, not in a project tally the
// session never read and not mirrored into a Memories section.
func TestSessionStartRoutedToGlobalCountsGlobalsBeyondWindow(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GHOST_ROUTING_DEFAULT_PROJECT", memory.GlobalProjectID)

	ghostDir := filepath.Join(xdgData, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	db, err := memory.OpenDB(filepath.Join(ghostDir, "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert global project: %v", err)
	}
	categories := []string{"fact", "preference", "convention", "gotcha"}
	for i := 0; i < 20; i++ {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', ?, '2026-01-02 12:00:00', '2026-01-02 12:00:00')`,
			fmt.Sprintf("grow%02d", i), categories[i%len(categories)],
			fmt.Sprintf("global row %02d with distinct wording", i), 0.9-float64(i)*0.01); err != nil {
			t.Fatalf("insert global row %d: %v", i, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	block := RenderSessionContext(home)
	if !strings.Contains(block, fmt.Sprintf("(%d shown of 20 total — 12 not shown", globalsCap)) {
		t.Fatalf("Global header does not count the eligible rows past the window:\n%s", block)
	}
	if strings.Contains(block, "**Memories") {
		t.Fatalf("a session routed to _global rendered a project Memories section:\n%s", block)
	}
}
