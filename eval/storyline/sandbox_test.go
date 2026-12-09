package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/ai"
)

// TestScratchEnvConfinesEveryRoot is the isolation contract every ghost process
// in a run inherits: the data dir, the config dir and HOME are all inside the
// run's own scratch tree, so a run cannot reach the developer's store, and no
// inherited XDG or Anthropic credential survives to be used instead.
func TestScratchEnvConfinesEveryRoot(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/leak/data")
	t.Setenv("XDG_CONFIG_HOME", "/leak/config")
	t.Setenv("HOME", "/leak/home")
	t.Setenv("ANTHROPIC_API_KEY", "sk-leak")
	t.Setenv("anthropic_api_key", "sk-leak-lower")
	// The opencode child's own auth path (eval/cycle's mechanism) has to survive:
	// it is the credential the sandboxed LLM stages authenticate with.
	t.Setenv("OPENCODE_API_KEY", "oc-live")

	env := scratchEnv("/scratch", "")
	// The forbidden-dir variable is the one place the developer's own roots are
	// SUPPOSED to appear: it names what the child must not touch.
	var kept []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GHOST_DEV_FORBID_DATA_DIR=") {
			kept = append(kept, kv)
		}
	}
	joined := strings.Join(kept, "\n")
	for _, want := range []string{
		"XDG_DATA_HOME=/scratch/data",
		"XDG_CONFIG_HOME=/scratch/config",
		"HOME=/scratch/home",
		"OPENCODE_API_KEY=oc-live",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("child env is missing %s", want)
		}
	}
	if strings.Contains(joined, "/leak/") {
		t.Error("an inherited root leaked into the child env")
	}
	for _, kv := range env {
		if key, _, _ := strings.Cut(kv, "="); strings.EqualFold(key, "ANTHROPIC_API_KEY") {
			t.Errorf("ANTHROPIC_API_KEY survived as %q", kv)
		}
	}
}

// TestScratchEnvPinsTheRunModelForEveryHarnessCall: the arc's classification
// (`ghost supersede`, `ghost resolve`) reads GHOST_OPENCODE_MODEL, so a run that
// names a model has to put it in the environment EVERY ghost process inherits —
// otherwise the sessions are graded by one model and the reversal between them is
// decided by another. An inherited pin from the developer's own shell is dropped
// rather than inherited: a run must be reproducible from its own flags.
func TestScratchEnvPinsTheRunModelForEveryHarnessCall(t *testing.T) {
	t.Setenv("GHOST_OPENCODE_MODEL", "somebody-elses/model")

	env := scratchEnv("/scratch", "opencode-go/glm-5.3-flash")
	if !slices.Contains(env, "GHOST_OPENCODE_MODEL=opencode-go/glm-5.3-flash") {
		// The KEY only, never the value list: the child env is the developer's
		// environment plus the run's overrides, so a failing assertion here
		// would print every credential in the shell to the test log.
		t.Error("the run's model is not pinned for the child")
	}

	// No -model means Ghost's own default, so nothing is pinned: an inherited
	// pin would silently decide the arc's verdicts and contradict the report,
	// which attributes the run to the default.
	env = scratchEnv("/scratch", "")
	if slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "GHOST_OPENCODE_MODEL=")
	}) {
		t.Error("an inherited or invented model pin reached the child")
	}
}

