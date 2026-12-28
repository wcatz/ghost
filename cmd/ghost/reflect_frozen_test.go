package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/mcpinit"
	"github.com/wcatz/ghost/internal/memory"
)

// emptyOpsReflectHarness is a CLI harness whose reflection answer carries no
// operations. Before the frozen-corpus skip, a project with zero consolidatable
// rows reached this harness with an empty id list, the reader refused the
// empty ops array, the repair turn asked again, and the phase failed.
func emptyOpsReflectHarness(t *testing.T, calls string) string {
	t.Helper()
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--help\" ]; then\n" +
		"  printf '%s\\n' '--safe-mode' '--restricted' '--strict-mcp-config' '--disable-slash-commands' '--tools' '--disallowedTools' '--setting-sources'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo x >> " + calls + "\n" +
		"printf '%s' '{\"learned_context\":\"nothing\",\"ops\":[]}'\n"
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake harness: %v", err)
	}
	return path
}

// seedFrozenRows fills projectID with one row of every kind reflect must leave
// alone, so the consolidatable set is empty.
func seedFrozenRows(t *testing.T, db *sql.DB, projectID string) {
	t.Helper()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	for _, m := range []memory.Memory{
		{Category: "fact", Content: "the user wrote this by hand", Source: "manual", Importance: 0.5},
		{Category: "fact", Content: "the shipped rule", Source: "builtin", Importance: 0.5},
		{Category: "fact", Content: "keep this pinned note", Source: "mcp", Importance: 0.5},
		{Category: "fact", Content: "keep this durable note", Source: "mcp", Importance: 0.5, Retention: memory.RetentionPersistent},
		{Category: "fact", Content: "a resolved note", Source: "mcp", Importance: 0.5},
	} {
		id, err := store.Create(ctx, projectID, m)
		if err != nil {
			t.Fatalf("seed frozen row %q: %v", m.Content, err)
		}
		if m.Content == "keep this pinned note" {
			if err := store.TogglePin(ctx, id, true); err != nil {
				t.Fatalf("pin row: %v", err)
			}
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE memories SET resolved_at = datetime('now') WHERE content = 'a resolved note'`); err != nil {
		t.Fatalf("resolve row: %v", err)
	}
}

// seedFrozenOnlyProject fills the project with one row of every kind reflect
// must leave alone, so the consolidatable set is empty.
func seedFrozenOnlyProject(t *testing.T, dataHome, project string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	db, err := memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	seedFrozenRows(t, db, project)
}

func frozenReflectEnv(home, dataHome, harness string) []string {
	env := []string{
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + dataHome,
		"PATH=" + filepath.Join(home, "empty-path"),
		"TMPDIR=" + filepath.Join(home, "tmp"),
		"GHOST_OLLAMA_URL=http://127.0.0.1:1",
		"GHOST_CLI_CLAUDE_BINARY=" + harness,
		"GHOST_CLI_OPENCODE_BINARY=" + filepath.Join(home, "no-such-opencode"),
		"GHOST_CLI_CODEX_BINARY=" + filepath.Join(home, "no-such-codex"),
		"GHOST_CLI_GOOSE_BINARY=" + filepath.Join(home, "no-such-goose"),
	}
	if v, ok := os.LookupEnv("GHOST_DEV_FORBID_DATA_DIR"); ok {
		env = append(env, "GHOST_DEV_FORBID_DATA_DIR="+v)
	}
	return env
}

func TestReflectWithNoConsolidatableMemoriesSkipsTheHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake harness requires a POSIX shell")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	const project = "frozen"
	seedFrozenOnlyProject(t, dataHome, project)
	calls := filepath.Join(t.TempDir(), "calls")
	harness := emptyOpsReflectHarness(t, calls)

	cmd := exec.Command(bin, "reflect", project, "--source", "claude-code", "--apply", "--require-llm")
	cmd.Env = frozenReflectEnv(home, dataHome, harness)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("reflect over a frozen-only project failed: %v\n%s", err, out.String())
	}
	if n := countLines(t, calls); n != 0 {
		t.Errorf("the harness answered %d consolidation turn(s), want none when no memory is consolidatable\n%s", n, out.String())
	}
	if strings.Contains(out.String(), "consolidation failed") {
		t.Errorf("the no-op reported a consolidation failure:\n%s", out.String())
	}
}

func TestReflectFrozenProjectNoOpsWithoutAnAvailableBackend(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"require-llm auto", []string{"--source", "claude-code", "--apply", "--require-llm"}},
		{"explicit cli", []string{"--tier", "cli", "--apply"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataHome := isolatedLifecycleEnv(t)
			home := filepath.Dir(dataHome)
			const project = "frozenunavailable"
			seedFrozenOnlyProject(t, dataHome, project)

			cmd := exec.Command(bin, append([]string{"reflect", project}, tc.args...)...)
			cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			if err := cmd.Run(); err != nil {
				t.Fatalf("reflect over a frozen-only project refused an unavailable backend: %v\n%s", err, out.String())
			}
			got := out.String()
			if !strings.Contains(got, "No consolidatable memories") {
				t.Errorf("the run did not report the no-op:\n%s", got)
			}
			if strings.Contains(got, "not available") || strings.Contains(got, "consolidation failed") {
				t.Errorf("the no-op reported an unavailable backend:\n%s", got)
			}
		})
	}
}

func TestReflectWithInputStillRefusesAnUnavailableBackend(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"require-llm auto", []string{"--source", "claude-code", "--apply", "--require-llm"}},
		{"explicit cli", []string{"--tier", "cli", "--apply"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataHome := isolatedLifecycleEnv(t)
			home := filepath.Dir(dataHome)
			const project = "hasinput"
			seedConsolidatableRows(t, filepath.Join(dataHome, "ghost", "ghost.db"), project, 1)

			cmd := exec.Command(bin, append([]string{"reflect", project}, tc.args...)...)
			cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			err := cmd.Run()
			if err == nil {
				t.Fatalf("reflect with consolidatable input ran without an available backend:\n%s", out.String())
			}
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("run reflect: %v", err)
			}
			if ee.ExitCode() != 1 {
				t.Errorf("exit = %d, want 1; output:\n%s", ee.ExitCode(), out.String())
			}
			got := out.String()
			if tc.name == "require-llm auto" && !strings.Contains(got, "not available") {
				t.Errorf("the refusal does not report the unavailable backend:\n%s", got)
			}
			if tc.name == "explicit cli" && !strings.Contains(got, "requires the") {
				t.Errorf("the refusal does not report the missing cli binary:\n%s", got)
			}
		})
	}
}

func TestReflectFrozenProjectStillRefusesInvalidSelections(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"removed haiku tier", []string{"--tier", "haiku", "--apply"}, "haiku tier removed"},
		{"sqlite with require-llm", []string{"--tier", "sqlite", "--require-llm", "--apply"}, "--require-llm conflicts with --tier sqlite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataHome := isolatedLifecycleEnv(t)
			home := filepath.Dir(dataHome)
			const project = "frozeninvalid"
			seedFrozenOnlyProject(t, dataHome, project)

			cmd := exec.Command(bin, append([]string{"reflect", project}, tc.args...)...)
			cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			err := cmd.Run()
			if err == nil {
				t.Fatalf("reflect accepted invalid selection over a frozen-only project:\n%s", out.String())
			}
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("run reflect: %v", err)
			}
			if ee.ExitCode() != 1 {
				t.Errorf("exit = %d, want 1; output:\n%s", ee.ExitCode(), out.String())
			}
			got := out.String()
			if !strings.Contains(got, tc.want) {
				t.Errorf("the refusal does not say %q:\n%s", tc.want, got)
			}
			if strings.Contains(got, "No consolidatable memories") {
				t.Errorf("the no-op swallowed the invalid-selection refusal:\n%s", got)
			}
		})
	}
}

func TestLifecycleReflectWithNoConsolidatableMemoriesIsANoOp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake harness requires a POSIX shell")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	const project = "frozenlife"
	seedFrozenOnlyProject(t, dataHome, project)
	calls := filepath.Join(t.TempDir(), "calls")
	harness := emptyOpsReflectHarness(t, calls)

	cmd := exec.Command(bin, "lifecycle", "--project", project, "--source", "claude-code")
	cmd.Env = frozenReflectEnv(home, dataHome, harness)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("lifecycle over a frozen-only project failed: %v\n%s", err, out.String())
	}
	got := out.String()
	if n := countLines(t, calls); n != 0 {
		t.Errorf("the harness answered %d consolidation turn(s), want none when no memory is consolidatable\n%s", n, got)
	}
	if strings.Contains(got, "consolidation failed") || strings.Contains(got, "reflect failed") {
		t.Errorf("the reflect phase failed on a frozen-only project:\n%s", got)
	}
	marker := filepath.Join(dataHome, "ghost", mcpinit.LifecycleFailureMarkerFile(project))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		b, _ := os.ReadFile(marker) //nolint:gosec // a path this test chose
		t.Errorf("lifecycle recorded a failure for a frozen-only project (stat err = %v):\n%s", err, b)
	}
}

func TestLifecycleNoBackendFrozenProjectIsANoOp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	const project = "frozennocli"
	seedFrozenOnlyProject(t, dataHome, project)

	cmd := exec.Command(bin, "lifecycle", "--project", project, "--source", "claude-code")
	cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("lifecycle with no CLI backend over a frozen-only project failed: %v\n%s", err, out.String())
	}
	got := out.String()
	if strings.Contains(got, "reflect failed") || strings.Contains(got, "no CLI LLM backend") {
		t.Errorf("lifecycle recorded a reflect failure on a frozen-only project:\n%s", got)
	}
	marker := filepath.Join(dataHome, "ghost", mcpinit.LifecycleFailureMarkerFile(project))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		b, _ := os.ReadFile(marker) //nolint:gosec // a path this test chose
		t.Errorf("lifecycle with no CLI backend recorded a failure for a frozen-only project (stat err = %v):\n%s", err, b)
	}
}

func TestLifecycleNoBackendOverBoundProjectIsANoOp(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	const project = "overboundnocli"
	seedConsolidatableRows(t, filepath.Join(dataHome, "ghost", "ghost.db"), project, 2001)

	cmd := exec.Command(bin, "lifecycle", "--project", project, "--source", "claude-code")
	cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("lifecycle with no CLI backend over an over-bound project failed: %v\n%s", err, out.String())
	}
	got := out.String()
	if strings.Contains(got, "reflect failed") || strings.Contains(got, "no CLI LLM backend") {
		t.Errorf("lifecycle recorded a reflect failure over an over-bound project:\n%s", got)
	}
	marker := filepath.Join(dataHome, "ghost", mcpinit.LifecycleFailureMarkerFile(project))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		b, _ := os.ReadFile(marker) //nolint:gosec // a path this test chose
		t.Errorf("lifecycle with no CLI backend recorded a failure for an over-bound project (stat err = %v):\n%s", err, b)
	}
}

func TestLifecycleNoBackendAtInputBoundStillRecordsFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	const project = "atboundnocli"
	seedConsolidatableRows(t, filepath.Join(dataHome, "ghost", "ghost.db"), project, 2000)

	cmd := exec.Command(bin, "lifecycle", "--project", project, "--source", "claude-code")
	cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		t.Fatalf("lifecycle with no CLI backend at the input bound exited 0:\n%s", out.String())
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("run lifecycle: %v", err)
	}
	if ee.ExitCode() != 1 {
		t.Errorf("exit = %d, want 1; output:\n%s", ee.ExitCode(), out.String())
	}
	marker := filepath.Join(dataHome, "ghost", mcpinit.LifecycleFailureMarkerFile(project))
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("lifecycle with no CLI backend at the input bound recorded no marker: %v\n%s", err, out.String())
	}
	if !strings.Contains(string(b), mcpinit.NoLLMBackendError) {
		t.Errorf("marker %q does not record the missing backend", b)
	}
}

func TestLifecycleNoBackendWithInputStillRecordsFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	const project = "hasinputnocli"
	seedConsolidatableRows(t, filepath.Join(dataHome, "ghost", "ghost.db"), project, 1)

	cmd := exec.Command(bin, "lifecycle", "--project", project, "--source", "claude-code")
	cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		t.Fatalf("lifecycle with no CLI backend over a project with input exited 0:\n%s", out.String())
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("run lifecycle: %v", err)
	}
	if ee.ExitCode() != 1 {
		t.Errorf("exit = %d, want 1; output:\n%s", ee.ExitCode(), out.String())
	}
	marker := filepath.Join(dataHome, "ghost", mcpinit.LifecycleFailureMarkerFile(project))
	b, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("lifecycle with no CLI backend over input recorded no marker: %v\n%s", err, out.String())
	}
	if !strings.Contains(string(b), mcpinit.NoLLMBackendError) {
		t.Errorf("marker %q does not record the missing backend", b)
	}
}

func TestLifecycleNoBackendUnresolvedProjectStillRecordsFailure(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	dataHome := isolatedLifecycleEnv(t)
	home := filepath.Dir(dataHome)
	// The store exists and is readable, but holds no project by this name.
	seedFrozenOnlyProject(t, dataHome, "someotherproject")
	const project = "nosuchproject"

	cmd := exec.Command(bin, "lifecycle", "--project", project, "--source", "claude-code")
	cmd.Env = frozenReflectEnv(home, dataHome, filepath.Join(home, "no-such-claude"))
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err == nil {
		t.Fatalf("lifecycle with no CLI backend over an unresolved project exited 0:\n%s", out.String())
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("run lifecycle: %v", err)
	}
	if ee.ExitCode() != 1 {
		t.Errorf("exit = %d, want 1; output:\n%s", ee.ExitCode(), out.String())
	}
	marker := filepath.Join(dataHome, "ghost", mcpinit.LifecycleFailureMarkerFile(project))
	b, err := os.ReadFile(marker) //nolint:gosec // a path this test chose
	if err != nil {
		t.Fatalf("lifecycle with no CLI backend over an unresolved project recorded no marker: %v\n%s", err, out.String())
	}
	if !strings.Contains(string(b), mcpinit.NoLLMBackendError) {
		t.Errorf("marker %q does not record the missing backend", b)
	}
}

func TestReflectFrozenNoOpWithholdsTokenShapedProjectOperand(t *testing.T) {
	dataHome := isolatedLifecycleEnv(t)
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	db, err := memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	cred := reflectCredential()
	store := memory.NewStore(db, nil)
	if err := store.EnsureProject(context.Background(), cred, "/nonexistent/ordinary-project-path", "ordinary-name"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	seedFrozenRows(t, db, cred)
	if err := db.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}

	origArgs := os.Args
	os.Args = []string{origArgs[0], "reflect", cred}
	defer func() { os.Args = origArgs }()

	combined := captureStderr(t, func() { runReflect() })
	const placeholder = "<project withheld: it holds a GitHub personal access token>"
	want := "No consolidatable memories for project \"" + placeholder + "\"; skipping consolidation (no LLM call)."
	if !strings.Contains(combined, want) {
		t.Errorf("the no-op line does not withhold the token-shaped project operand:\n%s", combined)
	}
	if strings.Contains(combined, cred) {
		t.Errorf("the no-op output printed the token-shaped project operand verbatim:\n%s", combined)
	}
}
