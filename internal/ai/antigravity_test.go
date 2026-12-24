package ai

import "testing"

func TestSourceForClientNameAntigravity(t *testing.T) {
	for name, want := range map[string]string{
		"antigravity":        "antigravity",
		"Antigravity":        "antigravity",
		"antigravity-cli":    "antigravity",
		"google-antigravity": "antigravity",
		"Google Antigravity": "antigravity",
		"agy":                "antigravity",
		"AGY":                "antigravity",
		"agy-cli":            "antigravity",
		"claude-code":        "claude-code",
		"opencode":           "opencode",
		"codex-mcp-client":   "codex",
		"goose":              "goose",
		"stagy-client":       "",
		"":                   "",
	} {
		if got := SourceForClientName(name); got != want {
			t.Errorf("SourceForClientName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSourceFromProcessNameAntigravity(t *testing.T) {
	for _, name := range []string{"agy", "agy.exe", "antigravity", "agentapi"} {
		if got := sourceFromProcessName(name); got != "antigravity" {
			t.Errorf("sourceFromProcessName(%q) = %q, want antigravity", name, got)
		}
	}
	if got := sourceFromScriptPath("/Users/alice/.gemini/antigravity-cli/bin/agentapi"); got != "antigravity" {
		t.Errorf("sourceFromScriptPath(agentapi) = %q, want antigravity", got)
	}
}

// TestAntigravitySourceRunsThroughClaude: Antigravity has no one-shot mode Ghost
// can drive, so its maintenance passes use the claude CLI, and only it: with
// the claude binary missing the provider is unavailable even when every other
// harness is installed.
func TestAntigravitySourceRunsThroughClaude(t *testing.T) {
	binary := sourceProviderTestBinary(t)
	if !IsKnownSource("antigravity") {
		t.Fatal("antigravity is not a known source")
	}
	p := NewSourceProviderForSource("antigravity", binary, "", "", "")
	if !p.Available() || p.Name() != "cli" {
		t.Errorf("with claude present: available=%v name=%q, want the cli backend", p.Available(), p.Name())
	}
	p = NewSourceProviderForSource("antigravity", "/nonexistent/claude", binary, binary, binary)
	if p.Available() {
		t.Error("with claude missing the antigravity provider borrowed another harness")
	}
}
