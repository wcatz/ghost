package main

import (
	"runtime"
	"testing"

	"github.com/wcatz/ghost/internal/hostevent"
)

func TestMCPInitTargetsIncludeAntigravity(t *testing.T) {
	target, ok := mcpInitTargetByName("antigravity")
	if !ok {
		t.Fatal("mcp init has no antigravity target")
	}
	if target.binary != "agy" || target.run == nil {
		t.Errorf("antigravity target = %+v, want the agy binary and an installer", target)
	}
	for _, name := range []string{"claude", "opencode", "codex", "goose"} {
		if _, ok := mcpInitTargetByName(name); !ok {
			t.Errorf("mcp init lost the %s target", name)
		}
	}
}

func TestDetectClientsFindsAgy(t *testing.T) {
	dir := t.TempDir()
	stub := "agy"
	if runtime.GOOS == "windows" {
		stub = "agy.exe" // LookPath finds only PATHEXT names there
	}
	writeStub(t, dir, stub)
	isolateClientLookup(t)
	t.Setenv("PATH", dir)
	got := detectClients()
	if len(got) != 1 || got[0] != "antigravity" {
		t.Fatalf("detectClients() = %v, want [antigravity]", got)
	}
}

func TestContextSourceAcceptsAntigravity(t *testing.T) {
	argv := []string{"--cwd", "/Users/alice/proj", "--source", "antigravity"}
	if _, _, err := parseContextBlockArgs(argv); err != nil {
		t.Fatalf("parseContextBlockArgs: %v", err)
	}
	got, err := contextSource(argv)
	if err != nil || got != hostevent.SourceAntigravity {
		t.Errorf("contextSource = (%q, %v), want antigravity", got, err)
	}
}

func TestValidateReflectSelectionAcceptsAntigravity(t *testing.T) {
	if err := validateReflectSelection(reflectArgs{project: "myproj", tier: "auto", source: "antigravity"}); err != nil {
		t.Errorf("--source antigravity was refused: %v", err)
	}
}
