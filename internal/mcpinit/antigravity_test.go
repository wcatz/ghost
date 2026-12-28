package mcpinit

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

// antigravityFixture is a sandboxed home and data directory with a store that
// holds one project at projDir. Every path the hook reads (home, XDG data and
// config) points into t.TempDir, so nothing outside the test is touched.
type antigravityFixture struct {
	home, projDir, otherDir, dbPath string
}

func newAntigravityFixture(t *testing.T) antigravityFixture {
	t.Helper()
	home := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	setHome(t, home)
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GHOST_ROUTING_DEFAULT_PROJECT", "")

	projDir := filepath.Join(home, "git", "agyproj")
	otherDir := filepath.Join(home, "git", "unregistered")
	for _, d := range []string{projDir, otherDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ghostDir := filepath.Join(xdgData, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	insertProject(t, db, "agyproj", projDir, "agyproj")
	if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, source, importance)
		VALUES ('AGYMEM01', 'agyproj', 'gotcha', 'the agy project builds with make release', 'mcp', 0.9)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return antigravityFixture{home: home, projDir: projDir, otherDir: otherDir, dbPath: dbPath}
}

func runAntigravityHook(t *testing.T, event string, payload any) []byte {
	t.Helper()
	var in []byte
	switch p := payload.(type) {
	case string:
		in = []byte(p)
	default:
		var err error
		if in, err = json.Marshal(p); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	RunHostEvent(event, "antigravity", bytes.NewReader(in), &stdout, &stderr)
	return stdout.Bytes()
}

// decodeInjected decodes an Antigravity hook reply strictly: the only key it
// may carry is injectSteps, each step only systemMessage, and that only
// systemMessage, because Antigravity parses the reply as protobuf JSON and an
// unknown key fails the hook. It returns the injected texts.
func decodeInjected(t *testing.T, out []byte) []string {
	t.Helper()
	type sm struct {
		SystemMessage string `json:"systemMessage"`
	}
	type step struct {
		SystemMessage sm `json:"systemMessage"`
	}
	var reply struct {
		InjectSteps []step `json:"injectSteps"`
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil {
		t.Fatalf("reply is not the Antigravity hook output shape: %v\n%s", err, out)
	}
	if dec.More() {
		t.Fatalf("reply carries more than one JSON value:\n%s", out)
	}
	var texts []string
	for _, s := range reply.InjectSteps {
		texts = append(texts, s.SystemMessage.SystemMessage)
	}
	return texts
}

func assertEmptyObject(t *testing.T, out []byte) {
	t.Helper()
	if got := strings.TrimSpace(string(out)); got != "{}" {
		t.Fatalf("reply = %q, want exactly {}", got)
	}
}

func TestAntigravityReplyShape(t *testing.T) {
	texts := decodeInjected(t, antigravityReply(hostevent.EventSessionStart, "## Ghost context: p\n<b> & «x»\n"))
	want := "<ghost_session_context>\n## Ghost context: p\n<b> & «x»\n</ghost_session_context>"
	if len(texts) != 1 || texts[0] != want {
		t.Errorf("injected = %q, want [%q]", texts, want)
	}
	assertEmptyObject(t, antigravityReply(hostevent.EventSessionStart, "  \n"))
	assertEmptyObject(t, antigravityReply(hostevent.EventStop, "some text"))
	assertEmptyObject(t, antigravityReply(hostevent.EventSessionEnd, ""))
	assertEmptyObject(t, antigravityReply(hostevent.EventMessageSubmit, "anything"))
	assertEmptyObject(t, antigravityReply("", ""))
}

// TestAntigravityHookAlwaysPrintsOneJSONObject: every path, the fail-open ones
// included, leaves Antigravity a reply it can parse.
func TestAntigravityHookAlwaysPrintsOneJSONObject(t *testing.T) {
	newAntigravityFixture(t)
	for _, tc := range []struct {
		name, event string
		payload     string
	}{
		{"malformed json", "session-start", `{not json`},
		{"unknown argv event", "turn-end", `{"hookEventName":"SessionStart"}`},
		{"event disagrees with argv", "stop", `{"hookEventName":"SessionStart","conversationId":"c1"}`},
		{"post invocation", "stop", `{"hookEventName":"PostInvocation","conversationId":"c1"}`},
		{"pre invocation", "message-submit", `{"hookEventName":"PreInvocation","conversationId":"c1","lastUserInput":"hi"}`},
		{"stop", "stop", `{"hookEventName":"Stop","conversationId":"c1","fullyIdle":true}`},
		{"session end", "session-end", `{"hookEventName":"SessionEnd","conversationId":"c1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertEmptyObject(t, runAntigravityHook(t, tc.event, tc.payload))
		})
	}
}

func TestAntigravitySessionStartInjectsProjectContext(t *testing.T) {
	fx := newAntigravityFixture(t)
	out := runAntigravityHook(t, "session-start", map[string]any{
		"hookEventName":  "SessionStart",
		"conversationId": "conv-1",
		"cwd":            fx.projDir,
	})
	texts := decodeInjected(t, out)
	if len(texts) != 1 {
		t.Fatalf("want one injected step, got %d:\n%s", len(texts), out)
	}
	for _, want := range []string{"<ghost_session_context>\n", "## Ghost context: agyproj", "AGYMEM01", "\n</ghost_session_context>"} {
		if !strings.Contains(texts[0], want) {
			t.Errorf("injected context lacks %q:\n%s", want, texts[0])
		}
	}
}

// TestAntigravitySessionStartUsesWorkspacePaths: a desktop or voice session
// opens in the home directory with the real project in workspacePaths.
func TestAntigravitySessionStartUsesWorkspacePaths(t *testing.T) {
	fx := newAntigravityFixture(t)
	for _, tc := range []struct {
		name    string
		payload map[string]any
	}{
		{"home cwd", map[string]any{"hookEventName": "SessionStart", "conversationId": "c", "cwd": fx.home,
			"workspacePaths": []string{"", fx.otherDir, fx.projDir}}},
		{"no cwd", map[string]any{"hookEventName": "SessionStart", "conversationId": "c",
			"workspacePaths": []string{fx.otherDir, fx.projDir}}},
		{"unregistered cwd", map[string]any{"hookEventName": "SessionStart", "conversationId": "c", "cwd": fx.otherDir,
			"workspacePaths": []string{fx.projDir}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			texts := decodeInjected(t, runAntigravityHook(t, "session-start", tc.payload))
			if len(texts) != 1 || !strings.Contains(texts[0], "## Ghost context: agyproj") {
				t.Errorf("session did not resolve through workspacePaths:\n%q", texts)
			}
		})
	}
}

func TestAntigravitySubagentSessionStartInjectsNothing(t *testing.T) {
	fx := newAntigravityFixture(t)
	out := runAntigravityHook(t, "session-start", map[string]any{
		"hookEventName":      "SessionStart",
		"conversationId":     "child",
		"rootConversationId": "root",
		"cwd":                fx.projDir,
	})
	assertEmptyObject(t, out)
}

func TestAntigravityProjectDirIn(t *testing.T) {
	fx := newAntigravityFixture(t)
	db, err := memory.OpenReadDB(fx.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	store := sessionStore(db)
	for _, tc := range []struct {
		name, cwd  string
		workspaces []string
		want       string
	}{
		{"project cwd wins over workspaces", fx.projDir, []string{fx.otherDir}, fx.projDir},
		{"home falls to first matching workspace", fx.home, []string{fx.otherDir, fx.projDir}, fx.projDir},
		{"home workspace is skipped", fx.home, []string{fx.home}, fx.home},
		{"nothing matches keeps cwd", fx.otherDir, []string{fx.otherDir}, fx.otherDir},
		{"empty cwd takes the matching workspace", "", []string{fx.projDir}, fx.projDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := antigravityProjectDirIn(store, tc.cwd, tc.workspaces); got != tc.want {
				t.Errorf("antigravityProjectDirIn(%q, %q) = %q, want %q", tc.cwd, tc.workspaces, got, tc.want)
			}
		})
	}
	if got := antigravityProjectDir(fx.home, nil); got != fx.home {
		t.Errorf("no workspaces: got %q, want cwd unchanged", got)
	}
}

func TestMergeAntigravityMCPConfigPreservesEverythingElse(t *testing.T) {
	const bin = "/opt/ghost/bin/ghost"
	existing := []byte(`{
  "mcpServers": {
    "ghost": {"command": "/old/ghost", "args": ["serve"], "disabled": false, "disabledTools": ["ghost_project_delete"], "env": {"A": "1"}},
    "other": {"command": "other-mcp", "args": ["--x"]}
  },
  "extraTopLevel": {"keep": true}
}`)
	out, changed, err := mergeAntigravityMCPConfig(existing, bin)
	if err != nil || !changed {
		t.Fatalf("merge = changed %v, err %v", changed, err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("merged file is not JSON: %v\n%s", err, out)
	}
	want := map[string]any{
		"mcpServers": map[string]any{
			"ghost": map[string]any{"command": bin, "args": []any{"mcp"}, "disabled": false,
				"disabledTools": []any{"ghost_project_delete"}, "env": map[string]any{"A": "1"}},
			"other": map[string]any{"command": "other-mcp", "args": []any{"--x"}},
		},
		"extraTopLevel": map[string]any{"keep": true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merged =\n%s\nwant %v", out, want)
	}

	// Idempotent: the merged output is already current and is returned as is.
	again, changed, err := mergeAntigravityMCPConfig(out, bin)
	if err != nil || changed || !bytes.Equal(again, out) {
		t.Errorf("second merge changed=%v err=%v; want unchanged bytes", changed, err)
	}

	// Absent, empty and null-servers files get a fresh entry.
	for _, in := range []string{"", "  \n", `{"mcpServers": null}`, `{}`} {
		out, changed, err := mergeAntigravityMCPConfig([]byte(in), bin)
		if err != nil || !changed {
			t.Errorf("merge(%q) = changed %v, err %v", in, changed, err)
			continue
		}
		if present, current, _, err := antigravityGhostEntry(out, bin); !present || !current || err != nil {
			t.Errorf("merge(%q) left entry present=%v current=%v err=%v", in, present, current, err)
		}
	}

	// A file Ghost cannot read as the expected shape is refused, never rewritten.
	for _, in := range []string{`{not json`, `[]`, `null`, `{"mcpServers": []}`, `{"mcpServers": {"ghost": "x"}}`} {
		if _, _, err := mergeAntigravityMCPConfig([]byte(in), bin); err == nil {
			t.Errorf("merge(%q) accepted a malformed file", in)
		}
	}
}

// TestMergeAntigravityMCPConfigKeepsBytesAndOrder: the merge owns one entry.
// Another server's value keeps its own bytes (a shell `&&` or `<` is not
// re-escaped to \u0026 or \u003c), and keys keep the order the file had.
func TestMergeAntigravityMCPConfigKeepsBytesAndOrder(t *testing.T) {
	const bin = "/opt/ghost/bin/ghost"
	other := `{"command":"sh","args":["-c","a && b < c"]}`
	existing := []byte(`{"zeta":1,"mcpServers":{"zz-other":` + other + `,"ghost":{"disabledTools":["x"],"command":"/old"}},"alpha":true}`)
	out, changed, err := mergeAntigravityMCPConfig(existing, bin)
	if err != nil || !changed {
		t.Fatalf("merge = changed %v, err %v", changed, err)
	}
	s := string(out)
	if !strings.Contains(s, other) {
		t.Errorf("another server's bytes were rewritten:\n%s", s)
	}
	if strings.Contains(s, `\u0026`) || strings.Contains(s, `\u003c`) {
		t.Errorf("the merge HTML-escaped the file:\n%s", s)
	}
	inOrder := func(keys ...string) {
		t.Helper()
		// Each key is looked for after the previous one, so a key name that
		// also occurs earlier (zz-other's own "command") cannot satisfy it.
		from := 0
		for _, k := range keys {
			i := strings.Index(s[from:], `"`+k+`"`)
			if i < 0 {
				t.Errorf("key %q missing or out of order in:\n%s", k, s)
				return
			}
			from += i + 1
		}
	}
	inOrder("zeta", "mcpServers", "zz-other", "ghost", "disabledTools", "command", "args", "alpha")
}

func TestInstallAntigravityMCP(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	const bin = "/opt/ghost/bin/ghost"
	path := filepath.Join(home, ".gemini", "config", "mcp_config.json")

	var w bytes.Buffer
	if changed, err := installAntigravityMCP(&w, bin, true); err != nil || !changed {
		t.Fatalf("dry run = changed %v, err %v", changed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote %s", path)
	}
	if hint := antigravityWiringHint(bin); hint != "" {
		t.Errorf("no config file: wiring hint = %q, want none", hint)
	}

	writeFile(t, path, `{"mcpServers":{"other":{"command":"x"}}}`)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if hint := antigravityWiringHint(bin); !strings.Contains(hint, "ghost mcp init --client antigravity") {
		t.Errorf("missing entry: wiring hint = %q", hint)
	}
	if changed, err := installAntigravityMCP(&w, bin, false); err != nil || !changed {
		t.Fatalf("install = changed %v, err %v", changed, err)
	}
	assertFileMode(t, path, 0o640) // the file's own mode is kept
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if present, current, _, err := antigravityGhostEntry(data, bin); !present || !current || err != nil {
		t.Errorf("after install: present=%v current=%v err=%v\n%s", present, current, err, data)
	}
	if !strings.Contains(string(data), `"other"`) {
		t.Errorf("install dropped another server:\n%s", data)
	}
	if hint := antigravityWiringHint(bin); hint != "" {
		t.Errorf("current entry: wiring hint = %q, want none", hint)
	}

	before, _ := os.ReadFile(path)
	w.Reset()
	if changed, err := installAntigravityMCP(&w, bin, false); err != nil || changed {
		t.Fatalf("re-run = changed %v, err %v", changed, err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("re-running init on a current entry rewrote the file")
	}
	if !strings.Contains(w.String(), "already registered") {
		t.Errorf("re-run output = %q", w.String())
	}

	writeFile(t, path, `{broken`)
	if _, err := installAntigravityMCP(&w, bin, false); err == nil {
		t.Error("a malformed config was accepted")
	}
	if got, _ := os.ReadFile(path); string(got) != `{broken` {
		t.Errorf("a refused config was rewritten: %q", got)
	}
}

func TestStatusAntigravityReportsEntry(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir()) // status reads the working directory's own hooks.json
	var w bytes.Buffer
	healthy, err := StatusAntigravity(&w)
	if err != nil {
		t.Fatal(err)
	}
	if healthy {
		t.Errorf("status is healthy with no Antigravity config:\n%s", w.String())
	}
	if !strings.Contains(w.String(), "Antigravity MCP config not found") {
		t.Errorf("status does not report the missing config:\n%s", w.String())
	}
}

// TestAntigravityGhostHooks: status reports which lifecycle events an
// Antigravity hooks.json runs ghost for, reading the global file and the root
// hooks.json of each enabled plugin only, and skipping a hook set to
// "enabled": false.
func TestAntigravityGhostHooks(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".gemini", "config")
	writeFile(t, filepath.Join(cfgDir, "config.json"), `{"plugins":{"on":{"enabled":true},"off":{"enabled":false}}}`)
	writeFile(t, filepath.Join(cfgDir, "plugins", "on", "plugin.json"), `{"name":"on"}`)
	writeFile(t, filepath.Join(cfgDir, "plugins", "on", "hooks.json"),
		`{"ghost-start":{"SessionStart":[{"type":"command","command":"ghost hook session-start --source antigravity"}]},`+
			`"ghost-stop":{"enabled":false,"Stop":[{"command":"ghost hook stop --source antigravity"}]}}`)
	writeFile(t, filepath.Join(cfgDir, "plugins", "off", "plugin.json"), `{"name":"off"}`)
	writeFile(t, filepath.Join(cfgDir, "plugins", "off", "hooks.json"), `{"g":{"Stop":[{"command":"ghost hook stop --source antigravity"}]}}`)
	writeFile(t, filepath.Join(cfgDir, "plugins", "on", "hooks", "hooks.json"), `{"g":{"Stop":[{"command":"ghost hook stop --source antigravity"}]}}`)

	got := antigravityGhostHooks(home, "")
	want := map[string]string{"SessionStart": filepath.Join(cfgDir, "plugins", "on", "hooks.json")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hooks = %v, want %v", got, want)
	}

	writeFile(t, filepath.Join(cfgDir, "hooks.json"), `{"g":{"Stop":[{"matcher":"","hooks":[{"command":"/opt/bin/ghost hook stop --source antigravity"}]}]}}`)
	if got := antigravityGhostHooks(home, ""); got["Stop"] != filepath.Join(cfgDir, "hooks.json") {
		t.Errorf("global Stop hook not found: %v", got)
	}

	setHome(t, home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	var w bytes.Buffer
	reportAntigravityHooks(&w)
	for _, line := range []string{"✓ SessionStart hook runs ghost", "✓ Stop hook runs ghost"} {
		if !strings.Contains(w.String(), line) {
			t.Errorf("status lacks %q:\n%s", line, w.String())
		}
	}
	if err := os.Remove(filepath.Join(cfgDir, "hooks.json")); err != nil {
		t.Fatal(err)
	}
	w.Reset()
	reportAntigravityHooks(&w)
	if !strings.Contains(w.String(), "! no Stop hook runs ghost (MCP only)") {
		t.Errorf("status does not report the missing Stop hook:\n%s", w.String())
	}
}

// TestStatusAntigravityFindsWorkspaceHooks: hooks wired only in the workspace's
// .agents/hooks.json are reported, from the repository root and from a
// directory below it, and a file above the repository root is not read.
func TestStatusAntigravityFindsWorkspaceHooks(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const hooks = `{"ghost":{"SessionStart":[{"type":"command","command":"ghost hook session-start --source antigravity"}],` +
		`"Stop":[{"type":"command","command":"ghost hook stop --source antigravity"}]}}`
	above := t.TempDir()
	repo := filepath.Join(above, "repo")
	sub := filepath.Join(repo, "sub")
	for _, d := range []string{filepath.Join(repo, ".git"), sub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(t, filepath.Join(above, ".agents", "hooks.json"), hooks)
	if got := antigravityGhostHooks(home, sub); len(got) != 0 {
		t.Errorf("a hooks.json above the repository root was read: %v", got)
	}

	path := filepath.Join(repo, ".agents", "hooks.json")
	writeFile(t, path, hooks)
	want := map[string]string{"SessionStart": path, "Stop": path}
	for _, cwd := range []string{repo, sub} {
		if got := antigravityGhostHooks(home, cwd); !reflect.DeepEqual(got, want) {
			t.Errorf("hooks from %s = %v, want %v", cwd, got, want)
		}
		t.Chdir(cwd)
		var w bytes.Buffer
		if _, err := StatusAntigravity(&w); err != nil {
			t.Fatal(err)
		}
		for _, line := range []string{"✓ SessionStart hook runs ghost: ", "✓ Stop hook runs ghost: "} {
			if !strings.Contains(w.String(), line) {
				t.Errorf("status from %s lacks %q:\n%s", cwd, line, w.String())
			}
		}
		if strings.Contains(w.String(), "hook runs ghost (MCP only)") {
			t.Errorf("status from %s reports a wired hook as missing:\n%s", cwd, w.String())
		}
	}
	// Outside a repository only the working directory's own file is read.
	bare := t.TempDir()
	writeFile(t, filepath.Join(bare, ".agents", "hooks.json"), hooks)
	if got := antigravityGhostHooks(home, bare); len(got) != 2 {
		t.Errorf("hooks in a workspace with no repository = %v, want both events", got)
	}
}

// TestAntigravityGhostEntryJudgesTheFileItRuns: a registration is current when
// its command resolves to this ghost binary, however it is spelled, and init
// leaves such an entry byte for byte alone. Any other program is drift, one
// named ghost included.
func TestAntigravityGhostEntryJudgesTheFileItRuns(t *testing.T) {
	binDir, otherDir := t.TempDir(), t.TempDir()
	bin := writeStub(t, binDir, "ghost")
	sibling := writeStub(t, otherDir, "ghost")
	other := writeStub(t, otherDir, "not-it")
	t.Setenv("PATH", binDir)

	type entryCase struct {
		name, command, ghostBin string
		args                    []string
		want                    bool
	}
	mcp := []string{"mcp"}
	cases := []entryCase{
		{"the absolute path", bin, bin, mcp, true},
		{"ghost on PATH", "ghost", bin, mcp, true},
		{"ghost on PATH with the wrong arguments", "ghost", bin, []string{"serve"}, false},
		{"a different binary", other, bin, mcp, false},
		{"a different binary named ghost", sibling, bin, mcp, false},
		{"a command that is not there", filepath.Join(otherDir, "gone", "ghost"), bin, mcp, false},
		{"no command", "", bin, mcp, false},
		{"no ghost binary, a command named ghost", sibling, "", mcp, true},
		{"no ghost binary, another command", other, "", mcp, false},
		{"no ghost binary and no command", "", "", mcp, false},
	}
	link := stubPath(otherDir, "ghost-link")
	if err := os.Symlink(bin, link); err != nil {
		t.Logf("symlink case not run: %v", err)
	} else {
		cases = append(cases, entryCase{"a symlink onto the binary", link, bin, mcp, true})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
				"ghost": map[string]any{"command": tc.command, "args": tc.args}}})
			if err != nil {
				t.Fatal(err)
			}
			present, current, _, err := antigravityGhostEntry(data, tc.ghostBin)
			if err != nil || !present || current != tc.want {
				t.Fatalf("entry = present %v, current %v, err %v; want current %v", present, current, err, tc.want)
			}
			if tc.ghostBin == "" {
				return // init refuses to run without a ghost binary
			}
			out, changed, err := mergeAntigravityMCPConfig(data, tc.ghostBin)
			if err != nil || changed == tc.want {
				t.Fatalf("merge = changed %v, err %v; want changed %v", changed, err, !tc.want)
			}
			if tc.want && !bytes.Equal(out, data) {
				t.Errorf("a current entry was rewritten:\n%s", out)
			}
		})
	}
}

// alwaysOnRule is sampleInstructions as an Antigravity rule file that is
// loaded unconditionally.
const alwaysOnRule = "---\ntrigger: always_on\n---\n" + sampleInstructions

// coveredRule is a memory restating a rule in sampleInstructions.
const coveredRule = "NEVER add Co-Authored-By or any AI attribution to commit messages. All commits belong to the user."

// agyCovers reports whether the Antigravity rule texts for cwd cover
// coveredRule.
func agyCovers(cwd, home string) bool {
	var blocks []map[string]bool
	for _, text := range antigravityInstructionTexts(cwd, home) {
		blocks = append(blocks, instructionBlocks(text)...)
	}
	return coveredByInstructions(coveredRule, blocks)
}

// TestAntigravityInstructionTexts: Ghost withholds a row only over text
// Antigravity certainly inlined, so each case where the guide leaves that in
// doubt covers nothing. Every "covered" case is the control for the
// "not covered" ones beside it: the same rule text, one fact changed.
func TestAntigravityInstructionTexts(t *testing.T) {
	type layout func(t *testing.T, home, cwd string)
	cfg := func(home string) string { return filepath.Join(home, ".gemini", "config") }
	plugin := func(t *testing.T, home, name, manifest, rule string) {
		t.Helper()
		dir := filepath.Join(cfg(home), "plugins", name)
		if manifest != "" {
			writeFile(t, filepath.Join(dir, "plugin.json"), manifest)
		}
		writeFile(t, filepath.Join(dir, "rules", "r.md"), rule)
	}
	for _, tc := range []struct {
		name    string
		setup   layout
		covered bool
	}{
		{"always_on global rule", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
		}, true},
		{"model_decision global rule", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), "---\ntrigger: model_decision\ndescription: git\n---\n"+sampleInstructions)
		}, false},
		{"global rule with no frontmatter", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), sampleInstructions)
		}, false},
		{"global ~/.gemini/GEMINI.md", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(home, ".gemini", "GEMINI.md"), sampleInstructions)
		}, true},
		{"global ~/.gemini/AGENTS.md", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(home, ".gemini", "AGENTS.md"), sampleInstructions)
		}, true},
		{"global ~/.gemini/config/AGENTS.md", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "AGENTS.md"), sampleInstructions)
		}, true},
		{"a global GEMINI.md spends the budget", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
			writeFile(t, filepath.Join(home, ".gemini", "GEMINI.md"), strings.Repeat("filler line\n", antigravityRulesBudgetBytes/12+1))
		}, false},
		{"a global AGENTS.md past the read ceiling", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
			writeFile(t, filepath.Join(home, ".gemini", "AGENTS.md"), strings.Repeat("x", maxHostConfigFileBytes+1))
		}, false},
		{"plugin under a config.json past the read ceiling", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "config.json"), `{"plugins":{"kit":{"enabled":true}}}`+strings.Repeat(" ", maxHostConfigFileBytes))
			plugin(t, home, "kit", `{"name":"kit"}`, alwaysOnRule)
		}, false},
		{"an unreadable manifest is not answered for by another spelling", func(t *testing.T, home, _ string) {
			plugin(t, home, "kit", `{"disabled":true}`+strings.Repeat(" ", maxHostConfigFileBytes), alwaysOnRule)
			writeFile(t, filepath.Join(cfg(home), "plugins", "kit", ".antigravity-plugin", "plugin.json"), `{"name":"kit"}`)
		}, false},
		{"plugin enabled in config.json", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "config.json"), `{"plugins":{"kit":{"enabled":true}}}`)
			plugin(t, home, "kit", `{"name":"kit","disabled":true}`, alwaysOnRule)
		}, true},
		{"plugin disabled in config.json", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "config.json"), `{"plugins":{"kit":{"enabled":false}}}`)
			plugin(t, home, "kit", `{"name":"kit"}`, alwaysOnRule)
		}, false},
		{"plugin with no entry, enabled by default", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "config.json"), `{"plugins":{}}`)
			plugin(t, home, "kit", `{"name":"kit"}`, alwaysOnRule)
		}, true},
		{"plugin with no entry that ships disabled", func(t *testing.T, home, _ string) {
			plugin(t, home, "kit", `{"name":"kit","disabled":true}`, alwaysOnRule)
		}, false},
		{"plugin under an unparseable config.json", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "config.json"), `{"plugins":`)
			plugin(t, home, "kit", `{"name":"kit"}`, alwaysOnRule)
		}, false},
		{"plugin with no manifest", func(t *testing.T, home, _ string) {
			plugin(t, home, "kit", "", alwaysOnRule)
		}, false},
		{"plugin model_decision rule", func(t *testing.T, home, _ string) {
			plugin(t, home, "kit", `{"name":"kit"}`, "---\ntrigger: model_decision\n---\n"+sampleInstructions)
		}, false},
		{"always_on rule set over the budget", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
			writeFile(t, filepath.Join(cfg(home), "rules", "big.md"), "---\ntrigger: always_on\n---\n"+strings.Repeat("filler line\n", antigravityRulesBudgetBytes/12+1))
		}, false},
		{"a rule with no trigger still spends the budget", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
			writeFile(t, filepath.Join(cfg(home), "rules", "big.md"), strings.Repeat("filler line\n", antigravityRulesBudgetBytes/12+1))
		}, false},
		{"a model_decision rule spends no budget", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
			writeFile(t, filepath.Join(cfg(home), "rules", "big.md"), "---\ntrigger: model_decision\n---\n"+strings.Repeat("filler line\n", antigravityRulesBudgetBytes/12+1))
		}, true},
		{"an include Ghost cannot size", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule+"\n@[style](docs/style.md)\n")
		}, false},
		{"plugins.json declares rules Ghost does not follow", func(t *testing.T, home, _ string) {
			writeFile(t, filepath.Join(cfg(home), "rules", "git.md"), alwaysOnRule)
			writeFile(t, filepath.Join(cfg(home), "plugins.json"), `{"entries":[{"path":"~/shared"}]}`)
		}, false},
		{"AGENTS.md in cwd", func(t *testing.T, _, cwd string) {
			writeFile(t, filepath.Join(cwd, "AGENTS.md"), sampleInstructions)
		}, true},
		{"GEMINI.md at the repository root above cwd", func(t *testing.T, _, cwd string) {
			root := filepath.Dir(cwd)
			if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(root, "GEMINI.md"), sampleInstructions)
		}, true},
		{"GEMINI.md above cwd with no repository", func(t *testing.T, _, cwd string) {
			writeFile(t, filepath.Join(filepath.Dir(cwd), "GEMINI.md"), sampleInstructions)
		}, false},
		{"GEMINI.md above the repository root", func(t *testing.T, _, cwd string) {
			if err := os.MkdirAll(filepath.Join(cwd, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(filepath.Dir(cwd), "GEMINI.md"), sampleInstructions)
		}, false},
		{"always_on .agents rule in cwd", func(t *testing.T, _, cwd string) {
			writeFile(t, filepath.Join(cwd, ".agents", "rules", "git.md"), alwaysOnRule)
		}, true},
		{"always_on .agent rule is not a named rule location", func(t *testing.T, _, cwd string) {
			writeFile(t, filepath.Join(cwd, ".agent", "rules", "git.md"), alwaysOnRule)
		}, false},
		{"glob .agents rule", func(t *testing.T, _, cwd string) {
			writeFile(t, filepath.Join(cwd, ".agents", "rules", "git.md"), "---\ntrigger: glob\nglobs: \"*.go\"\n---\n"+sampleInstructions)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "home")
			cwd := filepath.Join(root, "work", "repo", "sub")
			if err := os.MkdirAll(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, home, cwd)
			if got := agyCovers(cwd, home); got != tc.covered {
				t.Errorf("covered = %v, want %v; texts = %q", got, tc.covered, antigravityInstructionTexts(cwd, home))
			}
		})
	}
}

// TestAntigravityGlobalInstructionFileCountsOnce: a session working inside
// ~/.gemini reaches the global GEMINI.md on its walk as well, and a symlinked
// AGENTS.md is the same file again. Antigravity applies a rule file once per
// resolved path, so a file over half the budget must not be counted twice and
// put the set over it.
func TestAntigravityGlobalInstructionFileCountsOnce(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".gemini", "GEMINI.md")
	writeFile(t, path, sampleInstructions+"\n"+strings.Repeat("filler line\n", antigravityRulesBudgetBytes*6/10/12))
	cwd := filepath.Join(home, ".gemini", "scratch", "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if !agyCovers(cwd, home) {
		t.Error("the global GEMINI.md was counted twice for a cwd inside ~/.gemini")
	}
	if err := os.Symlink(path, filepath.Join(home, ".gemini", "AGENTS.md")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if !agyCovers(cwd, home) {
		t.Error("a symlink to the global GEMINI.md was counted as a second file")
	}
}

// TestAntigravityInstructionTextsEmptyCWD: with no cwd only the global files
// are read; a workspace file is not.
func TestAntigravityInstructionTextsEmptyCWD(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".gemini", "config", "rules", "git.md"), alwaysOnRule)
	if !agyCovers("", home) {
		t.Error("the global always_on rule does not cover with an empty cwd")
	}
	if got := hostInstructionFiles(hostevent.SourceAntigravity, home, home); len(got) != 0 {
		t.Errorf("hostInstructionFiles lists %v for antigravity; its texts come from antigravityInstructionTexts", got)
	}
}

// TestTruncateAntigravityRule: the 24,000-byte per-file cap cuts on a line
// boundary. A line that ends exactly at the cap is kept, one that crosses it
// is dropped, and a first line longer than the cap leaves nothing Ghost can
// trust.
func TestTruncateAntigravityRule(t *testing.T) {
	line := func(n int) string { return strings.Repeat("a", n-1) + "\n" }
	for _, tc := range []struct {
		name string
		data string
		want string
		ok   bool
	}{
		{"exactly the cap", line(antigravityRuleFileCap), line(antigravityRuleFileCap), true},
		{"a line ends at the cap", line(antigravityRuleFileCap-10) + line(10) + "tail", line(antigravityRuleFileCap-10) + line(10), true},
		{"a line crosses the cap", line(antigravityRuleFileCap-10) + line(20), line(antigravityRuleFileCap - 10), true},
		{"no newline before the cap", strings.Repeat("a", antigravityRuleFileCap+5), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := truncateAntigravityRule([]byte(tc.data))
			if ok != tc.ok || got != tc.want {
				t.Errorf("truncate = (%d bytes, %v), want (%d bytes, %v)", len(got), ok, len(tc.want), tc.ok)
			}
		})
	}
	// Through the file reader: a file past the cap is read only to the cap.
	path := filepath.Join(t.TempDir(), "big.md")
	writeFile(t, path, line(antigravityRuleFileCap-10)+"## past the cap\n"+strings.Repeat("x", 4096))
	got, ok := readAntigravityRule(path)
	if !ok || got != line(antigravityRuleFileCap-10) {
		t.Errorf("readAntigravityRule = (%d bytes, %v), want the first line only", len(got), ok)
	}
}

func TestRuleFrontmatter(t *testing.T) {
	for _, tc := range []struct{ in, trigger, body string }{
		{"---\ntrigger: always_on\n---\nbody\n", "always_on", "body\n"},
		{"---\r\ntrigger: \"Always_On\"\r\n---\r\nbody", "always_on", "body"},
		{"---\ndescription: x\n---\nbody", "", "body"},
		{"---\ntrigger: always_on\nbody with no close", "", "---\ntrigger: always_on\nbody with no close"},
		{"body\n---\ntrigger: always_on\n---\n", "", "body\n---\ntrigger: always_on\n---\n"},
	} {
		trigger, body := ruleFrontmatter(tc.in)
		if trigger != tc.trigger || body != tc.body {
			t.Errorf("ruleFrontmatter(%q) = (%q, %q), want (%q, %q)", tc.in, trigger, body, tc.trigger, tc.body)
		}
	}
}

// addGlobalRule stores coveredRule as a pinned global row, GEMCOVR1.
func addGlobalRule(t *testing.T, fx antigravityFixture) {
	t.Helper()
	db, err := memory.OpenDB(fx.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	if _, err := db.Exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, importance, source, pinned) VALUES ('GEMCOVR1', '_global', 'preference', ?, 1.0, 'mcp', 1)`, coveredRule); err != nil {
		t.Fatal(err)
	}
}

// TestRenderSessionContextForAntigravityWithholdsGlobalRules: a memory that
// restates a rule in a file Antigravity loads in every session (an always_on
// rule in ~/.gemini/config/rules, or the global GEMINI.md or AGENTS.md) is left
// out of an Antigravity block for a project outside ~/.gemini, and kept without
// a source. With none of those files it is kept.
func TestRenderSessionContextForAntigravityWithholdsGlobalRules(t *testing.T) {
	for _, tc := range []struct{ name, file, body string }{
		{"no global file", "", ""},
		{"config/rules always_on", filepath.Join("config", "rules", "git.md"), alwaysOnRule},
		{"GEMINI.md", "GEMINI.md", sampleInstructions},
		{"AGENTS.md", "AGENTS.md", sampleInstructions},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newAntigravityFixture(t)
			addGlobalRule(t, fx)
			if tc.file != "" {
				writeFile(t, filepath.Join(fx.home, ".gemini", tc.file), tc.body)
			}
			if plain := RenderSessionContext(fx.projDir); !strings.Contains(plain, "GEMCOVR1") {
				t.Fatalf("without a source the rule must stay:\n%s", plain)
			}
			withheld := !strings.Contains(RenderSessionContextFor(fx.projDir, hostevent.SourceAntigravity), "GEMCOVR1")
			if want := tc.file != ""; withheld != want {
				t.Errorf("withheld = %v, want %v", withheld, want)
			}
		})
	}
}

// TestAntigravitySessionStartReadsRulesFromAgentCWD: the project may come from
// a workspace path, but the rule files Antigravity loaded were found from its
// own cwd. A session started in home with the project as a workspace keeps a
// row the project's AGENTS.md restates; one started in the project withholds
// it. An empty cwd reads no workspace file, not even from the hook process's
// own working directory (the folder holding hooks.json).
func TestAntigravitySessionStartReadsRulesFromAgentCWD(t *testing.T) {
	fx := newAntigravityFixture(t)
	addGlobalRule(t, fx)
	writeFile(t, filepath.Join(fx.projDir, "AGENTS.md"), sampleInstructions)
	hookDir := t.TempDir()
	writeFile(t, filepath.Join(hookDir, "AGENTS.md"), sampleInstructions)
	t.Chdir(hookDir)

	for _, tc := range []struct {
		name     string
		payload  map[string]any
		project  bool
		withheld bool
	}{
		{"cwd is the project", map[string]any{"hookEventName": "SessionStart", "conversationId": "c", "cwd": fx.projDir}, true, true},
		{"cwd is home, project from workspace", map[string]any{"hookEventName": "SessionStart", "conversationId": "c", "cwd": fx.home,
			"workspacePaths": []string{fx.projDir}}, true, false},
		{"no cwd, project from workspace", map[string]any{"hookEventName": "SessionStart", "conversationId": "c",
			"workspacePaths": []string{fx.projDir}}, true, false},
		{"no cwd and no workspace", map[string]any{"hookEventName": "SessionStart", "conversationId": "c"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			texts := decodeInjected(t, runAntigravityHook(t, "session-start", tc.payload))
			if len(texts) != 1 {
				t.Fatalf("want one injected step, got %q", texts)
			}
			if got := strings.Contains(texts[0], "## Ghost context: agyproj"); got != tc.project {
				t.Fatalf("resolved to the project = %v, want %v:\n%s", got, tc.project, texts[0])
			}
			if got := !strings.Contains(texts[0], "GEMCOVR1"); got != tc.withheld {
				t.Errorf("withheld = %v, want %v:\n%s", got, tc.withheld, texts[0])
			}
		})
	}
}

func insertTask(t *testing.T, db *sql.DB, id, project, status string, priority int, title, updated string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO tasks (id, project_id, title, status, priority, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, project, title, status, priority, updated); err != nil {
		t.Fatalf("insert task %s: %v", id, err)
	}
}

// TestNoProjectBlockListsOpenTasksAcrossProjects: a session that resolves to
// no project (home, default_project unset) still sees the work in flight,
// ordered active, blocked, pending, then by priority and recency, at most 15.
func TestNoProjectBlockListsOpenTasksAcrossProjects(t *testing.T) {
	fx := newAntigravityFixture(t)
	db, err := memory.OpenDB(fx.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	insertProject(t, db, "second", filepath.Join(fx.home, "git", "second"), "second")
	insertTask(t, db, "TPEND001", "second", "pending", 0, "pending top priority", "2026-01-05 00:00:00")
	insertTask(t, db, "TBLOCK01", "agyproj", "blocked", 1, "blocked work", "2026-01-01 00:00:00")
	insertTask(t, db, "TACTP2OL", "second", "active", 2, "active p2 older", "2026-01-01 00:00:00")
	insertTask(t, db, "TACTP2NW", "agyproj", "active", 2, "active p2 newer", "2026-01-03 00:00:00")
	insertTask(t, db, "TACTP1XX", "second", "active", 1, "active p1", "2026-01-01 00:00:00")
	insertTask(t, db, "TDONE001", "agyproj", "done", 0, "finished work", "2026-01-09 00:00:00")
	_ = db.Close()

	block := RenderSessionContext(fx.home)
	if !strings.Contains(block, "no project matched this directory") {
		t.Fatalf("home did not render the no-project block:\n%s", block)
	}
	if !strings.Contains(block, "### Open Tasks (All Projects)") {
		t.Fatalf("no cross-project task section:\n%s", block)
	}
	if !strings.Contains(block, "- [second] `TACTP1XX` «active p1» (active, P1)") {
		t.Errorf("task line format wrong:\n%s", block)
	}
	if strings.Contains(block, "TDONE001") {
		t.Errorf("a done task is listed:\n%s", block)
	}
	order := []string{"TACTP1XX", "TACTP2NW", "TACTP2OL", "TBLOCK01", "TPEND001"}
	last := -1
	for _, id := range order {
		i := strings.Index(block, id)
		if i < 0 {
			t.Fatalf("task %s missing:\n%s", id, block)
		}
		if i < last {
			t.Errorf("task %s is out of order:\n%s", id, block)
		}
		last = i
	}

	// A resolved project keeps its own open-task section, not every project's.
	if proj := RenderSessionContext(fx.projDir); strings.Contains(proj, "All Projects") {
		t.Errorf("a project block lists every project's tasks:\n%s", proj)
	}
}

func TestCrossProjectOpenTasksIsBoundedAndGuardsProjectNames(t *testing.T) {
	db, _ := openFileTestDB(t)
	const tokenName = "ghp_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"
	insertProject(t, db, "plain", "/srv/plain", "plain")
	insertProject(t, db, "tok", "/srv/tok", tokenName)
	for i := 0; i < crossProjectTasksCap+5; i++ {
		insertTask(t, db, fmt.Sprintf("TASK%04d", i), "plain", "pending", 2, fmt.Sprintf("task %d", i), "2026-01-01 00:00:00")
	}
	insertTask(t, db, "TOKTASK1", "tok", "active", 0, "token project task", "2026-01-01 00:00:00")

	tasks := crossProjectOpenTasks(db)
	if len(tasks) != crossProjectTasksCap {
		t.Fatalf("got %d tasks, want the cap %d", len(tasks), crossProjectTasksCap)
	}
	block := formatSessionContext("", "", nil, nil, "", tasks, nil, 0, nil, sessionTally{}, "")
	if strings.Contains(block, tokenName) {
		t.Errorf("a credential-shaped project name was printed:\n%s", block)
	}
	if !strings.Contains(block, "`TOKTASK1`") {
		t.Errorf("the token project's task line is missing:\n%s", block)
	}
	if n := strings.Count(block, "\n- ["); n != crossProjectTasksCap {
		t.Errorf("block lists %d task lines, want %d", n, crossProjectTasksCap)
	}
}

// TestAntigravityStopSpawnsUnlessContinuationActive: a Stop that follows a
// Stop hook's "continue" (continuationActive) repeats a turn whose first Stop
// already ran the lifecycle, and a subagent's never ends the session. A Stop
// with a background task still running (fullyIdle false) does end the turn:
// Antigravity has no SessionEnd, so waiting for fullyIdle would leave a
// session with a long-running task without a lifecycle run for its whole
// life. Each case gets its own store, so one spawn's cooldown cannot hide
// another's.
func TestAntigravityStopSpawnsUnlessContinuationActive(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload func(fx antigravityFixture) map[string]any
		spawns  int
	}{
		{"continuation active", func(fx antigravityFixture) map[string]any {
			return map[string]any{"hookEventName": "Stop", "conversationId": "c", "cwd": fx.projDir, "continuationActive": true}
		}, 0},
		{"subagent", func(fx antigravityFixture) map[string]any {
			return map[string]any{"hookEventName": "Stop", "conversationId": "c", "rootConversationId": "r", "cwd": fx.projDir, "fullyIdle": true}
		}, 0},
		{"background task still running", func(fx antigravityFixture) map[string]any {
			return map[string]any{"hookEventName": "Stop", "conversationId": "c", "cwd": fx.projDir, "fullyIdle": false}
		}, 1},
		{"idle stop from home via workspace", func(fx antigravityFixture) map[string]any {
			return map[string]any{"conversationId": "c", "cwd": fx.home, "workspacePaths": []string{fx.projDir}, "fullyIdle": true}
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newAntigravityFixture(t)
			// Resolve on as well as reflect, so the spawn does not wait on a CLI
			// harness being installed where the test runs.
			t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "true")
			t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
			seen := captureLifecycleChild(t)
			assertEmptyObject(t, runAntigravityHook(t, "stop", tc.payload(fx)))
			if len(*seen) != tc.spawns {
				t.Fatalf("lifecycle spawned %d times, want %d: %q", len(*seen), tc.spawns, *seen)
			}
			if tc.spawns == 1 {
				args := strings.Join((*seen)[0], " ")
				if !strings.Contains(args, "--project agyproj") || !strings.Contains(args, "--source antigravity") {
					t.Errorf("spawn argv = %q, want the project and the antigravity source", args)
				}
			}
		})
	}
}

// TestAntigravityPerStepEventsSkipProjectLookup: PreInvocation, PreToolUse and
// PostToolUse fire on every model call and tool step, and a Stop with
// continuationActive repeats one already handled; none of them may open the
// store for the workspace lookup. The session start is the control.
func TestAntigravityPerStepEventsSkipProjectLookup(t *testing.T) {
	fx := newAntigravityFixture(t)
	calls := 0
	real := antigravityProjectDirFunc
	t.Cleanup(func() { antigravityProjectDirFunc = real })
	antigravityProjectDirFunc = func(cwd string, ws []string) string {
		calls++
		return real(cwd, ws)
	}
	seen := captureLifecycleChild(t)
	ws := []string{fx.projDir}
	for _, tc := range []struct{ event, payload string }{
		{"message-submit", fmt.Sprintf(`{"hookEventName":"PreInvocation","conversationId":"c","cwd":%q,"workspacePaths":%q,"invocationNum":0}`, fx.home, ws)},
		{"pre-tool-use", fmt.Sprintf(`{"hookEventName":"PreToolUse","conversationId":"c","cwd":%q,"workspacePaths":%q,"toolCall":{"name":"run_command"}}`, fx.home, ws)},
		{"edit", fmt.Sprintf(`{"hookEventName":"PostToolUse","conversationId":"c","cwd":%q,"workspacePaths":%q,"toolCall":{"name":"run_command"}}`, fx.home, ws)},
		{"stop", fmt.Sprintf(`{"hookEventName":"Stop","conversationId":"c","cwd":%q,"workspacePaths":%q,"continuationActive":true}`, fx.home, ws)},
	} {
		assertEmptyObject(t, runAntigravityHook(t, tc.event, tc.payload))
	}
	if calls != 0 || len(*seen) != 0 {
		t.Fatalf("per-step events made %d workspace lookups and %d spawns, want none", calls, len(*seen))
	}
	decodeInjected(t, runAntigravityHook(t, "session-start", map[string]any{
		"hookEventName": "SessionStart", "conversationId": "c", "cwd": fx.home, "workspacePaths": ws}))
	if calls != 1 {
		t.Errorf("session start made %d workspace lookups, want 1", calls)
	}
}
