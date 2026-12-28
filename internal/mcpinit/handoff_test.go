package mcpinit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

func TestScanHandoffTranscriptExtractsWorkingState(t *testing.T) {
	const transcript = `{"type":"user","message":{"content":"keep working on the relay"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Edit","input":{"file_path":"/repo/relay.go"}}]}}
{"type":"user","message":{"content":[{"type":"text","text":"what port should we use?"},{"type":"text","text":"who owns the config?"}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"mention file_path /repo/decoy.go in prose"}]}}
`

	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(transcript))
	if !strings.Contains(got.Task, "what port should we use?") || !strings.Contains(got.Task, "who owns the config?") {
		t.Errorf("task = %q, want the last user message", got.Task)
	}
	if len(got.Questions) != 2 {
		t.Errorf("questions = %v, want two open questions", got.Questions)
	}
	if len(got.Files) != 1 || got.Files[0] != "/repo/relay.go" {
		t.Errorf("files = %v, want only the file from the tool call", got.Files)
	}
	if got.Position != 4 {
		t.Errorf("position = %d, want 4 lines", got.Position)
	}
}

func TestScanHandoffTranscriptIsFailOpen(t *testing.T) {
	// A malformed line is skipped, and so is an oversized line in the middle:
	// the scan keeps going, finds the later message, and counts every line.
	transcript := "{\"type\":\"user\",\"message\":{\"content\":\"early task\"}}\nnot json at all\n" +
		"{\"type\":\"user\",\"message\":{\"content\":\"" + strings.Repeat("x", 1<<20) + "\"}}\n" +
		"{\"type\":\"user\",\"message\":{\"content\":\"later task\"}}\n"
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(transcript))
	if got.Task != "later task" || got.Position != 4 {
		t.Errorf("scan = %+v, want the later task and a position of 4", got)
	}
}

func TestScanHandoffTranscriptIgnoresToolResults(t *testing.T) {
	const transcript = `{"type":"user","message":{"content":"fix the relay timeout"}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"grep -r timeout ."}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"relay.go:12: why is this 5s?\nUNIQUEOUTPUT"}]}}
`
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(transcript))
	if got.Task != "fix the relay timeout" {
		t.Errorf("task = %q, want the real user message", got.Task)
	}
	all := got.Task + strings.Join(got.Questions, "\n")
	if strings.Contains(all, "UNIQUEOUTPUT") || strings.Contains(all, "why is this") {
		t.Errorf("tool output leaked into task or questions: %q %v", got.Task, got.Questions)
	}
	if got.Position != 3 {
		t.Errorf("position = %d, want 3", got.Position)
	}
}

func TestRunPreCompactStoresAHandoffWithAPointer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ghost")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Dir(dir))
	dbPath := filepath.Join(dir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := testStore(db).EnsureProject(t.Context(), "p1", "p1", "p1"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	writeFile(t, transcript, "{\"type\":\"user\",\"message\":{\"content\":\"the relay task\"}}\n"+
		"{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{\"file_path\":\"/repo/relay.go\"}}]}}\n")
	var stderr strings.Builder
	runPreCompact(hostevent.Payload{
		HookEventName:  "PreCompact",
		SessionID:      "s1",
		CWD:            "p1",
		TranscriptPath: transcript,
		Contract:       &hostevent.Envelope{Version: hostevent.ContractVersion, Source: string(hostevent.SourceClaudeCode), TranscriptFormat: hostevent.FormatClaudeJSONL},
	}, &stderr)
	if stderr.Len() != 0 {
		t.Errorf("pre-compact wrote to stderr: %s", stderr.String())
	}
	read, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = read.Close() }()
	store := sessionStore(read)
	h, ok, err := store.HandoffForSession(context.Background(), "p1", "s1", time.Now())
	if err != nil || !ok {
		t.Fatalf("HandoffForSession = %+v,%v,%v", h, ok, err)
	}
	if h.SessionID != "s1" || h.TranscriptPath != transcript || h.TranscriptPosition != 2 {
		t.Errorf("pointer = %+v, want session s1 at position 2 of the transcript", h)
	}
	for _, want := range []string{"the relay task", "/repo/relay.go", "s1", "position 2"} {
		if !strings.Contains(h.Content, want) {
			t.Errorf("handoff content %q does not carry %q", h.Content, want)
		}
	}
}

