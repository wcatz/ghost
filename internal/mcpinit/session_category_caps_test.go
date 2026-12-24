package mcpinit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/memory"
)

// TestSessionStartAppliesNonRuleCategoryCaps pins the reproduction: a configured
// cap on a non-rule category limits how many of its rows the session-start block
// carries, while the standing-rule cap is still ignored so the reserve holds.
func TestSessionStartAppliesNonRuleCategoryCaps(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "capsproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'capsproj')`, canonical); err != nil {
		t.Fatal(err)
	}
	stamp := "2026-01-02 12:00:00"
	insert := func(id, category, marker string, importance float64, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			rowID := fmt.Sprintf("%s%02d", id, i)
			text := fmt.Sprintf("%s %s %s", marker, fixtureWords[(i*3)%len(fixtureWords)], fixtureWords[(i*7+2)%len(fixtureWords)])
			if _, err := db.Exec(
				`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				 VALUES (?, 'p1', ?, ?, 'manual', ?, ?, ?)`,
				rowID, category, text, importance, stamp, stamp,
			); err != nil {
				t.Fatalf("insert %s: %v", rowID, err)
			}
		}
	}
	insert("gotcha", "gotcha", "GOTCHAROW", 0.20, 8)
	insert("fact", "fact", "FACTROW", 0.90, 4)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfg := config.LoadForHook()
	cfg.Injection.BehaviorFloor = 8
	cfg.Injection.CategoryCaps = map[string]int{"gotcha": 4, "fact": 1}
	block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))

	if got := strings.Count(block, "GOTCHAROW "); got != 8 {
		t.Errorf("gotcha rows = %d, want all 8 (the rule cap is not applied at session start):\n%s", got, block)
	}
	if got := strings.Count(block, "FACTROW "); got != 1 {
		t.Errorf("fact rows = %d, want 1 from the fact category cap:\n%s", got, block)
	}
}

// TestSessionStartKeepsPinnedRowReplacementUnderCategoryCap: the replacement of
// a pinned row that is not keep-forever is exempt from a non-rule category cap,
// even beside a higher-ranked pin of the same category, so the block never names
// a superseder it left out.
func TestSessionStartKeepsPinnedRowReplacementUnderCategoryCap(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "pincapsproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'pincapsproj')`, canonical); err != nil {
		t.Fatal(err)
	}
	stamp := "2026-01-02 12:00:00"
	insert := func(id string, pinned bool, importance float64, text string) {
		t.Helper()
		pin := 0
		if pinned {
			pin = 1
		}
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			 VALUES (?, 'p1', 'fact', ?, 'manual', ?, ?, ?, ?)`,
			id, text, importance, pin, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("otherpin", true, 0.95, "PINFACT amber cobalt")
	insert("oldpin", true, 0.40, "PINFACT dune juniper")
	insert("newrepl", false, 0.60, "PINFACT garnet quartz")
	insert("extra", false, 0.20, "PINFACT harbor indigo")
	if _, err := db.Exec(
		`INSERT INTO memory_links (source_id, target_id, relation, strength, source) VALUES ('newrepl', 'oldpin', 'supersedes', 1, 'llm')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfg := config.LoadForHook()
	cfg.Injection.BehaviorFloor = 8
	cfg.Injection.CategoryCaps = map[string]int{"fact": 1}
	block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))

	for _, id := range []string{"otherpin", "oldpin", "newrepl"} {
		if !strings.Contains(block, "`"+id+"`") {
			t.Errorf("row %s is missing from the block:\n%s", id, block)
		}
	}
	if strings.Contains(block, "`extra`") {
		t.Errorf("unpinned over-cap fact extra is in the block:\n%s", block)
	}
}