// TestResolveModelNamesOneModelForTheWholeRun: an empty -model is not a pin.
// internal/ai's OpenCodeClient falls back to the RUNNER's own
// GHOST_OPENCODE_MODEL before its own default, and scratchEnv only rewrites the
// environment of the CHILD ghost processes — never the runner's. So a developer
// with that variable exported and no -model would get sessions run on one model,
// the arc's classification phases run on another, and a report whose `model:`
// line names a third. The model is resolved ONCE, before anything is built or
// spawned, so the sessions, the phases, the judge and the report all name the
// same one — and an inherited export cannot become a silent sixth participant.
func TestResolveModelNamesOneModelForTheWholeRun(t *testing.T) {
	t.Setenv("GHOST_OPENCODE_MODEL", "somebody-elses/model")

	if got := resolveModel("  opencode-go/glm-5.3-flash "); got != "opencode-go/glm-5.3-flash" {
		t.Errorf("resolveModel trimmed a named model to %q", got)
	}
	// Empty or whitespace means Ghost's own default, STATED rather than left to
	// an environment lookup: the default is a real model with a real name, and a
	// report that says "ghost default" while a stale export decided otherwise is
	// the false attribution this exists to prevent.
	for _, in := range []string{"", "   ", "\t"} {
		if got := resolveModel(in); got != ai.DefaultOpenCodeModel {
			t.Errorf("resolveModel(%q) = %q, want the stated default %q", in, got, ai.DefaultOpenCodeModel)
		}
	}
	// And the resolved value is what the child env carries, so the phases judge
	// by the same model the report names.
	if !slices.Contains(scratchEnv("/scratch", resolveModel("")), "GHOST_OPENCODE_MODEL="+ai.DefaultOpenCodeModel) {
		t.Error("the resolved default did not reach the child env")
	}
}

