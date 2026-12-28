package mcpinit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

// antigravityServerName is the key Ghost owns under mcpServers in
// Antigravity's MCP config.
const antigravityServerName = "ghost"

// antigravityReply is the whole stdout of an Antigravity hook. Antigravity
// parses it as protobuf JSON against its hook output message, so plain text and
// Claude's hookSpecificOutput are both refused there: a session start with
// context to give becomes one injected system message, and everything else
// (stop, an event Ghost does nothing for, a fail-open) is the empty object.
func antigravityReply(event hostevent.Event, text string) []byte {
	text = string(bytes.TrimSpace([]byte(text)))
	if event != hostevent.EventSessionStart || text == "" {
		return []byte("{}\n")
	}
	type systemMessage struct {
		SystemMessage string `json:"systemMessage"`
	}
	type injectStep struct {
		SystemMessage systemMessage `json:"systemMessage"`
	}
	reply := struct {
		InjectSteps []injectStep `json:"injectSteps"`
	}{InjectSteps: []injectStep{{SystemMessage: systemMessage{
		SystemMessage: "<ghost_session_context>\n" + text + "\n</ghost_session_context>",
	}}}}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(reply); err != nil {
		return []byte("{}\n")
	}
	return buf.Bytes()
}

// antigravityProjectDirFunc is antigravityProjectDir behind a variable, so a
// test can count the store lookups an event makes.
var antigravityProjectDirFunc = antigravityProjectDir

// antigravitySessionStartInput builds the session-start input for an
// Antigravity payload. The project comes from the workspace lookup, and an
// empty result is the home directory rather than the hook process's own
// working directory, which Antigravity sets to the folder holding hooks.json.
// The instruction files are read from the agent's own cwd (AgentCWD), not the
// workspace the lookup chose: Antigravity walks up from its working directory
// for them, and withholding a row over a file the host never read would hide
// that row's only copy.
func antigravitySessionStartInput(p hostevent.Payload) sessionStartInput {
	dir := antigravityProjectDirFunc(p.CWD, p.WorkspacePaths)
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	agentCWD := p.AgentCWD
	return sessionStartInput{SessionID: p.SessionID, CWD: dir, instructionDir: &agentCWD}
}

// antigravityProjectDir picks the directory an Antigravity session is about.
// Antigravity's desktop and voice sessions often start in the home directory
// with the real work in workspacePaths, so cwd is used when it resolves to a
// project and is not home or root; otherwise the first workspace that resolves
// to a project; otherwise cwd unchanged, which keeps the routing.default_project
// fallback for home.
func antigravityProjectDir(cwd string, workspaces []string) string {
	if len(workspaces) == 0 {
		return cwd
	}
	dataDir, err := config.DataDir()
	if err != nil {
		return cwd
	}
	db, err := memory.OpenReadDB(filepath.Join(dataDir, "ghost.db"))
	if err != nil {
		return cwd
	}
	defer db.Close() //nolint:errcheck
	return antigravityProjectDirIn(sessionStore(db), cwd, workspaces)
}

func antigravityProjectDirIn(store *memory.Store, cwd string, workspaces []string) string {
	ctx := context.Background()
	matches := func(dir string) bool {
		if dir == "" || isHomeOrRoot(dir) {
			return false
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		id, _ := resolve(ctx, store, dir)
		return id != ""
	}
	if matches(cwd) {
		return cwd
	}
	for _, w := range workspaces {
		if matches(w) {
			return w
		}
	}
	return cwd
}

// antigravityMCPConfigPath is Antigravity's user MCP config file.
func antigravityMCPConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("home dir: %w", err)
	}
	return filepath.Join(home, ".gemini", "config", "mcp_config.json"), nil
}

// antigravityGhostEntry reads Ghost's entry from an Antigravity MCP config:
// whether it is present, whether it runs ghostBin with args ["mcp"]
// (antigravityCommandIsGhost), and whether the user has disabled it there. A
// file that is not a JSON object, or whose mcpServers or ghost entry is not
// one, is an error.
func antigravityGhostEntry(data []byte, ghostBin string) (present, current, disabled bool, err error) {
	_, _, entry, err := decodeAntigravityMCPConfig(data)
	if err != nil {
		return false, false, false, err
	}
	if entry == nil {
		return false, false, false, nil
	}
	var command string
	var args []string
	if raw, ok := entry["command"]; ok {
		_ = json.Unmarshal(raw, &command)
	}
	if raw, ok := entry["args"]; ok {
		_ = json.Unmarshal(raw, &args)
	}
	if raw, ok := entry["disabled"]; ok {
		_ = json.Unmarshal(raw, &disabled)
	}
	current = antigravityCommandIsGhost(command, ghostBin) && len(args) == 1 && args[0] == "mcp"
	return true, current, disabled, nil
}

