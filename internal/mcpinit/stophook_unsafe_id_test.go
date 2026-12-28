package mcpinit

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSpawnLifecycle_UnsafeProjectIDWarningWithholdsATokenShapedID pins the
// rendering of the stop hook's warning about a resolved project id that cannot
// be used in a filename. A stored id is not token-guarded, so a path-shaped id
// can carry a token-shaped segment, and the warning fires on every turn in that
// project: with the raw id in it, each turn would print the value to the hook's
// stderr. The warning must go through memory.RefusalArg, as docs/invariants.md
// requires.
//
// The control is an ordinary unsafe id. A renderer that withheld everything
// would pass the token half and leave the warning unable to say which id it
// refused, so that half asserts the id is still named.
func TestSpawnLifecycle_UnsafeProjectIDWarningWithholdsATokenShapedID(t *testing.T) {
	// Obviously fake, built from parts and shaped by the detector's own GitHub
	// rule. The slashes make the whole id unsafe for a path.
	tokenSegment := "ghp_" + strings.Repeat("a", 36)
	tokenID := "org/" + tokenSegment + "/repo"
	const ordinaryID = "team/../ordinary-escape"

	run := func(t *testing.T, id string) string {
		t.Helper()
		dataHome := isolatedHome(t)
		writeGhostConfigFile(t, "reflection:\n  auto_resolve: true\n")
		dir := filepath.Join(t.TempDir(), "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		canonical, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatalf("EvalSymlinks: %v", err)
		}
		seedProject(t, dataHome, id, canonical, "Unsafe Project")
		if safeProjectIDComponent(id) {
			t.Fatalf("test setup: %q must be unsafe for a path", id)
		}
		logs := captureLogOutput(t)
		spawnLifecycleIfConfigured(canonical, "", io.Discard)
		return logs.String()
	}

	t.Run("token-shaped id is withheld", func(t *testing.T) {
		out := run(t, tokenID)
		if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "not a safe filename component") {
			t.Fatalf("the unsafe-id warning was not emitted:\n%s", out)
		}
		if strings.Contains(out, tokenSegment) {
			t.Errorf("the warning repeats the token-shaped segment:\n%s", out)
		}
		if strings.Contains(out, tokenID) {
			t.Errorf("the warning repeats the raw project id:\n%s", out)
		}
		if !strings.Contains(out, "project id withheld: it holds a GitHub personal access token") {
			t.Errorf("the warning does not name the withheld argument and its format:\n%s", out)
		}
	})

	t.Run("ordinary unsafe id is still named", func(t *testing.T) {
		out := run(t, ordinaryID)
		if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "not a safe filename component") {
			t.Fatalf("the unsafe-id warning was not emitted:\n%s", out)
		}
		if !strings.Contains(out, ordinaryID) {
			t.Errorf("the warning no longer names the id it refused:\n%s", out)
		}
		if strings.Contains(out, "withheld") {
			t.Errorf("an ordinary id was withheld:\n%s", out)
		}
	})
}

