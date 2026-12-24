package mcpinit

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/hostevent"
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

// TestSessionStartRoutedToGlobalWithheldRowAddsNoMemoriesSection: a global row
// that assembly withholds is a trace decision in `_global`, the id the routed
// session resolved to. It belongs to the Global tally alone; counted as the
// project's too it prints a Memories section for a project never read.
func TestSessionStartRoutedToGlobalWithheldRowAddsNoMemoriesSection(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	xdgData := t.TempDir()
	xdgConfig := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("XDG_CONFIG_HOME", xdgConfig)
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("GHOST_ROUTING_DEFAULT_PROJECT", memory.GlobalProjectID)
	writeFile(t, filepath.Join(xdgConfig, "opencode", "AGENTS.md"), sampleInstructions)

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
	for id, content := range map[string]string{
		"COVERED0": "NEVER add Co-Authored-By or any AI attribution to commit messages. All commits belong to the user.",
		"KEPTROW0": "NEVER stack PRs (a PR based on another PR's branch). Every piece of work gets its own branch against main.",
	} {
		if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, importance, source, pinned) VALUES (?, '_global', 'preference', ?, 1.0, 'mcp', 1)`, id, content); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	block := RenderSessionContextFor(home, hostevent.SourceOpencode)
	if strings.Contains(block, "COVERED0") || !strings.Contains(block, "KEPTROW0") {
		t.Fatalf("want the covered global withheld and the other shown:\n%s", block)
	}
	if strings.Contains(block, "**Memories") {
		t.Fatalf("a session routed to _global rendered a project Memories section:\n%s", block)
	}
}

// TestHistoricalSessionRoutedToGlobalReadsTheBucketOnce is the historical
// counterpart of the routed-bucket fix: `ghost context --as-of` must not read
// `_global` as both the project and the global bucket, which printed every
// global row twice, and it must still disclose an unversioned row's unknown
// gap from the one global read.
func TestHistoricalSessionRoutedToGlobalReadsTheBucketOnce(t *testing.T) {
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
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject(_global): %v", err)
	}
	knownIDs := make([]string, 0, 2)
	for _, content := range []string{
		"always use nerdctl for local container work",
		"always use podman for remote container work",
	} {
		id, _, _, err := store.UpsertWithProvenance(ctx, memory.GlobalProjectID, "preference",
			content, "manual", 0.8, nil, memory.Provenance{})
		if err != nil {
			t.Fatalf("save known global row: %v", err)
		}
		knownIDs = append(knownIDs, id)
	}
	const legacyID = "glegacy01"
	created := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Format(memory.StoredStampLayout)
	if _, err := db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
		VALUES (?, '_global', 'preference', 'a global row recorded before the history table', 'manual', 0.7, ?, ?)`,
		legacyID, created, created); err != nil {
		t.Fatalf("insert legacy global row: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	at := time.Date(2035, 1, 1, 0, 0, 0, 0, time.UTC)
	block := RenderSessionContextAt(home, &at)
	for _, id := range knownIDs {
		if got := strings.Count(block, id); got != 1 {
			t.Fatalf("global row %q appears %d times in the historical block, want once:\n%s", id, got, block)
		}
	}
	if got := strings.Count(block, legacyID); got != 0 {
		t.Fatalf("the unversioned row %q appears %d times, want 0 because its version is unknown:\n%s", legacyID, got, block)
	}
	if want := memory.AsOfUnknownNote(1); !strings.Contains(block, want) {
		t.Fatalf("the historical routed block dropped the unknown-version note %q:\n%s", want, block)
	}
}

// TestHistoricalSessionRoutedToGlobalReportsAFailedRead: the global read is the
// only history read a session routed to `_global` makes, so its failure has to
// be said. A block with no rows and no failure line reads as "nothing was held
// at that instant".
func TestHistoricalSessionRoutedToGlobalReportsAFailedRead(t *testing.T) {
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
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject(_global): %v", err)
	}
	if _, _, _, err := store.UpsertWithProvenance(ctx, memory.GlobalProjectID, "preference",
		"always use nerdctl for local container work", "manual", 0.8, nil, memory.Provenance{}); err != nil {
		t.Fatalf("save global row: %v", err)
	}
	// A value the history scan cannot decode makes the whole read fail.
	res, err := db.Exec(`UPDATE memory_history SET importance = 'not-a-number' WHERE project_id = '_global'`)
	if err != nil {
		t.Fatalf("corrupt history row: %v", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		t.Fatalf("corrupted %d history rows (err %v), want at least one", n, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	at := time.Date(2035, 1, 1, 0, 0, 0, 0, time.UTC)
	block := RenderSessionContextAt(home, &at)
	if want := "This store's recorded history could not be read"; !strings.Contains(block, want) {
		t.Fatalf("the historical routed block does not report the failed read:\n%s", block)
	}
}