func TestRunPreCompactMissingTranscriptIsFailOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ghost")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Dir(dir))
	dbPath := filepath.Join(dir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := testStore(db).EnsureProject(t.Context(), "p1", "/repo", "p1"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	var stderr strings.Builder
	runPreCompact(hostevent.Payload{
		HookEventName:  "PreCompact",
		SessionID:      "s1",
		CWD:            "p1",
		TranscriptPath: filepath.Join(t.TempDir(), "gone.jsonl"),
		Contract:       &hostevent.Envelope{Version: hostevent.ContractVersion, Source: string(hostevent.SourceClaudeCode), TranscriptFormat: hostevent.FormatClaudeJSONL},
	}, &stderr)
	if !strings.Contains(stderr.String(), "fail-open") || !strings.Contains(stderr.String(), "transcript") {
		t.Errorf("a missing transcript produced no fail-open diagnostic: %q", stderr.String())
	}
	read, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = read.Close() }()
	if _, ok, err := sessionStore(read).HandoffForSession(context.Background(), "p1", "s1", time.Now()); err != nil || ok {
		t.Errorf("a missing transcript stored a handoff: %+v,%v", ok, err)
	}
}

// TestPreCompactNeverStoresATokenFromTheTranscript pins the token guard on the
// text a handoff copies out of the transcript: a user line holding a
// credential-shaped value stores no handoff text containing it, and the compact
// session-start that replays the handoff does not carry it either.
func TestPreCompactNeverStoresATokenFromTheTranscript(t *testing.T) {
	dbPath := compactTestDB(t)
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	writeFile(t, transcript, "{\"type\":\"user\",\"message\":{\"content\":\"fix the relay, my token is "+token+" ok?\"}}\n"+
		"{\"type\":\"user\",\"message\":{\"content\":\"what is the port?\\nuse "+token+" for auth?\"}}\n")
	var stderr strings.Builder
	runPreCompact(hostevent.Payload{
		HookEventName:  "PreCompact",
		SessionID:      "s1",
		CWD:            "p1",
		TranscriptPath: transcript,
		Contract:       &hostevent.Envelope{Version: hostevent.ContractVersion, Source: string(hostevent.SourceClaudeCode), TranscriptFormat: hostevent.FormatClaudeJSONL},
	}, &stderr)

	read, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h, ok, err := sessionStore(read).HandoffForSession(context.Background(), "p1", "s1", time.Now())
	_ = read.Close()
	if err != nil || !ok {
		t.Fatalf("HandoffForSession = %+v,%v,%v", h, ok, err)
	}
	if strings.Contains(h.Content, token) || strings.Contains(h.Content, "ghp_") {
		t.Errorf("stored handoff carries the token:\n%s", h.Content)
	}
	if !strings.Contains(h.Content, "what is the port?") {
		t.Errorf("the clean open question was dropped with the flagged ones:\n%s", h.Content)
	}

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s1", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	if strings.Contains(out.String(), "ghp_") {
		t.Errorf("compact session-start carries the token:\n%s", out.String())
	}
}

// TestHandoffRenderCapFitsTheStoreCap holds the storage cap at or above what
// the compact session-start will ever render, so the render cap is never the
// number the store silently undercuts.
func TestHandoffRenderCapFitsTheStoreCap(t *testing.T) {
	if memory.MaxHandoffContentBytes < handoffByteCap {
		t.Errorf("store cap %d is below the %d-byte render cap", memory.MaxHandoffContentBytes, handoffByteCap)
	}
}

// TestScanHandoffKeepsTheLatestOpenQuestions pins the rolling window: when a
// long session asks more than maxHandoffQuestions distinct questions, the
// handoff carries the most recent ones, not the first five it saw.
func TestScanHandoffKeepsTheLatestOpenQuestions(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 7; i++ {
		fmt.Fprintf(&b, "{\"type\":\"user\",\"message\":{\"content\":\"question number %d about subsystem %d?\"}}\n", i, i)
	}
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(b.String()))
	if len(got.Questions) != maxHandoffQuestions {
		t.Fatalf("questions = %v, want the latest %d", got.Questions, maxHandoffQuestions)
	}
	joined := strings.Join(got.Questions, "\n")
	for i := 1; i <= 2; i++ {
		if strings.Contains(joined, fmt.Sprintf("question number %d ", i)) {
			t.Errorf("the earliest question %d is still listed as open: %v", i, got.Questions)
		}
	}
	for i := 3; i <= 7; i++ {
		if !strings.Contains(joined, fmt.Sprintf("question number %d ", i)) {
			t.Errorf("the later question %d is missing: %v", i, got.Questions)
		}
	}
}