// TestSpawnLifecycle_UnsafeProjectIDLeavesDurableFailure pins that the stop
// hook's refusal of an unsafe project id is not stderr-only. The host owns that
// stream, so a project whose id cannot be keyed into a lifecycle filename left
// no record at all: every turn warned and nothing else remembered that the
// project was never maintained. The hook must write the same per-project
// failure marker it writes for every other spawn it refuses.
func TestSpawnLifecycle_UnsafeProjectIDLeavesDurableFailure(t *testing.T) {
	dataHome := isolatedHome(t)
	writeGhostConfigFile(t, "reflection:\n  auto_resolve: true\n")
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	const id = "team/api"
	seedProject(t, dataHome, id, canonical, "Team API")
	if safeProjectIDComponent(id) {
		t.Fatalf("test setup: %q must be unsafe for a path", id)
	}

	spawnLifecycleIfConfigured(canonical, "", io.Discard)

	b, err := os.ReadFile(filepath.Join(dataHome, "ghost", projectMarkerFile(id)))
	if err != nil {
		t.Fatalf("the refusal left no durable failure marker: %v", err)
	}
	var m struct {
		Project      string   `json:"project"`
		PhasesFailed []string `json:"phases_failed"`
		Error        string   `json:"error"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal marker %q: %v", b, err)
	}
	if m.Project != id {
		t.Errorf("marker project = %q, want %q", m.Project, id)
	}
	if len(m.PhasesFailed) != 1 || m.PhasesFailed[0] != "resolve" {
		t.Errorf("marker phases_failed = %v, want [resolve]", m.PhasesFailed)
	}
	if !strings.Contains(m.Error, "not a safe filename component") {
		t.Errorf("marker error = %q, want the unsafe-id explanation", m.Error)
	}
	if _, err := os.Stat(filepath.Join(dataHome, "ghost", "lifecycle.log")); !os.IsNotExist(err) {
		t.Errorf("no lifecycle process may spawn from the refused guard, lifecycle.log stat err = %v", err)
	}

	// The marker's own cause must change what the next session start says:
	// the ordinary alert offers a retry and points at the CLI binaries, and
	// neither can help while the id cannot key lifecycle bookkeeping. The
	// alert has to name the rename instead.
	alert := lifecycleFailureAlert(id, "Team API")
	if !strings.Contains(alert, "cannot be maintained unattended") {
		t.Errorf("the session-start alert does not say the project cannot be maintained:\n%s", alert)
	}
	if !strings.Contains(alert, "not a safe filename component") {
		t.Errorf("the alert does not say why:\n%s", alert)
	}
	if !strings.Contains(alert, "Rename the project id") {
		t.Errorf("the alert does not name the repair:\n%s", alert)
	}
	if strings.Contains(alert, "ghost lifecycle --project") {
		t.Errorf("the alert offers a retry that cannot help the unsafe id:\n%s", alert)
	}
	if strings.Contains(alert, "cli.*_binary") {
		t.Errorf("the alert points at CLI binaries for an id no run can use:\n%s", alert)
	}
}

// TestSpawnLifecycle_ReflectOnlyNoLLMUnsafeProjectIDRecordsUnsafeMarker pins the
// no-LLM early return of the reflect-only stop-hook path: it resolves the
// project before it can record a skip marker, so an unsafe project id must be
// refused there with the same durable cause as the ordinary spawn path. Without
// that guard the marker records "no CLI LLM backend available" and the next
// session-start alert offers a retry that cannot work for an id no lifecycle
// file can be keyed on.
func TestSpawnLifecycle_ReflectOnlyNoLLMUnsafeProjectIDRecordsUnsafeMarker(t *testing.T) {
	dataHome := isolatedHome(t)
	writeGhostConfigFile(t, "reflection:\n  auto_reflect: true\n")
	t.Setenv("PATH", t.TempDir())
	for _, k := range []string{"GHOST_CLI_CLAUDE_BINARY", "GHOST_CLI_OPENCODE_BINARY", "GHOST_CLI_CODEX_BINARY", "GHOST_CLI_GOOSE_BINARY"} {
		t.Setenv(k, filepath.Join(t.TempDir(), "missing-"+strings.ToLower(k)))
	}

	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	const id = "bad/id"
	seedProject(t, dataHome, id, canonical, "Bad Project")
	seedHookMemory(t, dataHome, id, "a consolidatable note", "mcp")
	if safeProjectIDComponent(id) {
		t.Fatalf("test setup: %q must be unsafe for a path", id)
	}

	spawnLifecycleIfConfigured(canonical, "codex", io.Discard)

	b, err := os.ReadFile(filepath.Join(dataHome, "ghost", projectMarkerFile(id)))
	if err != nil {
		t.Fatalf("the refusal left no durable failure marker: %v", err)
	}
	var m struct {
		Project      string   `json:"project"`
		PhasesFailed []string `json:"phases_failed"`
		Error        string   `json:"error"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal marker %q: %v", b, err)
	}
	if m.Project != id {
		t.Errorf("marker project = %q, want %q", m.Project, id)
	}
	if len(m.PhasesFailed) != 1 || m.PhasesFailed[0] != "reflect" {
		t.Errorf("marker phases_failed = %v, want [reflect]", m.PhasesFailed)
	}
	if m.Error != UnsafeProjectIDError {
		t.Errorf("marker error = %q, want %q", m.Error, UnsafeProjectIDError)
	}
	if _, err := os.Stat(filepath.Join(dataHome, "ghost", "lifecycle.log")); !os.IsNotExist(err) {
		t.Errorf("no lifecycle process may spawn from the refused guard, lifecycle.log stat err = %v", err)
	}

	alert := lifecycleFailureAlert(id, "Bad Project")
	if !strings.Contains(alert, "cannot be maintained unattended") {
		t.Errorf("the session-start alert does not say the project cannot be maintained:\n%s", alert)
	}
	if !strings.Contains(alert, "Rename the project id") {
		t.Errorf("the alert does not name the repair:\n%s", alert)
	}
	if strings.Contains(alert, "ghost lifecycle --project") {
		t.Errorf("the alert offers a retry that cannot help the unsafe id:\n%s", alert)
	}
	if strings.Contains(alert, "cli.*_binary") {
		t.Errorf("the alert points at CLI binaries for an id no run can use:\n%s", alert)
	}
}

