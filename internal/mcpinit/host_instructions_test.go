package mcpinit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

const sampleInstructions = `# Rules

## Git
1. Never commit directly to ` + "`main`" + `. Always feature branch + PR.
2. NEVER add ` + "`Co-Authored-By`" + ` or any AI attribution to commit messages.
3. Never revert, downgrade, pin back, or hold a dependency bump as a "fix".
   Root-cause it in the owning repo.

## Stack
- Go 1.24.0+
- Monitoring: kube-prometheus-stack
`

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestHostInstructionFiles: each host gets the files that host loads and no
// other, because withholding a row over a file the host never read would hide
// the row's only copy.
func TestHostInstructionFiles(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	repo := filepath.Join(home, "git", "repo")
	cwd := filepath.Join(repo, "sub")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_DISABLE_CLAUDE_MDS", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	for _, p := range []string{
		filepath.Join(home, ".claude", "CLAUDE.md"),
		filepath.Join(repo, "CLAUDE.md"),
		filepath.Join(cwd, ".claude", "CLAUDE.md"),
		filepath.Join(repo, "AGENTS.md"),
		filepath.Join(home, ".config", "opencode", "AGENTS.md"),
	} {
		writeFile(t, p, "x")
	}

	has := func(files []string, p string) bool {
		for _, f := range files {
			if f == p {
				return true
			}
		}
		return false
	}

	claude := hostInstructionFiles(hostevent.SourceClaudeCode, cwd, home)
	for _, p := range []string{
		filepath.Join(home, ".claude", "CLAUDE.md"),
		filepath.Join(repo, "CLAUDE.md"),
		filepath.Join(cwd, ".claude", "CLAUDE.md"),
	} {
		if !has(claude, p) {
			t.Errorf("claude-code files %v: missing %s", claude, p)
		}
	}
	for _, f := range claude {
		if strings.HasSuffix(f, "AGENTS.md") {
			t.Errorf("claude-code files include %s, which Claude Code does not load", f)
		}
	}

	oc := hostInstructionFiles(hostevent.SourceOpencode, cwd, home)
	for _, p := range []string{
		filepath.Join(home, ".config", "opencode", "AGENTS.md"),
		filepath.Join(repo, "AGENTS.md"),
	} {
		if !has(oc, p) {
			t.Errorf("opencode files %v: missing %s", oc, p)
		}
	}
	for _, f := range oc {
		if strings.HasSuffix(f, "CLAUDE.md") {
			t.Errorf("opencode files include %s, which opencode does not load", f)
		}
	}

	if got := hostInstructionFiles(hostevent.Source("codex"), cwd, home); len(got) != 0 {
		t.Errorf("a host with no known file list got %v, want none", got)
	}

	t.Setenv("CLAUDE_CODE_DISABLE_CLAUDE_MDS", "1")
	if got := hostInstructionFiles(hostevent.SourceClaudeCode, cwd, home); len(got) != 0 {
		t.Errorf("with CLAUDE_CODE_DISABLE_CLAUDE_MDS set, got %v, want none", got)
	}
}