// TestSeedOpencodeAuthCopiesTheCredentialIntoTheScratchDataDir pins the file
// half of that mechanism: with HOME confined, the opencode child finds the
// credential where internal/ai looks for it — under the run's own
// XDG_DATA_HOME — and never under the developer's.
func TestSeedOpencodeAuthCopiesTheCredentialIntoTheScratchDataDir(t *testing.T) {
	src := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(src, []byte(`{"opencode":{"type":"api"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	if err := seedOpencodeAuth(scratch, src); err != nil {
		t.Fatalf("seedOpencodeAuth: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(scratch, "data", "opencode", "auth.json"))
	if err != nil {
		t.Fatalf("credential not seeded: %v", err)
	}
	if !strings.Contains(string(b), "opencode") {
		t.Fatalf("seeded credential is not the file that was handed in: %s", b)
	}
}

func TestSeedOpencodeAuthIsANoOpWithoutAPath(t *testing.T) {
	scratch := t.TempDir()
	if err := seedOpencodeAuth(scratch, ""); err != nil {
		t.Fatalf("seedOpencodeAuth(\"\"): %v", err)
	}
	if _, err := os.Stat(filepath.Join(scratch, "data", "opencode", "auth.json")); !os.IsNotExist(err) {
		t.Fatal("an empty path seeded something")
	}
}

func TestSeedOpencodeAuthFailsOnAMissingSource(t *testing.T) {
	scratch := t.TempDir()
	if err := seedOpencodeAuth(scratch, filepath.Join(scratch, "nope.json")); err == nil {
		t.Fatal("a missing credential file was accepted")
	}
}

func writeFakeOpencode(t *testing.T) {
	t.Helper()
	fakeDir := t.TempDir()
	fake := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo '1.18.32'; exit 0; fi\n" +
		"if [ -r \"$XDG_DATA_HOME/opencode/auth.json\" ]; then auth=$(cat \"$XDG_DATA_HOME/opencode/auth.json\"); else auth=MISSING; fi\n" +
		"printf '%s\\n' '{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\"'\"$auth\"'\"}}'\n"
	if err := os.WriteFile(filepath.Join(fakeDir, "opencode"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func setRunnerAuthHome(t *testing.T, content string) {
	t.Helper()
	home := t.TempDir()
	authDir := filepath.Join(home, ".local", "share", "opencode")
	if err := os.MkdirAll(authDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(authDir, "auth.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("OPENCODE_API_KEY", "")
}

// TestAgentWithAuthFileReadsSeededCredential pins the auth-file branch of
// agentEnv: when -opencode-auth-file is given the credential is seeded into
// the scratch tree and the agent must read it from there, not from the
// runner's own HOME/XDG_DATA_HOME. The process environment holds a decoy, so
// the answer proves the client was built from the scratch environment.
func TestAgentWithAuthFileReadsSeededCredential(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake binary requires a POSIX shell")
	}
	t.Setenv("GHOST_SCRATCH_DIR", t.TempDir())

	const seeded = "seeded-scratch-credential"
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "auth.json")
	if err := os.WriteFile(src, []byte(seeded), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	if err := seedOpencodeAuth(scratch, src); err != nil {
		t.Fatalf("seedOpencodeAuth: %v", err)
	}

	setRunnerAuthHome(t, "decoy-runner-credential")
	writeFakeOpencode(t)

	agent := newAgent("", agentEnv(src, scratchEnv(scratch, "")))
	ans, err := agent.Ask(context.Background(), "prompt")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if ans != seeded {
		t.Fatalf("auth the child could read = %q, want the seeded credential %q", ans, seeded)
	}
}

// TestAgentWithoutAFlagFallsBackToTheRunnerCredential pins the flagless
// half of agentEnv: with no -opencode-auth-file nothing is seeded into the
// scratch tree, so the agent's client keeps the runner's own environment
// and authenticates from the runner's opencode configuration — the
// fallback a local run always had. The process environment here holds the
// credential and the scratch data dir holds a decoy, so the answer proves
// which one the child read.
func TestAgentWithoutAFlagFallsBackToTheRunnerCredential(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake binary requires a POSIX shell")
	}
	t.Setenv("GHOST_SCRATCH_DIR", t.TempDir())

	const runner = "runner-home-credential"
	setRunnerAuthHome(t, runner)

	scratch := t.TempDir()
	if err := os.MkdirAll(filepath.Join(scratch, "data", "opencode"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "data", "opencode", "auth.json"), []byte("scratch-decoy"), 0o600); err != nil {
		t.Fatal(err)
	}

	writeFakeOpencode(t)

	agent := newAgent("", agentEnv("", scratchEnv(scratch, "")))
	ans, err := agent.Ask(context.Background(), "prompt")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if ans != runner {
		t.Fatalf("auth the child could read = %q, want the runner credential %q", ans, runner)
	}
}

// TestScratchLayoutLivesInsideTheScratchRoot: every directory a run writes is
// created under the one root it owns, so --keep hands back a tree and the
// default cleanup removes exactly what the run made.
func TestScratchLayoutLivesInsideTheScratchRoot(t *testing.T) {
	root := t.TempDir()
	dirs, err := makeScratchLayout(root)
	if err != nil {
		t.Fatalf("makeScratchLayout: %v", err)
	}
	for _, name := range []string{"data", "config", "home", "work"} {
		want := filepath.Join(root, name)
		if dirs[name] != want {
			t.Errorf("dirs[%q] = %q, want %q", name, dirs[name], want)
		}
		if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
			t.Errorf("%s was not created under the scratch root", want)
		}
	}
}

// TestScratchEnvForbidsTheDevelopersDataDir: the sandbox claim is that a resolve
// which escapes the scratch tree is REFUSED, and a development build only refuses
// a directory listed in GHOST_DEV_FORBID_DATA_DIR. The list is the data dir the
// caller's own environment resolves, read before HOME and XDG_DATA_HOME are
// replaced, and a listing the caller already had is kept.
func TestScratchEnvForbidsTheDevelopersDataDir(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/dev/data")
	t.Setenv("HOME", "/dev/home")
	t.Setenv("GHOST_DEV_FORBID_DATA_DIR", "/already/listed")
	var got string
	for _, kv := range scratchEnv("/scratch", "") {
		if v, ok := strings.CutPrefix(kv, "GHOST_DEV_FORBID_DATA_DIR="); ok {
			if got != "" {
				t.Fatal("the variable is set twice")
			}
			got = v
		}
	}
	want := "/already/listed" + string(os.PathListSeparator) + "/dev/data/ghost"
	if got != want {
		t.Fatalf("GHOST_DEV_FORBID_DATA_DIR = %q, want %q", got, want)
	}
	if strings.Contains(got, "/scratch") {
		t.Fatal("the scratch tree must not be forbidden")
	}
}

func TestForbiddenDataDirsFallsBackToHome(t *testing.T) {
	env := map[string]string{"HOME": "/dev/home"}
	want := "/dev/home/.local/share/ghost"
	got := forbiddenDataDirs(func(k string) string { return env[k] })
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// A listing already naming it is not repeated.
	env["GHOST_DEV_FORBID_DATA_DIR"] = want
	if got := forbiddenDataDirs(func(k string) string { return env[k] }); got != want {
		t.Fatalf("duplicate not collapsed: %q", got)
	}
}
