//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// decodeAntigravityReply decodes an Antigravity hook's stdout the way
// Antigravity does, strictly: one JSON object whose only key is injectSteps,
// each step carrying only systemMessage.systemMessage. It returns the injected
// texts, none for {}.
func decodeAntigravityReply(t *testing.T, stdout string) []string {
	t.Helper()
	var reply struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(stdout)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil {
		t.Fatalf("antigravity hook stdout is not its hook output shape: %v\n%s", err, stdout)
	}
	if dec.More() {
		t.Fatalf("antigravity hook stdout carries more than one JSON value:\n%s", stdout)
	}
	var texts []string
	for _, s := range reply.InjectSteps {
		texts = append(texts, s.SystemMessage.SystemMessage)
	}
	return texts
}

// TestHookAntigravity drives the built binary with Antigravity's own payloads:
// a home-directory session whose project is in workspacePaths gets that
// project's block as one injected system message, and every other event
// prints exactly {}.
func TestHookAntigravity(t *testing.T) {
	s := newSandbox(t)
	cs := s.mcpSession(t)
	call(t, cs, "ghost_memory_save", map[string]any{
		"project_id": e2eProject,
		"content":    "the antigravity e2e note about the relay port",
	})
	s.mustRun("project", "bind", e2eProject, s.work)

	start := fmt.Sprintf(`{"hookEventName":"SessionStart","conversationId":"agy-e2e","cwd":%q,"workspacePaths":[%q]}`, s.home, s.work)
	r := s.mustRunStdin(start, "hook", "session-start", "--source", "antigravity")
	texts := decodeAntigravityReply(t, r.stdout)
	if len(texts) != 1 {
		t.Fatalf("session-start injected %d steps, want 1:\n%s", len(texts), r.stdout)
	}
	for _, want := range []string{"<ghost_session_context>", "Ghost context: " + e2eProject, "relay port", "</ghost_session_context>"} {
		if !strings.Contains(texts[0], want) {
			t.Errorf("injected context lacks %q:\n%s", want, texts[0])
		}
	}

	for _, tc := range []struct{ name, event, payload string }{
		{"stop", "stop", fmt.Sprintf(`{"conversationId":"agy-e2e","cwd":%q,"fullyIdle":true}`, s.work)},
		{"continuing stop", "stop", fmt.Sprintf(`{"hookEventName":"Stop","conversationId":"agy-e2e","cwd":%q,"continuationActive":true}`, s.work)},
		{"subagent start", "session-start", fmt.Sprintf(`{"hookEventName":"SessionStart","conversationId":"child","rootConversationId":"agy-e2e","cwd":%q}`, s.work)},
		{"pre invocation", "message-submit", `{"hookEventName":"PreInvocation","conversationId":"agy-e2e","lastUserInput":"hi"}`},
		{"malformed payload", "session-start", `{not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := s.mustRunStdin(tc.payload, "hook", tc.event, "--source", "antigravity")
			if got := strings.TrimSpace(r.stdout); got != "{}" {
				t.Fatalf("stdout = %q, want exactly {}", got)
			}
		})
	}
}
