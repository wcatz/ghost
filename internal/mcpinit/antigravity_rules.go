package mcpinit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Antigravity's rule loading, as its customization guide (agy-customizations:
// SKILL.md, docs/rules.md, docs/plugins.md) and its rules page
// (antigravity.google/docs/rules) state it:
//
//   - GEMINI.md and AGENTS.md are found by walking up from the agent's
//     working directory to the repository root, and are always active.
//   - ~/.gemini/ and ~/.gemini/config/ may each hold a global GEMINI.md and
//     AGENTS.md, which are always active in every session.
//   - .agents/rules/*.md is found on the same walk, and ~/.gemini/config/ is
//     the global customization root. A rule file carries a trigger in its
//     frontmatter and only an always_on rule is loaded unconditionally; the
//     guide does not say what a rule file without a trigger gets.
//   - A plugin's rules/ are loaded only while the plugin is enabled.
//   - A rule file is applied once per conversation, keyed by its resolved path.
//   - Each rule file is capped at 24,000 bytes, after its @[label](path)
//     includes expand, and truncated on line boundaries.
//   - Always-on and global rules share a 20,000-token budget; a rule over it
//     is demoted to a path pointer the agent may or may not read.
//
// Ghost withholds a memory only over text the host certainly put in the
// prompt, so every uncertainty resolves to withholding less: a rule file with
// no always_on trigger, a plugin not confirmed enabled, an include Ghost
// cannot size, a rules.json or plugins.json declaring rules Ghost does not
// follow, or a rule set that might not fit the budget withholds nothing.
const (
	// antigravityRuleFileCap is Antigravity's per-rule-file cap.
	antigravityRuleFileCap = 24000
	// antigravityRulesBudgetBytes bounds the rule bytes Ghost trusts to be
	// inlined. Antigravity's budget is 20,000 tokens and a token is never
	// shorter than one byte, so a rule set at or under 20,000 bytes fits; the
	// difference is headroom for whatever Antigravity wraps each rule in.
	antigravityRulesBudgetBytes = 16000
)

// antigravityCustomizationDirs are the names a workspace customization root
// may take. Only .agents/rules/*.md is named as a rule location, so the other
// spellings count against the budget but are never trusted.
var antigravityCustomizationDirs = []string{".agents", ".agent", "_agents", "_agent"}

// antigravityInstructionFiles are the standalone rule files Antigravity always
// loads, from its global directories and from every directory on the walk.
var antigravityInstructionFiles = []string{"GEMINI.md", "AGENTS.md"}

// antigravityRule is one rule file Antigravity may inline.
type antigravityRule struct {
	// text is what Ghost may withhold over: the file as Antigravity inlines
	// it, cut to the per-file cap, with a rule file's frontmatter removed.
	text string
	// size is what the file costs against the rules budget.
	size int
	// trusted is true when Antigravity certainly inlines the file.
	trusted bool
}