// TestSessionStartWithholdsGlobalCoveredByHostInstructions: end to end through
// the session loader, a pinned global restating a loaded rule is withheld, the
// header counts it, and an uncovered pinned global stays.
func TestSessionStartWithholdsGlobalCoveredByHostInstructions(t *testing.T) {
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
	insertProject(t, db, "pcover", canonical, "cover")
	if _, err := db.Exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	for id, content := range map[string]string{
		"COVERED0": "NEVER add Co-Authored-By or any AI attribution to commit messages. All commits belong to the user.",
		"KEPTROW0": "NEVER stack PRs (a PR based on another PR's branch). Every piece of work gets its own branch against main.",
	} {
		if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, importance, source, pinned) VALUES (?, '_global', 'preference', ?, 1.0, 'mcp', 1)`, id, content); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()

	blocks := instructionBlocks(sampleInstructions)
	covered := func(c memory.Candidate) bool { return coveredByInstructions(c.Content, blocks) }
	now := time.Now().UTC()
	_, _, _, globals, _, _, _, _, tally :=
		loadSessionContextFrom(dbPath, canonical, mustHookConfig(t), func() time.Time { return now }, "", covered, "")
	var ids []string
	for _, g := range globals {
		ids = append(ids, g.ID)
	}
	if len(ids) != 1 || ids[0] != "KEPTROW0" {
		t.Errorf("globals = %v, want only KEPTROW0", ids)
	}
	if tally.globals.Withheld != 1 {
		t.Errorf("global tally = %+v, want 1 withheld", tally.globals)
	}
}

// TestRenderSessionContextForOpencodeWithholdsAgentsMdRules: the `ghost context`
// path opencode's plugin calls. With the opencode source, a global restating a
// rule from the project's AGENTS.md is left out; without a source, it stays.
func TestRenderSessionContextForOpencodeWithholdsAgentsMdRules(t *testing.T) {
	dir, dbPath := historicalStore(t)
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(t.TempDir(), "oc"))
	writeFile(t, filepath.Join(dir, "AGENTS.md"), sampleInstructions)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatal(err)
	}
	const rule = "NEVER add Co-Authored-By or any AI attribution to commit messages. All commits belong to the user."
	if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, importance, source, pinned) VALUES ('COVERED1', '_global', 'preference', ?, 1.0, 'mcp', 1)`, rule); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	if plain := RenderSessionContext(dir); !strings.Contains(plain, "COVERED1") {
		t.Fatalf("without a source the rule must stay:\n%s", plain)
	}
	if oc := RenderSessionContextFor(dir, hostevent.SourceOpencode); strings.Contains(oc, "COVERED1") {
		t.Errorf("opencode block repeats a rule its AGENTS.md already gives it:\n%s", oc)
	}
}

// TestSessionBlockAllCoveredReportsHostInstructionSentence: when every project
// row restates the host's instruction files, the block says they were withheld
// for that reason rather than claiming no matching memories were found.
func TestSessionBlockAllCoveredReportsHostInstructionSentence(t *testing.T) {
	dir, dbPath := historicalStore(t)
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(t.TempDir(), "oc"))
	const rule = "NEVER add Co-Authored-By or any AI attribution to commit messages. All commits belong to the user."
	writeFile(t, filepath.Join(dir, "AGENTS.md"), "# Rules\n\n- "+rule+"\n")

	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE memories SET content = ? WHERE id = 'histmem1'`, rule); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	block := RenderSessionContextFor(dir, hostevent.SourceOpencode)
	if strings.Contains(block, "No matching memories found") {
		t.Errorf("all-covered block reports an absent match:\n%s", block)
	}
	if !strings.Contains(block, "instruction files") {
		t.Errorf("all-covered block does not state the host-instruction withholding:\n%s", block)
	}
}

// TestSessionBlockCoveredPlusExpiredDoesNotClaimEveryCandidate: the passive read
// counts expired rows only for a bucket that fetched nothing, so beside a covered
// row only the store's count knows of them. The project section reads the same
// with and without a global row.
func TestSessionBlockCoveredPlusExpiredDoesNotClaimEveryCandidate(t *testing.T) {
	for _, tc := range []struct {
		name      string
		globalRow bool
	}{
		{"no global row", false},
		{"one global row", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, dbPath := historicalStore(t)
			t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(t.TempDir(), "oc"))
			const rule = "NEVER add Co-Authored-By or any AI attribution to commit messages. All commits belong to the user."
			writeFile(t, filepath.Join(dir, "AGENTS.md"), "# Rules\n\n- "+rule+"\n")

			db, err := memory.OpenDB(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`UPDATE memories SET content = ? WHERE id = 'histmem1'`, rule)
			exec(`INSERT INTO memories (id, project_id, category, content, source, valid_until)
				VALUES ('histexpired', 'histproj', 'fact', 'the old mirror is read first', 'manual', '2001-01-01 00:00:00')`)
			if tc.globalRow {
				exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES (?, '', ?)`, memory.GlobalProjectID, memory.GlobalProjectID)
				exec(`INSERT INTO memories (id, project_id, category, content, source)
					VALUES ('histglobal', ?, 'preference', 'prefer tabs in makefiles', 'manual')`, memory.GlobalProjectID)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			block := RenderSessionContextFor(dir, hostevent.SourceOpencode)
			if tc.globalRow != strings.Contains(block, "prefer tabs in makefiles") {
				t.Fatalf("global row presence wrong:\n%s", block)
			}
			if strings.Contains(block, "Every candidate") {
				t.Errorf("block claims every candidate is covered beside an expired row:\n%s", block)
			}
			if !strings.Contains(block, "Some candidates") {
				t.Errorf("block does not state the mixed host-instruction withholding:\n%s", block)
			}
		})
	}
}