// TestScanHandoffDropsAnsweredQuestions pins the other half: a question the
// assistant later settles is not handed to the next session as open, while a
// question nothing answers stays.
func TestScanHandoffDropsAnsweredQuestions(t *testing.T) {
	const transcript = `{"type":"user","message":{"content":"why does the relay migration fail on staging?"}}
{"type":"user","message":{"content":"which config key controls the relay timeout?"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"The relay migration fails on staging because an index is missing."}]}}
`
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(transcript))
	joined := strings.Join(got.Questions, "\n")
	if strings.Contains(joined, "relay migration fail") {
		t.Errorf("an answered question is still listed as open: %v", got.Questions)
	}
	if !strings.Contains(joined, "config key controls the relay timeout") {
		t.Errorf("the unanswered question was dropped: %v", got.Questions)
	}
}

// TestScanHandoffKeepsQuestionOpenOnShortPrefixWords pins that short answer
// words which merely prefix a question token ("in", "un") do not settle it.
func TestScanHandoffKeepsQuestionOpenOnShortPrefixWords(t *testing.T) {
	const transcript = `{"type":"user","message":{"content":"why does installing the index fail internally?"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"The unit tests fail in CI, unrelated."}]}}
`
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(transcript))
	if len(got.Questions) != 1 {
		t.Errorf("question settled by short prefix words: %v", got.Questions)
	}
}

// TestScanHandoffPrefixRuleNeedsEveryToken fails if the prefix rule is
// loosened: an answer with a short word that prefixes a question token ("in"
// for "internally") and every other distinctive token but one leaves the
// question open, and the same answer with the missing token closes it.
func TestScanHandoffPrefixRuleNeedsEveryToken(t *testing.T) {
	const question = `{"type":"user","message":{"content":"why does installing the index fail internally?"}}` + "\n"
	turn := func(text string) string {
		return `{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	}
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(question+turn("Installing the index fails in CI.")))
	if len(got.Questions) != 1 {
		t.Errorf("one missing token still closed the question: %v", got.Questions)
	}
	got = scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(question+turn("Installing the index fails internally.")))
	if len(got.Questions) != 0 {
		t.Errorf("every token present left the question open: %v", got.Questions)
	}
}

// TestScanHandoffDotsInsideWordsDoNotSplitAnAnswer pins that a dot followed by
// a non-space character (file names, versions, "e.g.") does not end a sentence.
func TestScanHandoffDotsInsideWordsDoNotSplitAnAnswer(t *testing.T) {
	const question = `{"type":"user","message":{"content":"why does the relay migration fail on staging?"}}` + "\n"
	turn := func(text string) string {
		return `{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	}
	for name, text := range map[string]string{
		"file name": "The relay migration in main.go fails on staging because an index is missing.",
		"e.g.":      "The relay migration fails, e.g. on staging, because an index is missing.",
		"version":   "The relay migration fails on staging since v1.2 because an index is missing.",
	} {
		got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(question+turn(text)))
		if len(got.Questions) != 0 {
			t.Errorf("%s left the question open: %v", name, got.Questions)
		}
	}
}