// antigravityInstructionTexts returns the rule texts an Antigravity agent
// working in cwd certainly has in its prompt, or nil when Ghost cannot be sure
// of any. An empty cwd reads only the global files.
func antigravityInstructionTexts(cwd, home string) []string {
	var rules []antigravityRule
	unsure := false
	seen := map[string]bool{}
	// add reads one candidate. A file Antigravity might inline counts against
	// the budget whether or not Ghost trusts it, and one Ghost cannot size
	// makes the whole set unsure. A file reached twice (a walk inside ~/.gemini,
	// or a symlink) counts once, as Antigravity applies it.
	add := func(path string, standalone, trusted bool) {
		key := path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			key = resolved
		}
		if seen[key] {
			return
		}
		seen[key] = true
		if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
			return
		}
		raw, ok := readAntigravityRule(path)
		if !ok {
			unsure = true
			return
		}
		if standalone {
			rules = append(rules, antigravityRule{text: raw, size: len(raw), trusted: trusted})
			return
		}
		trigger, body := ruleFrontmatter(raw)
		switch trigger {
		case "model_decision", "manual":
			// Not inlined: no budget spent, nothing covered.
		case "always_on":
			rules = append(rules, antigravityRule{text: body, size: len(raw), trusted: trusted})
		default:
			// A glob rule, or one with no trigger the guide defines: it may be
			// inlined, so it spends budget, but it covers nothing.
			rules = append(rules, antigravityRule{size: len(raw)})
		}
	}
	declares := func(root string) {
		for _, name := range []string{"rules.json", "plugins.json"} {
			if _, err := os.Stat(filepath.Join(root, name)); err == nil {
				unsure = true
			}
		}
	}

	if home != "" {
		cfgDir := filepath.Join(home, ".gemini", "config")
		declares(cfgDir)
		for _, dir := range []string{filepath.Join(home, ".gemini"), cfgDir} {
			for _, name := range antigravityInstructionFiles {
				add(filepath.Join(dir, name), true, true)
			}
		}
		for _, p := range sortedGlob(filepath.Join(cfgDir, "rules", "*.md")) {
			add(p, false, true)
		}
		states, statesOK := antigravityPluginStates(filepath.Join(cfgDir, "config.json"))
		for _, dir := range sortedGlob(filepath.Join(cfgDir, "plugins", "*")) {
			state := pluginUnknown
			if statesOK {
				state = antigravityPluginState(dir, states)
			}
			if state == pluginDisabled {
				continue
			}
			for _, p := range sortedGlob(filepath.Join(dir, "rules", "*.md")) {
				add(p, false, state == pluginEnabled)
			}
		}
	}

	if cwd != "" {
		// The walk goes from cwd to the repository root. With no repository
		// the guide does not say where it stops, so it runs to / with only
		// cwd's own files trusted and the rest counted against the budget.
		root := gitRootOf(cwd)
		for dir := cwd; ; {
			trusted := dir == cwd || root != ""
			for _, name := range antigravityInstructionFiles {
				add(filepath.Join(dir, name), true, trusted)
			}
			for _, c := range antigravityCustomizationDirs {
				croot := filepath.Join(dir, c)
				declares(croot)
				for _, p := range sortedGlob(filepath.Join(croot, "rules", "*.md")) {
					add(p, false, trusted && c == ".agents")
				}
				for _, p := range sortedGlob(filepath.Join(croot, "plugins", "*", "rules", "*.md")) {
					add(p, false, false)
				}
			}
			parent := filepath.Dir(dir)
			if dir == root || parent == dir {
				break
			}
			dir = parent
		}
	}

	if unsure {
		return nil
	}
	total := 0
	for _, r := range rules {
		total += r.size
	}
	if total > antigravityRulesBudgetBytes {
		return nil
	}
	var texts []string
	for _, r := range rules {
		if r.trusted && r.text != "" {
			texts = append(texts, r.text)
		}
	}
	return texts
}