// antigravityCommandIsGhost reports whether a registered command runs ghostBin.
// It is judged by the file it resolves to, the rule the Claude and opencode
// registrations follow (mcpCommandIsGhost), so a bare "ghost" on PATH or a
// symlink onto the binary is current; the exact path init writes always is.
func antigravityCommandIsGhost(command, ghostBin string) bool {
	if command == "" {
		return false
	}
	if command == ghostBin {
		return true
	}
	resolved, err := exec.LookPath(command)
	return err == nil && mcpCommandIsGhost(resolved, ghostBin)
}

func decodeAntigravityMCPConfig(data []byte) (top, servers, entry map[string]json.RawMessage, err error) {
	top = map[string]json.RawMessage{}
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &top); err != nil || top == nil {
			return nil, nil, nil, errors.New("is not a JSON object")
		}
	}
	servers = map[string]json.RawMessage{}
	if raw, ok := top["mcpServers"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &servers); err != nil || servers == nil {
			return nil, nil, nil, errors.New("has an mcpServers value that is not a JSON object")
		}
	}
	if raw, ok := servers[antigravityServerName]; ok {
		if err := json.Unmarshal(raw, &entry); err != nil || entry == nil {
			return nil, nil, nil, fmt.Errorf("has an mcpServers.%s value that is not a JSON object", antigravityServerName)
		}
	}
	return top, servers, entry, nil
}