// TestSessionStartKeepsReplacementOfKeepForeverRowUnderCategoryCap: a
// keep-forever row is never demoted, so it takes the only cap slot ahead of its
// replacement. The replacement is carried anyway, or the block would show the
// stale row with no superseded marker.
func TestSessionStartKeepsReplacementOfKeepForeverRowUnderCategoryCap(t *testing.T) {
	for _, pinned := range []bool{true, false} {
		t.Run(fmt.Sprintf("pinned=%v", pinned), func(t *testing.T) {
			xdgHome := t.TempDir()
			ghostDir := filepath.Join(xdgHome, "ghost")
			if err := os.MkdirAll(ghostDir, 0o700); err != nil {
				t.Fatal(err)
			}
			dbPath := filepath.Join(ghostDir, "ghost.db")
			db, err := memory.OpenDB(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			projDir := filepath.Join(t.TempDir(), "keepcapsproj")
			if err := os.MkdirAll(projDir, 0o755); err != nil {
				t.Fatal(err)
			}
			canonical, err := filepath.EvalSymlinks(projDir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'keepcapsproj')`, canonical); err != nil {
				t.Fatal(err)
			}
			stamp := "2026-01-02 12:00:00"
			insert := func(id, retention string, pin bool, importance float64, text string) {
				t.Helper()
				if _, err := db.Exec(
					`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, retention, created_at, updated_at)
					 VALUES (?, 'p1', 'fact', ?, 'manual', ?, ?, ?, ?, ?)`,
					id, text, importance, pin, retention, stamp, stamp,
				); err != nil {
					t.Fatalf("insert %s: %v", id, err)
				}
			}
			insert("oldkeep", memory.RetentionPersistent, pinned, 0.90, "amber cobalt dune")
			insert("newrepl", "project", false, 0.60, "garnet quartz juniper")
			if _, err := db.Exec(
				`INSERT INTO memory_links (source_id, target_id, relation, strength, source) VALUES ('newrepl', 'oldkeep', 'supersedes', 1, 'llm')`,
			); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_DATA_HOME", xdgHome)
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())

			cfg := config.LoadForHook()
			cfg.Injection.BehaviorFloor = 8
			cfg.Injection.CategoryCaps = map[string]int{"fact": 1}
			block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))

			for _, want := range []string{"`oldkeep`", "`newrepl`", "superseded_by=`newrepl`"} {
				if !strings.Contains(block, want) {
					t.Errorf("block is missing %s:\n%s", want, block)
				}
			}
		})
	}
}

// TestSessionStartKeepsReplacementOfOrdinaryRowUnderCategoryCap: the replaced
// row is unpinned, not keep-forever and in an uncapped category, while its
// replacement is in a capped one.
func TestSessionStartKeepsReplacementOfOrdinaryRowUnderCategoryCap(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "keepcapsproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'keepcapsproj')`, canonical); err != nil {
		t.Fatal(err)
	}
	stamp := "2026-01-02 12:00:00"
	insert := func(id, retention string, pin bool, importance float64, text string) {
		t.Helper()
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, retention, created_at, updated_at)
					 VALUES (?, 'p1', 'fact', ?, 'manual', ?, ?, ?, ?, ?)`,
			id, text, importance, pin, retention, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("oldrow", "project", false, 0.90, "amber cobalt dune")
	insert("newrepl", "project", false, 0.60, "garnet quartz juniper")
	insert("topfact", "project", false, 0.95, "harbor indigo maple")
	if _, err := db.Exec(`UPDATE memories SET category='gotcha' WHERE id='oldrow'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO memory_links (source_id, target_id, relation, strength, source) VALUES ('newrepl', 'oldrow', 'supersedes', 1, 'llm')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfg := config.LoadForHook()
	cfg.Injection.BehaviorFloor = 8
	cfg.Injection.CategoryCaps = map[string]int{"fact": 1}
	block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))

	for _, want := range []string{"`oldrow`", "`newrepl`", "superseded_by=`newrepl`"} {
		if !strings.Contains(block, want) {
			t.Errorf("block is missing %s:\n%s", want, block)
		}
	}
}

