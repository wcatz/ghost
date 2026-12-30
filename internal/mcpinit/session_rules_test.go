package mcpinit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/memory"
)

var fixtureWords = []string{"amber", "basalt", "cobalt", "dune", "ember", "fjord", "garnet", "harbor", "indigo", "juniper", "kelp", "lagoon", "marble", "nectar", "onyx", "prairie", "quartz", "ridge", "sorrel", "tundra", "umber", "velvet", "willow", "xenon", "yarrow", "zephyr", "alpine", "birch", "cedar", "delta", "estuary", "flint"}

// seedRuleStore writes a project p1 and the global bucket: projectRules
// low-importance rules (gotcha, convention, preference) and projectFacts high-importance facts in the
// project, globalRules low-importance rules (gotcha, convention, preference) and globalFacts high-importance
// facts in _global. It returns the project directory.
func seedRuleStore(t *testing.T, projectRules, projectFacts, globalRules, globalFacts int) string {
	t.Helper()
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "myproj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	db, err := memory.OpenDB(filepath.Join(ghostDir, "ghost.db"))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`)
	exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'myproj')`, canonical)
	stamp := "2026-01-02 12:00:00"
	seq := 0
	// The assembler's diversity stage lets no single category take more than half
	// a bucket's slots, so rules are spread over the three rule categories.
	ruleCats := []string{"gotcha", "convention", "preference"}
	insert := func(project, prefix, category string, n int, importance float64) {
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("%s%02d", prefix, i)
			// distinct vocabulary per row, so no near-duplicate demotion
			// reorders the fixture
			k := seq
			seq++
			text := fmt.Sprintf("%s %s %s %s", strings.ToUpper(prefix), fixtureWords[k%32], fixtureWords[(k*5+1)%32], fixtureWords[k/32])
			cat := category
			if cat == "rule" {
				cat = ruleCats[i%len(ruleCats)]
			}
			exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at) VALUES (?, ?, ?, ?, 'manual', ?, ?)`,
				id, project, cat, text, importance, stamp)
		}
	}
	insert("p1", "prule", "rule", projectRules, 0.1)
	insert("p1", "pfact", "fact", projectFacts, 0.9)
	insert("_global", "grule", "rule", globalRules, 0.5)
	insert("_global", "gfact", "fact", globalFacts, 0.9)
	_ = db.Close()

	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return projDir
}

func ruleSessionBlock(t *testing.T, projDir string) string {
	t.Helper()
	input, _ := json.Marshal(map[string]string{"cwd": projDir})
	var out strings.Builder
	runSessionStartHook(t, string(input), &out)
	return out.String()
}

// The project fixture holds more rules than the old configured behavior floor
// (8) and many higher-ranked facts: origin/main keeps 8 of them, this branch's
// reserve keeps sessionRuleReserve.
func TestSessionStartReservesProjectRuleSlots(t *testing.T) {
	projDir := seedRuleStore(t, sessionRuleReserve+2, 20, 0, 0)
	got := strings.Count(ruleSessionBlock(t, projDir), "PRULE ")
	if got < sessionRuleReserve {
		t.Fatalf("project rules kept = %d, want at least the reserve %d", got, sessionRuleReserve)
	}
}

// Main gave the global bucket no rule floor, so facts at higher importance
// took every global slot.
func TestSessionStartReservesGlobalRuleSlots(t *testing.T) {
	projDir := seedRuleStore(t, 0, 0, globalsRuleReserve+2, globalsCap)
	got := strings.Count(ruleSessionBlock(t, projDir), "GRULE ")
	if got < globalsRuleReserve {
		t.Fatalf("global rules kept = %d, want at least the reserve %d", got, globalsRuleReserve)
	}
}

// The reserve numbers in docs/mcp.md and docs/configuration.md are written by
// hand; the code derives them, so both docs must state exactly what the
// constants say.
func TestDocumentedRuleReserveMatchesCode(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "mcp.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("reserves %d of the %d project slots and %d of the %d global slots",
		sessionRuleReserve, sessionMemoriesCap, globalsRuleReserve, globalsCap)
	if !strings.Contains(string(doc), want) {
		t.Fatalf("docs/mcp.md must say %q", want)
	}
	configDoc, err := os.ReadFile(filepath.Join("..", "..", "docs", "configuration.md"))
	if err != nil {
		t.Fatal(err)
	}
	wantConfig := fmt.Sprintf("reserves %d of its %d slots", globalsRuleReserve, globalsCap)
	if !strings.Contains(string(configDoc), wantConfig) {
		t.Fatalf("docs/configuration.md must say %q", wantConfig)
	}
}