// mergeAntigravityMCPConfig returns data with Ghost's server entry set to run
// ghostBin with args ["mcp"]. Every other key is kept: the other servers, the
// file's other top-level keys, and the ghost entry's own disabled,
// disabledTools, env and the rest. Keys keep the order the file had them in,
// and values Ghost did not change keep their own bytes (no re-escaping of
// `&`, `<` or `>`), through the same ordered writers the settings.json merge
// uses. changed is false when the entry was already current, and then out is
// data itself.
func mergeAntigravityMCPConfig(data []byte, ghostBin string) (out []byte, changed bool, err error) {
	top, servers, entry, err := decodeAntigravityMCPConfig(data)
	if err != nil {
		return nil, false, err
	}
	if _, current, _, _ := antigravityGhostEntry(data, ghostBin); current {
		return data, false, nil
	}
	original := make(map[string]json.RawMessage, len(top))
	for k, v := range top {
		original[k] = v
	}
	if entry == nil {
		entry = map[string]json.RawMessage{}
	}
	command, err := marshalNoEscape(ghostBin)
	if err != nil {
		return nil, false, err
	}
	entry["command"] = command
	entry["args"] = json.RawMessage(`["mcp"]`)
	rawEntry, err := marshalOrderedRawObjectCompact(entry, topLevelKeyOrder(servers[antigravityServerName]))
	if err != nil {
		return nil, false, err
	}
	serverOrder := topLevelKeyOrder(top["mcpServers"])
	servers[antigravityServerName] = rawEntry
	rawServers, err := marshalOrderedRawObjectCompact(servers, serverOrder)
	if err != nil {
		return nil, false, err
	}
	top["mcpServers"] = rawServers
	out, err = marshalOrderedRawObjectPretty(top, topLevelKeyOrder(data), original)
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// RunAntigravity registers Ghost as an MCP server in Antigravity's user MCP
// config (~/.gemini/config/mcp_config.json). It merges one entry and leaves
// everything else in the file alone; re-running it on a current entry writes
// nothing. Lifecycle hooks are not installed here: Antigravity reads them
// from a plugin's hooks.json, which wires `ghost hook <event> --source
// antigravity`.
func RunAntigravity(w io.Writer, dryRun bool) error {
	if dryRun {
		_, _ = fmt.Fprintf(w, "\nDry run — showing what would change:\n\n")
	}

	_, _ = fmt.Fprintln(w, "[1/3] Checking prerequisites...")
	ghostBin, _, err := checkPrereqs(w, "antigravity")
	if err != nil {
		return retryHint(err)
	}

	_, _ = fmt.Fprintln(w, "\n[2/3] Ensuring ghost config file...")
	if err := ensureConfigBootstrap(w, dryRun); err != nil {
		return retryHint(err)
	}

	_, _ = fmt.Fprintln(w, "\n[3/3] Registering the MCP server with Antigravity...")
	changed, err := installAntigravityMCP(w, ghostBin, dryRun)
	if err != nil {
		return stepError(err)
	}
	if changed && !dryRun {
		_, _ = fmt.Fprintln(w, "Restart Antigravity to activate.")
	}

	if dryRun {
		_, _ = fmt.Fprintln(w, "\nNo changes made (dry run).")
	}
	return nil
}

func installAntigravityMCP(w io.Writer, ghostBin string, dryRun bool) (bool, error) {
	path, err := antigravityMCPConfigPath()
	if err != nil {
		return false, err
	}
	perm := os.FileMode(0o600)
	existing, rerr := readHostConfigFile(path)
	switch {
	case rerr == nil:
		if fi, err := os.Stat(path); err == nil {
			perm = fi.Mode().Perm()
		}
	case os.IsNotExist(rerr):
		existing = nil
	default:
		return false, fmt.Errorf("read %s: %w", path, rerr)
	}
	out, changed, err := mergeAntigravityMCPConfig(existing, ghostBin)
	if err != nil {
		return false, fmt.Errorf("%s %v; fix or move it, then re-run ghost mcp init --client antigravity", path, err)
	}
	if !changed {
		_, _ = fmt.Fprintf(w, "  ✓ MCP server already registered (%s)\n", path)
		return false, nil
	}
	if dryRun {
		_, _ = fmt.Fprintf(w, "  ~ would register the ghost MCP server (%s)\n", path)
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("create config dir: %w", err)
	}
	if err := writeFileAtomic(path, out, perm); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	_, _ = fmt.Fprintf(w, "  + registered the ghost MCP server (%s)\n", path)
	return true, nil
}

// antigravityWiringHint is the ReportStaleIntegrations line for Antigravity:
// empty when its MCP config is absent (Antigravity not in use) or already
// runs this ghost binary.
func antigravityWiringHint(ghostBin string) string {
	path, err := antigravityMCPConfigPath()
	if err != nil {
		return ""
	}
	data, rerr := readHostConfigFile(path)
	switch {
	case os.IsNotExist(rerr):
		return ""
	case rerr != nil:
		return fmt.Sprintf("Antigravity MCP config unreadable: %v", withoutPath(rerr))
	}
	present, current, _, perr := antigravityGhostEntry(data, ghostBin)
	switch {
	case perr != nil:
		return fmt.Sprintf("Antigravity MCP config %v — fix it, then run `ghost mcp init --client antigravity`", perr)
	case !present || !current:
		return "Antigravity MCP server entry missing or outdated — run `ghost mcp init --client antigravity` to register it"
	}
	return ""
}

// StatusAntigravity checks the health of the Ghost ↔ Antigravity integration:
// the ghost binary, the MCP entry in Antigravity's config, the lifecycle hook
// wiring, and the client-agnostic store checks shared with the other clients'
// status. The hook wiring is reported but never fails the check: `ghost mcp
// init --client antigravity` registers only the MCP server, and Antigravity
// reads hooks from a hooks.json the user or a plugin provides.
func StatusAntigravity(w io.Writer) (bool, error) {
	_, _ = fmt.Fprintf(w, "\nGhost ↔ Antigravity integration status:\n\n")

	healthy := true
	check := func(ok bool, pass, fail string) {
		if ok {
			_, _ = fmt.Fprintf(w, "  ✓ %s\n", pass)
		} else {
			_, _ = fmt.Fprintf(w, "  ✗ %s\n", fail)
			healthy = false
		}
	}

	ghostBin := findGhostBinary()
	check(ghostBin != "",
		fmt.Sprintf("ghost binary: %s", ghostBin),
		"ghost binary not found in PATH")

	reportConfigFile(w)

	path, perr := antigravityMCPConfigPath()
	if perr != nil {
		check(false, "", fmt.Sprintf("Antigravity MCP config: %v", perr))
	} else {
		data, rerr := readHostConfigFile(path)
		switch {
		case os.IsNotExist(rerr):
			check(false, "", fmt.Sprintf("Antigravity MCP config not found: %s (run ghost mcp init --client antigravity)", path))
		case rerr != nil:
			check(false, "", fmt.Sprintf("Antigravity MCP config unreadable: %v", withoutPath(rerr)))
		default:
			present, current, disabled, err := antigravityGhostEntry(data, ghostBin)
			switch {
			case err != nil:
				check(false, "", fmt.Sprintf("Antigravity MCP config %s %v", path, err))
			case !present:
				check(false, "", "MCP server not registered with Antigravity (run ghost mcp init --client antigravity)")
			case !current:
				check(false, "", "Antigravity's ghost MCP entry does not run this ghost binary (run ghost mcp init --client antigravity)")
			default:
				check(true, fmt.Sprintf("MCP server registered: %s", path), "")
				if disabled {
					_, _ = fmt.Fprintln(w, "  ! the ghost entry is disabled in Antigravity's MCP config")
				}
			}
		}
	}

	reportAntigravityHooks(w)

	store := checkStoreHealth(w, check)
	if store != nil {
		defer store.Close() //nolint:errcheck
	}

	_, _ = fmt.Fprintln(w)
	if healthy {
		_, _ = fmt.Fprintln(w, "All checks passed.")
	} else {
		_, _ = fmt.Fprintln(w, "Run `ghost mcp init --client antigravity` to fix issues.")
	}
	return healthy, nil
}

// antigravityHookEvents are the events Ghost's lifecycle wiring uses in
// Antigravity.
var antigravityHookEvents = []string{"SessionStart", "Stop"}

// antigravityGhostHooks reports, for each lifecycle event, the first hooks.json
// that runs a command mentioning ghost for it. It reads the global
// ~/.gemini/config/hooks.json, the root hooks.json of each plugin confirmed
// enabled (Antigravity reads a plugin's hooks.json from the plugin root only),
// and the workspace's .agents/hooks.json (antigravityWorkspaceHookFiles),
// skipping a named hook set to "enabled": false. An empty cwd reads no
// workspace file.
func antigravityGhostHooks(home, cwd string) map[string]string {
	cfgDir := filepath.Join(home, ".gemini", "config")
	files := []string{filepath.Join(cfgDir, "hooks.json")}
	for _, dir := range antigravityEnabledPluginDirs(home) {
		files = append(files, filepath.Join(dir, "hooks.json"))
	}
	files = append(files, antigravityWorkspaceHookFiles(cwd)...)
	found := map[string]string{}
	for _, path := range files {
		data, err := readHostConfigFile(path)
		if err != nil {
			continue
		}
		var named map[string]map[string]json.RawMessage
		if json.Unmarshal(data, &named) != nil {
			continue
		}
		for _, spec := range named {
			if raw, ok := spec["enabled"]; ok {
				var enabled bool
				if json.Unmarshal(raw, &enabled) == nil && !enabled {
					continue
				}
			}
			for _, event := range antigravityHookEvents {
				if _, done := found[event]; done {
					continue
				}
				if raw, ok := spec[event]; ok && hookHandlersRunGhost(raw) {
					found[event] = path
				}
			}
		}
	}
	return found
}

// antigravityWorkspaceHookFiles lists where a session in cwd may keep its
// workspace hooks: .agents/hooks.json in each directory from cwd up to the
// repository root, the walk Antigravity finds .agents directories on, or in cwd
// alone when there is no repository. Only the .agents spelling is documented
// for hooks.
func antigravityWorkspaceHookFiles(cwd string) []string {
	if cwd == "" {
		return nil
	}
	root := gitRootOf(cwd)
	if root == "" {
		root = cwd
	}
	var files []string
	for dir := cwd; ; dir = filepath.Dir(dir) {
		files = append(files, filepath.Join(dir, ".agents", "hooks.json"))
		if dir == root {
			return files
		}
	}
}

// hookHandlersRunGhost reports whether a hooks.json event value has a command
// handler mentioning ghost, in the flat form (a list of handlers) or the
// grouped form (a list of {matcher, hooks}).
func hookHandlersRunGhost(raw json.RawMessage) bool {
	var entries []struct {
		Command string `json:"command"`
		Hooks   []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return false
	}
	for _, e := range entries {
		if strings.Contains(e.Command, "ghost") {
			return true
		}
		for _, h := range e.Hooks {
			if strings.Contains(h.Command, "ghost") {
				return true
			}
		}
	}
	return false
}

// reportAntigravityHooks prints the lifecycle hook wiring for status, as a
// session in the current directory would load it. A missing event is a note, not
// a failure: the MCP server works without the hooks, and they are the user's or
// a plugin's to provide.
func reportAntigravityHooks(w io.Writer) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	cwd, _ := os.Getwd()
	found := antigravityGhostHooks(home, cwd)
	for _, event := range antigravityHookEvents {
		if path, ok := found[event]; ok {
			_, _ = fmt.Fprintf(w, "  ✓ %s hook runs ghost: %s\n", event, path)
			continue
		}
		_, _ = fmt.Fprintf(w, "  ! no %s hook runs ghost (MCP only): wire `ghost hook %s --source antigravity` in ~/.gemini/config/hooks.json, the workspace's .agents/hooks.json or an enabled plugin's hooks.json\n",
			event, map[string]string{"SessionStart": "session-start", "Stop": "stop"}[event])
	}
}