// TestSessionStartCapBackfillNeedsTheReplacement: the cap frees project slots,
// so a replaced row ranked past the slot limit can enter the block. It does not
// enter when no slot is left for the newer note that supersedes it.
func TestSessionStartCapBackfillNeedsTheReplacement(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "backfillproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'backfillproj')`, canonical); err != nil {
		t.Fatal(err)
	}
	stamp := "2026-01-02 12:00:00"
	insert := func(id, category, retention string, importance float64, text string) {
		t.Helper()
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, retention, created_at, updated_at)
			 VALUES (?, 'p1', ?, ?, 'manual', ?, ?, ?, ?)`,
			id, category, text, importance, retention, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	// Distinct words per row, so no two rows read as near-duplicates.
	words := func(id string) string {
		return fmt.Sprintf("%salpha %sbravo %scharlie", id, id, id)
	}
	for i := range 20 {
		id := fmt.Sprintf("fact%02d", i)
		insert(id, "fact", "project", 0.9, words(id))
	}
	for i := range 13 {
		id := fmt.Sprintf("gotcha%02d", i)
		insert(id, "gotcha", "project", 0.6, words(id))
	}
	insert("oldkeep", "gotcha", memory.RetentionPersistent, 0.3, words("oldkeep"))
	insert("newer", "gotcha", "project", 0.1, words("newer"))
	if _, err := db.Exec(
		`INSERT INTO memory_links (source_id, target_id, relation, strength, source) VALUES ('newer', 'oldkeep', 'supersedes', 1, 'llm')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfg := config.LoadForHook()
	cfg.Injection.BehaviorFloor = 8
	cfg.Injection.CategoryCaps = map[string]int{"fact": 1}
	block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))

	if !strings.Contains(block, "`gotcha00`") {
		t.Fatalf("fixture: the block carries no gotcha rows:\n%s", block)
	}
	if strings.Contains(block, "`oldkeep`") && !strings.Contains(block, "superseded_by=`newer`") {
		t.Errorf("oldkeep is in the block without the note that supersedes it:\n%s", block)
	}
}

// TestSessionStartCapReleasesNoteWhoseReferrerFallsOff: a superseding note held
// past the cap for a standing rule is cut again when holding it costs that rule
// its slot, and the slot goes to the next rule.
func TestSessionStartCapReleasesNoteWhoseReferrerFallsOff(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "releaseproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'releaseproj')`, canonical); err != nil {
		t.Fatal(err)
	}
	stamp := "2026-01-02 12:00:00"
	insert := func(id, category, retention string, importance float64) {
		t.Helper()
		// Distinct words per row, so no two rows read as near-duplicates.
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, retention, created_at, updated_at)
			 VALUES (?, 'p1', ?, ?, 'manual', ?, ?, ?, ?)`,
			id, category, fmt.Sprintf("%salpha %sbravo %scharlie", id, id, id), importance, retention, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("factaa", "fact", "project", 0.95)
	insert("newnote", "fact", "project", 0.90)
	for i := range 13 {
		insert(fmt.Sprintf("gotcha%02d", i), "gotcha", "project", 0.6)
	}
	insert("oldkeep", "gotcha", memory.RetentionPersistent, 0.3)
	for i := range 5 {
		insert(fmt.Sprintf("late%02d", i), "gotcha", "project", 0.2)
	}
	if _, err := db.Exec(
		`INSERT INTO memory_links (source_id, target_id, relation, strength, source) VALUES ('newnote', 'oldkeep', 'supersedes', 1, 'llm')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfg := config.LoadForHook()
	cfg.Injection.BehaviorFloor = 8
	cfg.Injection.CategoryCaps = map[string]int{"fact": 1}
	block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC))

	for _, want := range []string{"`factaa`", "`late"} {
		if !strings.Contains(block, want) {
			t.Errorf("block is missing %s:\n%s", want, block)
		}
	}
	if strings.Contains(block, "`newnote`") && !strings.Contains(block, "`oldkeep`") {
		t.Errorf("newnote is past the fact cap with no row naming it:\n%s", block)
	}
}