// gitRootOf is the nearest directory at or above dir holding a .git entry (a
// directory, or the file a worktree has), or "" when there is none.
func gitRootOf(dir string) string {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// readAntigravityRule reads a rule file as Antigravity inlines it: whole when
// it is at most antigravityRuleFileCap bytes, else cut back to the last line
// that ends within the cap. ok is false when readHostConfigFile refuses the
// file (unreadable, not regular, or past its size ceiling), when it holds an
// @[label](path) include (whose expansion Ghost cannot size and which would
// move the cut), or when its first line alone is over the cap.
func readAntigravityRule(path string) (string, bool) {
	data, err := readHostConfigFile(path)
	if err != nil {
		return "", false
	}
	if len(data) > antigravityRuleFileCap+1 {
		data = data[:antigravityRuleFileCap+1]
	}
	if bytes.Contains(data, []byte("@[")) {
		return "", false
	}
	return truncateAntigravityRule(data)
}

// truncateAntigravityRule applies the per-file cap on a line boundary.
func truncateAntigravityRule(data []byte) (string, bool) {
	if len(data) <= antigravityRuleFileCap {
		return string(data), true
	}
	i := bytes.LastIndexByte(data[:antigravityRuleFileCap], '\n')
	if i < 0 {
		return "", false
	}
	return string(data[:i+1]), true
}

// ruleFrontmatter splits a rule file's leading YAML frontmatter from its body
// and returns the trigger it declares, lowercased and unquoted. A file with no
// frontmatter, or none that closes, has no trigger and is all body.
func ruleFrontmatter(text string) (trigger, body string) {
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		if rest, ok = strings.CutPrefix(text, "---\r\n"); !ok {
			return "", text
		}
	}
	lines := strings.SplitAfter(rest, "\n")
	for i, line := range lines {
		l := strings.TrimSpace(line)
		if l == "---" {
			return trigger, strings.Join(lines[i+1:], "")
		}
		if v, ok := strings.CutPrefix(l, "trigger:"); ok {
			trigger = strings.ToLower(strings.Trim(strings.TrimSpace(v), `"'`))
		}
	}
	return "", text
}

type pluginState int

const (
	pluginUnknown pluginState = iota
	pluginEnabled
	pluginDisabled
)

// antigravityPluginStates reads the plugins map of Antigravity's config.json,
// keyed by plugin directory name. A missing file is no entries, which the
// guide defines (each plugin falls back to its manifest); ok is false when the
// file exists but cannot be read as that shape, and then no plugin is
// confirmed enabled.
func antigravityPluginStates(path string) (map[string]json.RawMessage, bool) {
	data, err := readHostConfigFile(path)
	if os.IsNotExist(err) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil || top == nil {
		return nil, false
	}
	raw, ok := top["plugins"]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true
	}
	var states map[string]json.RawMessage
	if err := json.Unmarshal(raw, &states); err != nil || states == nil {
		return nil, false
	}
	return states, true
}

// antigravityPluginState is whether the plugin in dir is on: the config.json
// entry for its directory name wins either way; with none, its manifest's
// "disabled": true turns it off and anything else leaves it on. An entry or
// manifest Ghost cannot read, or a directory with no manifest, is unknown.
func antigravityPluginState(dir string, states map[string]json.RawMessage) pluginState {
	if raw, ok := states[filepath.Base(dir)]; ok {
		var entry struct {
			Enabled *bool `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &entry); err != nil || entry.Enabled == nil {
			return pluginUnknown
		}
		if *entry.Enabled {
			return pluginEnabled
		}
		return pluginDisabled
	}
	for _, m := range []string{"plugin.json", filepath.Join(".antigravity-plugin", "plugin.json"), filepath.Join(".gemini-plugin", "plugin.json")} {
		data, err := readHostConfigFile(filepath.Join(dir, m))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			// The manifest is there and may say "disabled": true, so another
			// spelling must not answer for it.
			return pluginUnknown
		}
		var manifest map[string]json.RawMessage
		if err := json.Unmarshal(data, &manifest); err != nil || manifest == nil {
			return pluginUnknown
		}
		raw, ok := manifest["disabled"]
		if !ok {
			return pluginEnabled
		}
		var disabled bool
		if err := json.Unmarshal(raw, &disabled); err != nil {
			return pluginUnknown
		}
		if disabled {
			return pluginDisabled
		}
		return pluginEnabled
	}
	return pluginUnknown
}

// antigravityEnabledPluginDirs lists the plugin directories under Antigravity's
// global root that are confirmed enabled.
func antigravityEnabledPluginDirs(home string) []string {
	cfgDir := filepath.Join(home, ".gemini", "config")
	states, ok := antigravityPluginStates(filepath.Join(cfgDir, "config.json"))
	if !ok {
		return nil
	}
	var dirs []string
	for _, dir := range sortedGlob(filepath.Join(cfgDir, "plugins", "*")) {
		if antigravityPluginState(dir, states) == pluginEnabled {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