// seedGlobalBehaviorFloorStore writes a project p1 and the global bucket with
// 12 high-importance GFACT rows (categorized from factCats) and 8
// low-importance GRULE rows across the three rule categories. It returns the
// database path and the project directory.
func seedGlobalBehaviorFloorStore(t *testing.T, factCats []string) (string, string) {
	t.Helper()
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
	projDir := filepath.Join(t.TempDir(), "p1")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`)
	exec(`INSERT INTO projects (id, path, name) VALUES ('p1', ?, 'p1')`, canonical)
	stamp := "2026-12-29 12:00:00"
	ruleCats := []string{"gotcha", "convention", "preference"}
	seq := 0
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("GFACT%02d", i)
		text := fmt.Sprintf("global fact %02d %s %s", i, fixtureWords[seq%len(fixtureWords)], fixtureWords[(seq*5+1)%len(fixtureWords)])
		seq++
		exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', 0.95, ?, ?)`,
			id, factCats[i%len(factCats)], text, stamp, stamp)
	}
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("GRULE%02d", i)
		text := fmt.Sprintf("global rule %02d %s %s", i, fixtureWords[seq%len(fixtureWords)], fixtureWords[(seq*5+1)%len(fixtureWords)])
		seq++
		exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, '_global', ?, ?, 'manual', 0.10, ?, ?)`,
			id, ruleCats[i%len(ruleCats)], text, stamp, stamp)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", xdgHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return dbPath, projDir
}

func behaviorFloorZeroBlock(t *testing.T, dbPath, projDir string) string {
	t.Helper()
	cfg := &config.Config{Injection: config.DefaultInjectionConfig()}
	cfg.Injection.BehaviorFloor = 0
	return SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
}

// TestSessionStartGlobalSliceHonoursBehaviorFloorZero pins that
// injection.behavior_floor: 0 turns off the _global two-pass rule reserve:
// with the facts spread across three non-rule categories so the per-category
// share admits them, low-importance rule rows do not displace the
// higher-importance facts.
func TestSessionStartGlobalSliceHonoursBehaviorFloorZero(t *testing.T) {
	dbPath, projDir := seedGlobalBehaviorFloorStore(t, []string{"fact", "architecture", "decision"})
	block := behaviorFloorZeroBlock(t, dbPath, projDir)

	if !strings.Contains(block, "8 shown of 20 total") {
		t.Errorf("global section should show the 8 highest-ranked facts of 20, got:\n%s", block)
	}
	if got := strings.Count(block, "`GFACT"); got != 8 {
		t.Errorf("global facts shown = %d, want 8:\n%s", got, block)
	}
	if got := strings.Count(block, "`GRULE"); got != 0 {
		t.Errorf("low-importance global rules shown = %d, want 0 under behavior_floor: 0:\n%s", got, block)
	}
}

// TestSessionStartGlobalShareKeepsBehaviorFloorZeroAtFourFacts pins the
// issue's fact-only dataset: behavior_floor: 0 disables the reserves, not the
// assembler's per-category share. The share admits at most half of the
// eight-slot global section from the fact category, so only the four
// highest-ranked facts fit and the next-ranked other categories are four
// low-importance rule rows. The 4+4 result comes from that share; the rows do
// not change when the reserve is turned off.
func TestSessionStartGlobalShareKeepsBehaviorFloorZeroAtFourFacts(t *testing.T) {
	dbPath, projDir := seedGlobalBehaviorFloorStore(t, []string{"fact"})

	cfg := &config.Config{Injection: config.DefaultInjectionConfig()}
	cfg.Injection.BehaviorFloor = 0
	budget := sessionPassiveBudget(cfg, "p1")
	if len(budget.Slices) < 2 {
		t.Fatalf("want project and global slices, got %d", len(budget.Slices))
	}
	global := budget.Slices[1]
	if global.TwoPass || global.BehaviorFloor != 0 {
		t.Fatalf("behavior_floor: 0 must disable the global reserve, got twoPass=%v floor=%d", global.TwoPass, global.BehaviorFloor)
	}

	block := SessionBlockAt(dbPath, projDir, cfg, time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))

	if got := strings.Count(block, "`GFACT"); got != 4 {
		t.Errorf("global facts shown = %d, want 4 from the per-category share:\n%s", got, block)
	}
	if got := strings.Count(block, "`GRULE"); got != 4 {
		t.Errorf("global rules shown = %d, want 4 backfilled beyond the fact category share:\n%s", got, block)
	}
	for _, id := range []string{"GFACT00", "GFACT01", "GFACT02", "GFACT03", "GRULE00", "GRULE01", "GRULE02", "GRULE03"} {
		if !strings.Contains(block, "`"+id+"`") {
			t.Errorf("row %s is missing from the share-limited block:\n%s", id, block)
		}
	}
	for _, id := range []string{"GFACT04", "GRULE04"} {
		if strings.Contains(block, "`"+id+"`") {
			t.Errorf("row %s should be below the eight shown rows:\n%s", id, block)
		}
	}
}