// TestSpawnLifecycle_ReflectOnlyNoLLMTokenShapedUnsafeIDWithholdsMarkerProject
// pins the no-LLM reflect-only path against a resolved project id that carries
// a token-shaped segment. The warning is redacted, but the marker must not
// record the raw resolved id in its project field; the stored marker and the
// alert must never carry the token-shaped value, and the marker must still be
// found for the project.
func TestSpawnLifecycle_ReflectOnlyNoLLMTokenShapedUnsafeIDWithholdsMarkerProject(t *testing.T) {
	dataHome := isolatedHome(t)
	writeGhostConfigFile(t, "reflection:\n  auto_reflect: true\n")
	t.Setenv("PATH", t.TempDir())
	for _, k := range []string{"GHOST_CLI_CLAUDE_BINARY", "GHOST_CLI_OPENCODE_BINARY", "GHOST_CLI_CODEX_BINARY", "GHOST_CLI_GOOSE_BINARY"} {
		t.Setenv(k, filepath.Join(t.TempDir(), "missing-"+strings.ToLower(k)))
	}

	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	tokenSegment := "ghp_" + strings.Repeat("a", 36)
	id := "org/" + tokenSegment + "/repo"
	seedProject(t, dataHome, id, canonical, "Unsafe Project")
	seedHookMemory(t, dataHome, id, "a consolidatable note", "mcp")
	if safeProjectIDComponent(id) {
		t.Fatalf("test setup: %q must be unsafe for a path", id)
	}

	spawnLifecycleIfConfigured(canonical, "codex", io.Discard)

	markerPath := filepath.Join(dataHome, "ghost", projectMarkerFile(id))
	b, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("the refusal left no durable failure marker: %v", err)
	}
	if strings.Contains(string(b), tokenSegment) {
		t.Errorf("the marker persists the token-shaped segment: %s", b)
	}
	var m struct {
		Project      string   `json:"project"`
		PhasesFailed []string `json:"phases_failed"`
		Error        string   `json:"error"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal marker %q: %v", b, err)
	}
	if !strings.Contains(m.Project, "withheld") {
		t.Errorf("marker project = %q, want a withheld placeholder", m.Project)
	}
	if m.Error != UnsafeProjectIDError {
		t.Errorf("marker error = %q, want %q", m.Error, UnsafeProjectIDError)
	}

	alert := lifecycleFailureAlert(id, "Unsafe Project")
	if !strings.HasPrefix(alert, "**Ghost maintenance alert:**") {
		t.Fatalf("the alert no longer finds the marker for the project: %q", alert)
	}
	if strings.Contains(alert, tokenSegment) {
		t.Errorf("the alert repeats the token-shaped segment: %s", alert)
	}
	if !strings.Contains(alert, "cannot be maintained unattended") {
		t.Errorf("the alert does not say the project cannot be maintained:\n%s", alert)
	}
}

// TestSpawnLifecycle_UnsafeProjectIDRefusalNamesOnlyPhasesWithWork: a project
// with nothing to consolidate is a successful no-op for reflect, so the
// unsafe-id refusal must not record reflect as blocked for it, whether or not a
// backend is available. Phases other than reflect, and a project that does hold
// input, keep the record (#2394).
func TestSpawnLifecycle_UnsafeProjectIDRefusalNamesOnlyPhasesWithWork(t *testing.T) {
	const id = "team/api"
	backend, err := os.Executable()
	if err != nil {
		t.Fatalf("locate an existing executable: %v", err)
	}
	for _, tc := range []struct {
		name    string
		config  string
		backend bool
		source  string
		want    []string
	}{
		{"frozen only, no backend", "reflection:\n  auto_reflect: true\n", false, "manual", nil},
		{"frozen only, backend", "reflection:\n  auto_reflect: true\n", true, "manual", nil},
		{"input, backend", "reflection:\n  auto_reflect: true\n", true, "mcp", []string{"reflect"}},
		{"frozen only, resolve on", "reflection:\n  auto_reflect: true\n  auto_resolve: true\n", true, "manual", []string{"resolve"}},
		{"input, resolve on", "reflection:\n  auto_reflect: true\n  auto_resolve: true\n", true, "mcp", []string{"reflect", "resolve"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataHome, projDir := setupNoLLMHookProject(t, id)
			writeGhostConfigFile(t, tc.config)
			if tc.backend {
				t.Setenv("GHOST_CLI_CLAUDE_BINARY", backend)
			}
			seedHookMemory(t, dataHome, id, "a note about the deploy", tc.source)

			seen := captureLifecycleChild(t)
			spawnLifecycleIfConfigured(projDir, "claude-code", io.Discard)

			if len(*seen) != 0 {
				t.Errorf("a lifecycle child was started for an unsafe id: %v", *seen)
			}
			b, err := os.ReadFile(filepath.Join(dataHome, "ghost", projectMarkerFile(id))) //nolint:gosec // a path this test chose
			if tc.want == nil {
				if !os.IsNotExist(err) {
					t.Errorf("a project with nothing to consolidate left a failure marker (read err = %v):\n%s", err, b)
				}
				if alert := lifecycleFailureAlert(id, "Reflect Project"); alert != "" {
					t.Errorf("the next session start raises an alert for it:\n%s", alert)
				}
				return
			}
			if err != nil {
				t.Fatalf("the refusal left no durable failure marker: %v", err)
			}
			var m struct {
				PhasesFailed []string `json:"phases_failed"`
				Error        string   `json:"error"`
			}
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatalf("unmarshal marker %q: %v", b, err)
			}
			if strings.Join(m.PhasesFailed, ",") != strings.Join(tc.want, ",") || m.Error != UnsafeProjectIDError {
				t.Errorf("marker = %+v, want phases %v and the unsafe-id cause", m, tc.want)
			}
		})
	}
}

// TestSpawnLifecycle_UnsafeProjectIDWithNoReflectWorkClearsAnEarlierMarker: no
// lifecycle run can start for an unsafe id, so the hook itself clears the marker
// an earlier Stop left once reflect, the only enabled phase, has nothing to do.
// It clears exactly when the run a safe id gets would: not without a backend,
// where no phase runs, and not another project's marker.
func TestSpawnLifecycle_UnsafeProjectIDWithNoReflectWorkClearsAnEarlierMarker(t *testing.T) {
	backend, err := os.Executable()
	if err != nil {
		t.Fatalf("locate an existing executable: %v", err)
	}
	for _, tc := range []struct {
		name    string
		id      string
		backend bool
		cleared bool
	}{
		{"backend", "team/api", true, true},
		{"backend, token-shaped id", "org/ghp_" + strings.Repeat("a", 36) + "/repo", true, true},
		{"no backend", "team/api", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataHome, projDir := setupNoLLMHookProject(t, tc.id)
			if tc.backend {
				t.Setenv("GHOST_CLI_CLAUDE_BINARY", backend)
			}
			seedHookMemory(t, dataHome, tc.id, "the user wrote this by hand", "manual")
			const other = "team_api"
			for _, id := range []string{tc.id, other} {
				if err := WriteLifecycleFailure(id, []string{"reflect"}, UnsafeProjectIDError); err != nil {
					t.Fatalf("write the earlier marker: %v", err)
				}
			}

			var stderr strings.Builder
			spawnLifecycleIfConfigured(projDir, "claude-code", &stderr)

			dir := filepath.Join(dataHome, "ghost")
			if _, err := os.Stat(filepath.Join(dir, projectMarkerFile(tc.id))); os.IsNotExist(err) != tc.cleared {
				t.Errorf("marker cleared = %v (stat err = %v), want %v", os.IsNotExist(err), err, tc.cleared)
			}
			if alert := lifecycleFailureAlert(tc.id, "Reflect Project"); (alert == "") != tc.cleared {
				t.Errorf("the next session start's alert = %q, want silence %v", alert, tc.cleared)
			}
			if _, err := os.Stat(filepath.Join(dir, projectMarkerFile(other))); err != nil {
				t.Errorf("another project's marker was removed: %v", err)
			}
			if stderr.Len() != 0 {
				t.Errorf("hook stderr = %q, want nothing", stderr.String())
			}
		})
	}
}