// TestScanHandoffKeepsQuestionOpenWithoutARealAnswer pins that an assistant turn
// which only restates, echoes or asks about a question does not close it, while
// a turn that states the answer still does.
func TestScanHandoffKeepsQuestionOpenWithoutARealAnswer(t *testing.T) {
	const question = `{"type":"user","message":{"content":"why does the relay migration fail on staging?"}}` + "\n"
	turn := func(text string) string {
		return `{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	}
	for name, text := range map[string]string{
		"restatement": "I'll investigate why the relay migration fails on staging.",
		"clarifying":  "Do you mean the relay migration that fails on staging?",
		// A question is a question because it asks, not because of the word it
		// opens with: this one carries every distinctive term and still settles
		// nothing.
		"clarifying without a question word": "The relay migration that fails on staging — is that the one you mean?",
		"curly apostrophe":                   "I’ll check why the relay migration fails on staging.",
		"echo and ack":                       "Why does the relay migration fail on staging? I'll investigate.",
	} {
		got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(question+turn(text)))
		if len(got.Questions) != 1 {
			t.Errorf("%s closed the question: %v", name, got.Questions)
		}
	}
	for name, text := range map[string]string{
		"plain answer":           "The relay migration fails on staging because an index is missing.",
		"restate then answer":    "Why does the relay migration fail on staging? Because an index is missing.",
		"answer as tag question": "The relay migration fails on staging because an index is missing, isn't it?",
		"ack then answer":        "I'll check! The relay migration fails on staging because an index is missing.",
		// The restated question and its answer are separate sentences, so the
		// answer sentence alone does not carry the question's terms; the turn as
		// a whole does.
		"restated on one line answered on the next": "Why does the relay migration fail on staging?\\nBecause an index is missing.",
	} {
		got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(question+turn(text)))
		if len(got.Questions) != 0 {
			t.Errorf("%s left the question open: %v", name, got.Questions)
		}
	}
	// Only an assistant turn settles a question, so a user line that repeats it
	// changes nothing.
	userRestates := question + `{"type":"user","message":{"content":"the relay migration fails on staging, remember?"}}` + "\n"
	got := scanHandoffTranscript(hostevent.FormatClaudeJSONL, strings.NewReader(userRestates))
	if !strings.Contains(strings.Join(got.Questions, "\n"), "why does the relay migration fail on staging?") {
		t.Errorf("a user restatement closed the question: %v", got.Questions)
	}
}

// TestPreCompactWithholdsTokenShapedFilePaths pins the token guard on the
// structured file paths a handoff collects: a tool use whose file_path is
// token-shaped is withheld from the stored handoff and from the compact replay,
// while the clean task still reaches both.
func TestPreCompactWithholdsTokenShapedFilePaths(t *testing.T) {
	dbPath := compactTestDB(t)
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	if memory.RejectSecret("file path", "/repo/"+token+".go") == nil {
		t.Fatal("RejectSecret no longer recognises the fixture token, so the test measures nothing")
	}
	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	writeFile(t, transcript, "{\"type\":\"user\",\"message\":{\"content\":\"fix the relay\"}}\n"+
		"{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{\"file_path\":\"/repo/"+token+".go\"}}]}}\n"+
		"{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{\"file_path\":\"/repo/relay.go\"}}]}}\n")
	var stderr strings.Builder
	runPreCompact(hostevent.Payload{
		HookEventName:  "PreCompact",
		SessionID:      "s1",
		CWD:            "p1",
		TranscriptPath: transcript,
		Contract:       &hostevent.Envelope{Version: hostevent.ContractVersion, Source: string(hostevent.SourceClaudeCode), TranscriptFormat: hostevent.FormatClaudeJSONL},
	}, &stderr)

	read, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h, ok, err := sessionStore(read).HandoffForSession(context.Background(), "p1", "s1", time.Now())
	_ = read.Close()
	if err != nil || !ok {
		t.Fatalf("HandoffForSession = %+v,%v,%v", h, ok, err)
	}
	if strings.Contains(h.Content, token) {
		t.Errorf("stored handoff carries the token:\n%s", h.Content)
	}
	if !strings.Contains(h.Content, "fix the relay") || !strings.Contains(h.Content, "/repo/relay.go") {
		t.Errorf("the clean task or file was dropped with the flagged one:\n%s", h.Content)
	}

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s1", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	if strings.Contains(out.String(), token) {
		t.Errorf("compact session-start carries the token:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "fix the relay") {
		t.Errorf("compact session-start lost the handoff's clean task:\n%s", out.String())
	}
}

// TestPreCompactWithholdsTokenShapedPointerValues pins the token guard on the
// handoff's pointer fields: a token-shaped session id or transcript path is
// withheld from the stored content and columns and from the compact replay,
// and the clean task still reaches both.
func TestPreCompactWithholdsTokenShapedPointerValues(t *testing.T) {
	dbPath := compactTestDB(t)
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	if memory.RejectSecret("session id", token) == nil {
		t.Fatal("RejectSecret no longer recognises the fixture token, so the test measures nothing")
	}
	transcript := filepath.Join(t.TempDir(), token+".jsonl")
	writeFile(t, transcript, "{\"type\":\"user\",\"message\":{\"content\":\"fix the relay\"}}\n")
	var stderr strings.Builder
	runPreCompact(hostevent.Payload{
		HookEventName:  "PreCompact",
		SessionID:      token,
		CWD:            "p1",
		TranscriptPath: transcript,
		Contract:       &hostevent.Envelope{Version: hostevent.ContractVersion, Source: string(hostevent.SourceClaudeCode), TranscriptFormat: hostevent.FormatClaudeJSONL},
	}, &stderr)

	read, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	storedSessionID := handoffSessionKey(token)
	h, ok, err := sessionStore(read).HandoffForSession(context.Background(), "p1", storedSessionID, time.Now())
	_ = read.Close()
	if err != nil || !ok {
		t.Fatalf("HandoffForSession = %+v,%v,%v", h, ok, err)
	}
	if strings.Contains(h.SessionID, token) || strings.Contains(h.Content, token) || strings.Contains(h.TranscriptPath, token) {
		t.Errorf("stored handoff carries the token: session=%q content=%q pointer=%q", h.SessionID, h.Content, h.TranscriptPath)
	}
	if !strings.Contains(h.Content, "fix the relay") {
		t.Errorf("the clean task was dropped with the token-shaped pointer:\n%s", h.Content)
	}

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: token, CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	if strings.Contains(out.String(), token) {
		t.Errorf("compact session-start carries the token:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "fix the relay") {
		t.Errorf("compact session-start lost the handoff's clean task:\n%s", out.String())
	}
}

// TestCompactSessionStartWithholdsAStoredToken pins the replay side: a handoff
// row stored before the token guard (or written directly) has its offending line
// withheld instead of replayed, while clean lines still survive.
func TestCompactSessionStartWithholdsAStoredToken(t *testing.T) {
	dbPath := compactTestDB(t)
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	saveTestHandoff(t, dbPath, "s2", "**Handoff from the session before compaction:**\n"+
		"- Current task: «fix the relay»\n"+
		"- Files in play: `/repo/"+token+".go`\n")

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s2", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	if strings.Contains(out.String(), token) {
		t.Errorf("compact session-start carries the stored token:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "fix the relay") {
		t.Errorf("compact session-start lost the clean task:\n%s", out.String())
	}
}

// TestPreCompactKeepsTwoTokenShapedSessionHandoffsSeparate pins that two
// token-shaped session ids in one project keep distinct handoff rows: the
// shared placeholder must not make one session's pre-compact overwrite the
// other's task and open questions.
func TestPreCompactKeepsTwoTokenShapedSessionHandoffsSeparate(t *testing.T) {
	dbPath := compactTestDB(t)
	tokenA := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	tokenB := "ghp_" + strings.Repeat("b2C3d4E5f6G7", 3) + "BcDe"
	for _, tok := range []string{tokenA, tokenB} {
		if memory.RejectSecret("session id", tok) == nil {
			t.Fatalf("RejectSecret no longer recognises %q, so the test measures nothing", tok)
		}
	}
	run := func(sessionID, task, name string) {
		t.Helper()
		transcript := filepath.Join(t.TempDir(), name)
		writeFile(t, transcript, "{\"type\":\"user\",\"message\":{\"content\":\""+task+"\"}}\n")
		var stderr strings.Builder
		runPreCompact(hostevent.Payload{
			HookEventName:  "PreCompact",
			SessionID:      sessionID,
			CWD:            "p1",
			TranscriptPath: transcript,
			Contract:       &hostevent.Envelope{Version: hostevent.ContractVersion, Source: string(hostevent.SourceClaudeCode), TranscriptFormat: hostevent.FormatClaudeJSONL},
		}, &stderr)
	}
	run(tokenA, "task alpha", "a.jsonl")
	run(tokenB, "task beta", "b.jsonl")

	read, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := read.QueryRowContext(context.Background(), `SELECT count(*) FROM session_handoff WHERE project_id = ?`, "p1").Scan(&rows); err != nil {
		_ = read.Close()
		t.Fatal(err)
	}
	_ = read.Close()
	if rows != 2 {
		t.Errorf("two token-shaped sessions stored %d handoff row(s), want 2", rows)
	}

	for _, tc := range []struct {
		sessionID string
		want      string
		other     string
	}{
		{tokenA, "task alpha", "task beta"},
		{tokenB, "task beta", "task alpha"},
	} {
		var out strings.Builder
		runCompactSessionStart(sessionStartInput{SessionID: tc.sessionID, CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
		got := out.String()
		if strings.Contains(got, tokenA) || strings.Contains(got, tokenB) {
			t.Errorf("compact session-start carries a raw token:\n%s", got)
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("session %q lost its own handoff task %q:\n%s", tc.sessionID, tc.want, got)
		}
		if strings.Contains(got, tc.other) {
			t.Errorf("session %q replayed the other session's task %q:\n%s", tc.sessionID, tc.other, got)
		}
	}
}
