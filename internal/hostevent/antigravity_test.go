package hostevent

import (
	"reflect"
	"strings"
	"testing"
)

func TestCapabilityForAntigravity(t *testing.T) {
	got, ok := CapabilityFor(SourceAntigravity)
	if !ok {
		t.Fatal("antigravity is not a known source")
	}
	want := Capability{InjectContext: true}
	if got != want {
		t.Errorf("CapabilityFor(antigravity) = %+v, want %+v", got, want)
	}
}

func TestParseAntigravitySessionStart(t *testing.T) {
	const payload = `{"hookEventName":"SessionStart","conversationId":"conv-1","rootConversationId":"conv-1",` +
		`"transcriptPath":"/Users/alice/.gemini/t.jsonl","cwd":"/Users/alice/proj","workspacePaths":["/Users/alice/proj","/Users/alice/other"]}`
	p, err := Parse([]byte(payload), "session-start", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.HostSource() != SourceAntigravity || p.Event() != EventSessionStart {
		t.Errorf("source/event = %q/%q", p.HostSource(), p.Event())
	}
	if p.SessionID != "conv-1" || p.TranscriptPath != "/Users/alice/.gemini/t.jsonl" || p.CWD != "/Users/alice/proj" {
		t.Errorf("fields = %+v", p)
	}
	if want := []string{"/Users/alice/proj", "/Users/alice/other"}; !reflect.DeepEqual(p.WorkspacePaths, want) {
		t.Errorf("WorkspacePaths = %q, want %q", p.WorkspacePaths, want)
	}
	if p.IsSubagent {
		t.Error("a conversation whose root is itself was read as a subagent")
	}
	if p.Contract.TranscriptFormat != FormatNone {
		t.Errorf("transcript format = %q, want none", p.Contract.TranscriptFormat)
	}
}

func TestParseAntigravityCWDFallsBackToWorkspace(t *testing.T) {
	p, err := Parse([]byte(`{"hookEventName":"SessionStart","conversationId":"c","workspacePaths":["","/Users/alice/ws"]}`), "session-start", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.CWD != "/Users/alice/ws" {
		t.Errorf("CWD = %q, want the first non-empty workspace path", p.CWD)
	}
	p, err = Parse([]byte(`{"hookEventName":"SessionStart","conversationId":"c","cwd":"/Users/alice","workspacePaths":["/Users/alice/ws"]}`), "session-start", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.CWD != "/Users/alice" {
		t.Errorf("CWD = %q, want the payload's own cwd kept", p.CWD)
	}
}

func TestParseAntigravitySubagent(t *testing.T) {
	p, err := Parse([]byte(`{"hookEventName":"Stop","conversationId":"child","rootConversationId":"root"}`), "stop", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !p.IsSubagent {
		t.Error("a conversation under another root was not read as a subagent")
	}
	p, err = Parse([]byte(`{"hookEventName":"Stop","conversationId":"solo"}`), "stop", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.IsSubagent {
		t.Error("a conversation with no root was read as a subagent")
	}
}

// TestParseAntigravityTurnContinues: only continuationActive marks a Stop as
// a repeat within the turn. fullyIdle false (a background task still running)
// is still the end of the turn: Antigravity has no SessionEnd, so a session
// with a long-running task would otherwise never reach the stop lifecycle.
func TestParseAntigravityTurnContinues(t *testing.T) {
	for _, tc := range []struct {
		payload string
		want    bool
	}{
		{`{"hookEventName":"Stop","conversationId":"c","continuationActive":true,"fullyIdle":true}`, true},
		{`{"hookEventName":"Stop","conversationId":"c","continuationActive":true,"fullyIdle":false}`, true},
		{`{"hookEventName":"Stop","conversationId":"c","fullyIdle":false}`, false},
		{`{"hookEventName":"Stop","conversationId":"c","fullyIdle":true,"continuationActive":false}`, false},
		{`{"hookEventName":"Stop","conversationId":"c"}`, false},
	} {
		p, err := Parse([]byte(tc.payload), "stop", "antigravity")
		if err != nil {
			t.Fatalf("Parse(%s): %v", tc.payload, err)
		}
		if got := p.TurnContinues(); got != tc.want {
			t.Errorf("TurnContinues(%s) = %v, want %v", tc.payload, got, tc.want)
		}
	}
}

// TestParseAntigravityStopWithoutEventName: Antigravity's Stop payload may
// carry only the conversation and its stop state. An absent name takes the argv
// event; a different name is still refused.
func TestParseAntigravityStopWithoutEventName(t *testing.T) {
	p, err := Parse([]byte(`{"conversationId":"c","cwd":"/Users/alice/proj","fullyIdle":true,"continuationActive":false}`), "stop", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.Event() != EventStop || p.SessionID != "c" {
		t.Errorf("event/session = %q/%q, want stop/c", p.Event(), p.SessionID)
	}
	if _, err := Parse([]byte(`{"hookEventName":"SessionStart","conversationId":"c"}`), "stop", "antigravity"); err == nil ||
		!strings.Contains(err.Error(), "disagrees with argv event") {
		t.Errorf("a disagreeing event name was accepted: %v", err)
	}
}

func TestParseAntigravityPreInvocation(t *testing.T) {
	p, err := Parse([]byte(`{"hookEventName":"PreInvocation","conversationId":"c","lastUserInput":"fix the build"}`), "message-submit", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.Event() != EventMessageSubmit || p.LastUserInput != "fix the build" {
		t.Errorf("event/input = %q/%q", p.Event(), p.LastUserInput)
	}
	if NormalizeEvent("PreInvocation") != EventMessageSubmit || NormalizeEvent("PostInvocation") != "" {
		t.Error("PreInvocation must read as message-submit and PostInvocation as no event")
	}
}

// TestAntigravityAliasesBindOnlyForAntigravity: the camelCase fields are an
// Antigravity dialect; another source's payload carrying them gets none of it.
func TestAntigravityAliasesBindOnlyForAntigravity(t *testing.T) {
	const payload = `{"hook_event_name":"Stop","conversationId":"c","rootConversationId":"r","workspacePaths":["/Users/alice/ws"],"continuationActive":true}`
	p, err := Parse([]byte(payload), "stop", "claude-code")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.SessionID != "" || p.CWD != "" || p.IsSubagent || p.WorkspacePaths != nil || p.TurnContinues() {
		t.Errorf("claude-code payload took Antigravity fields: %+v", p)
	}
	if _, err := Parse([]byte(`{"conversationId":"c"}`), "stop", "claude-code"); err == nil {
		t.Error("a claude-code payload with no event name was accepted")
	}
	// A snake_case dialect field already present wins over the alias.
	p, err = Parse([]byte(`{"hook_event_name":"Stop","session_id":"s","conversationId":"c","cwd":"/a","workspacePaths":["/b"]}`), "stop", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.SessionID != "s" || p.CWD != "/a" {
		t.Errorf("dialect fields were overwritten: %+v", p)
	}
}

// TestParseAntigravityAgentCWD: CWD falls back to the first workspace when the
// payload has no cwd, but AgentCWD keeps what the payload said, because the
// rule files Antigravity loaded were found from its own working directory.
func TestParseAntigravityAgentCWD(t *testing.T) {
	p, err := Parse([]byte(`{"hookEventName":"SessionStart","conversationId":"c","workspacePaths":["/Users/alice/ws"]}`), "session-start", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.CWD != "/Users/alice/ws" || p.AgentCWD != "" {
		t.Errorf("no cwd: CWD=%q AgentCWD=%q, want the workspace and empty", p.CWD, p.AgentCWD)
	}
	p, err = Parse([]byte(`{"hookEventName":"SessionStart","conversationId":"c","cwd":"/Users/alice","workspacePaths":["/Users/alice/ws"]}`), "session-start", "antigravity")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.CWD != "/Users/alice" || p.AgentCWD != "/Users/alice" {
		t.Errorf("with cwd: CWD=%q AgentCWD=%q, want both the payload cwd", p.CWD, p.AgentCWD)
	}
}
