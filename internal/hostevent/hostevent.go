// Package hostevent implements the normalized host-event contract.
package hostevent

import (
	"encoding/json"
	"strings"
)

const (
	FormatNone               = "none"
	FormatClaudeJSONL        = "claude-jsonl"
	FormatOpencodeMessages   = "opencode-messages"
	FormatOpencodeV2Messages = "opencode-v2-messages"
	FormatCodexRollout       = "codex-rollout"
)

// ContractVersion is the current envelope version.
const ContractVersion = 1

// Event is a canonical lifecycle event name.
type Event string

const (
	EventSessionStart  Event = "session-start"
	EventStop          Event = "stop"
	EventSessionEnd    Event = "session-end"
	EventPreCompact    Event = "pre-compact"
	EventMessageSubmit Event = "message-submit"
	EventEdit          Event = "edit"
	EventPreToolUse    Event = "pre-tool-use"
)

// Source identifies the host adapter that produced the event.
type Source string

const (
	SourceClaudeCode Source = "claude-code"
	SourceCodex      Source = "codex"
	SourceGoose      Source = "goose"
	SourceOpencode   Source = "opencode"
	// SourceAntigravity is Google Antigravity (the agy CLI and desktop app). Its
	// hook payload is camelCase (see applyAntigravityAliases) and its hook stdout
	// is parsed as protobuf JSON, so every reply is a JSON object (see
	// mcpinit.RunHostEvent).
	SourceAntigravity Source = "antigravity"
)

// Capability reports what output protocols a host honors.
type Capability struct {
	BlockStop     bool
	InjectContext bool
	WorkingMoment bool
	PreCompact    bool
	// PreToolUse is true for hosts that honor the Claude hookSpecificOutput
	// reply a pre-tool-use hook writes.
	PreToolUse bool
}

var capabilityMatrix = map[Source]Capability{
	SourceClaudeCode: {BlockStop: true, InjectContext: true, WorkingMoment: true, PreCompact: true, PreToolUse: true},
	SourceCodex:      {BlockStop: true, InjectContext: true},
	SourceGoose:      {BlockStop: true, InjectContext: false},
	SourceOpencode:   {BlockStop: false, InjectContext: false},
	// Antigravity injects session-start context through injectSteps; it has no
	// Claude-style block-stop reply.
	SourceAntigravity: {BlockStop: false, InjectContext: true},
}

// CapabilityFor returns the capabilities for source.
func CapabilityFor(source Source) (Capability, bool) {
	cap, ok := capabilityMatrix[source]
	return cap, ok
}

// Envelope is the contract envelope inside a payload.
type Envelope struct {
	Version          int    `json:"version"`
	Source           string `json:"source"`
	TranscriptFormat string `json:"transcript_format,omitempty"`
}

// Payload is the normalized host-event payload.
type Payload struct {
	Contract       *Envelope       `json:"contract"`
	HookEventName  string          `json:"hook_event_name"`
	SessionID      string          `json:"session_id"`
	TranscriptPath string          `json:"transcript_path"`
	CWD            string          `json:"cwd"`
	StopHookActive bool            `json:"stop_hook_active"`
	Raw            json.RawMessage `json:"-"`

	// The fields below are filled from Antigravity's camelCase payload only
	// (applyAntigravityAliases); every other source leaves them zero.

	// WorkspacePaths is the workspace folders the Antigravity session has open.
	WorkspacePaths []string `json:"-"`
	// AgentCWD is the payload's own cwd, before CWD falls back to a workspace
	// path: the agent's working directory, which is where Antigravity starts
	// its walk for GEMINI.md, AGENTS.md and workspace rules. Empty when the
	// payload sent none.
	AgentCWD string `json:"-"`
	// IsSubagent is true when the conversation has a root conversation other
	// than itself.
	IsSubagent bool `json:"-"`
	// ContinuationActive is true while the agent is doing work a Stop hook
	// asked for this turn (a Stop reply of decision "continue"); a new user
	// message clears it.
	ContinuationActive bool `json:"-"`
	// LastUserInput is the user's latest message on a PreInvocation event.
	LastUserInput string `json:"-"`
}

// TurnContinues reports whether a Stop belongs to a turn whose first Stop has
// already fired: Antigravity sets continuationActive on the Stops that follow
// a Stop hook's decision "continue", and the turn's first Stop, which had it
// false, already ran the stop lifecycle. fullyIdle plays no part: it is false
// whenever any background task (a dev server, a watcher) is still running,
// and Antigravity has no SessionEnd hook, so waiting on it would leave a
// session with a long-running task without a stop lifecycle for its whole
// life. Repeated Stops are absorbed by the lifecycle spawn's own pid and
// cooldown checks.
func (p Payload) TurnContinues() bool {
	return p.ContinuationActive
}

// HostSource returns the envelope source.
func (p Payload) HostSource() Source { return Source(p.Contract.Source) }

// Event returns the payload's normalized event.
func (p Payload) Event() Event { return NormalizeEvent(p.HookEventName) }

// NormalizeEvent maps accepted event spellings to the canonical form.
func NormalizeEvent(name string) Event {
	trimmed := strings.TrimSpace(name)
	// Only the pre-compact spellings may use "_" or " " as a separator; every
	// other event keeps the hyphen-only normalisation it always had.
	if wide := strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(trimmed)); wide == "precompact" || wide == "beforecompact" {
		return EventPreCompact
	}
	key := strings.ToLower(strings.ReplaceAll(trimmed, "-", ""))
	switch key {
	case "sessionstart":
		return EventSessionStart
	case "stop":
		return EventStop
	case "sessionend":
		return EventSessionEnd
	case "messagesubmit", "userpromptsubmit", "preinvocation":
		return EventMessageSubmit
	case "edit", "posttooluse":
		return EventEdit
	case "pretooluse", "pretool":
		return EventPreToolUse
	default:
		return ""
	}
}
