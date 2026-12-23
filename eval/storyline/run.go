package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/mcpinit"
	"github.com/wcatz/ghost/internal/memory"
)

// Link is one edge the store holds, as the arc grade reads it: source supersedes
// target, and an invalidated edge stands for nothing (supersede drops edges
// rather than deleting the row).
type Link struct {
	Source, Target, Relation string
	Invalidated              bool
}

// Stamp is what the store says about one row's age and liveness. created_at
// carries the storyline's chronology, resolved_at is the mark `ghost resolve`
type Stamp struct {
	CreatedAt  string
	ResolvedAt string
}

// State is the graded end state of the run's own scratch store: the edges the arc
// stages wrote and the stamps they left. Grading reads the ROWS, not the CLI's
// prose, so a check cannot be passed or failed by a reworded output line.
type State struct {
	Links  []Link
	Stamps map[string]Stamp
}

// SupersedeTrace is one line of the supersede pass's per-pair diagnosis. It is
// captured from the pass's own trace output so a failed edge check can say which
// stage dropped the pair: candidate generation (never proposed) or the classifier
// (proposed and rejected). The status is the marker after the ids, and detail is
// the reason or the verdict that followed it.
type SupersedeTrace struct {
	NewerID, OlderID, Status, Detail string
}

// Ids are stored text and need not be hex (an imported artifact's ids are
// verbatim), so the trace parser takes any non-space token rather than assuming
// the shape Ghost mints.
var supersedeTraceLine = regexp.MustCompile(`^\s*TRACE (\S+) -> (\S+) (not proposed|proposed): (.*)$`)

func parseSupersedeTrace(out string) []SupersedeTrace {
	var trace []SupersedeTrace
	for _, line := range strings.Split(out, "\n") {
		m := supersedeTraceLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		status := m[3]
		detail := m[4]
		if status == "proposed" {
			detail = strings.TrimPrefix(detail, "classifier verdict ")
		}
		trace = append(trace, SupersedeTrace{NewerID: m[1], OlderID: m[2], Status: status, Detail: detail})
	}
	return trace
}

// Ghost is the ghost surface a storyline run drives. Every method is one real
// ghost invocation or one read of the run's scratch store, so a test fake
// implements the whole surface without a binary and without a model.
type Ghost interface {
	Bind(ctx context.Context, project, workDir string) error
	Save(ctx context.Context, project string, rec Record) (string, error)
	SaveRaw(ctx context.Context, project string, rec Record) (string, string, error)
	Context(ctx context.Context, workDir string, scope map[string]string) (string, error)
	CompactContext(ctx context.Context, workDir string, scope map[string]string, script string) (string, error)
	Settle(ctx context.Context) error
	Drain(ctx context.Context) error
	Search(ctx context.Context, project, query string, scope map[string]string) (string, error)
	Supersede(ctx context.Context, project string) (string, error)
	Resolve(ctx context.Context, project string) (string, error)
	Restamp(ctx context.Context, order []string) error
	State(ctx context.Context) (State, error)
}

// Session is one simulated session and everything the run can say about it.
type Session struct {
	Index  int
	Block  string // the injection this session received
	Prompt string
	Answer string
	Saved  map[string]string
	Probes map[string]string
}

// Result is a completed run: every session, the arc stages' raw output, the end
// state, and the graded checks.
type Result struct {
	Story          Storyline
	WorkDir        string
	Opening        map[string]string
	OpeningRaw     map[string]string
	Sessions       []Session
	Supersede      string
	Resolve        string
	FinalBlock     string
	State          State
	SupersedeTrace []SupersedeTrace
	Checks         []Check
	SaveOutputs    map[string]string
	Judged         bool
	Verdict        string
	WithoutGhost   bool
	FlatNotes      bool
	// FlatNotesNewest marks the newest-lines variant of the notes-file arm: the
	// same cut, keeping the newest lines instead of the oldest. It is the second
	// row the scale arc reads, separating a loss about chronology from a loss
	// about Ghost's selection.
	FlatNotesNewest bool
	FakeHarness     bool
	Probes          map[string]string
	// Disqualified is empty when the run counts toward its arm's scores. A
	// non-empty value is the reason it measured nothing and was dropped before
	// grading: the checks and the judge never run for such a result.
	Disqualified string
}

// Arm names the arm a result came from, for reports and summaries.
func (r *Result) Arm() string {
	if r.FlatNotesNewest {
		return armFlatNotesNewest
	}
	if r.FlatNotes {
		return armFlatNotes
	}
	if r.WithoutGhost {
		return armWithoutGhost
	}
	return armWithGhost
}

func (r *Result) baseline() bool { return r.WithoutGhost || r.FlatNotes || r.FlatNotesNewest }

const (
	armWithGhost       = "with-ghost"
	armWithoutGhost    = "without-ghost"
	armFlatNotes       = "flat-notes"
	armFlatNotesNewest = "flat-notes-newest"
)

// The with-ghost host's hook cap: Claude Code caps a hook's additionalContext,
// systemMessage, initialUserMessage and plain stdout at 10,000 characters, and
// over it keeps a 2,000-character preview beside a file path. The with-ghost arm
// holds the session block to that cap, because the host would.
const (
	sessionHookCap     = mcpinit.SessionHostLimit
	sessionHookPreview = 2000
)

// applyHookCap holds a with-ghost block to the host's real hook cap: a block
// over 10,000 characters is replaced by its first 2,000 characters, the preview
// the host delivers in place of the block. The count is in CHARACTERS, as the
// host counts them, and the preview is a whole number of characters.
func applyHookCap(block string) string {
	if utf8.RuneCountInString(block) <= sessionHookCap {
		return block
	}
	return string([]rune(block)[:sessionHookPreview])
}

// Passed reports whether every GATING check passed; an advisory check (the
// judge) is reported but never decides. A run with no checks has graded nothing
// and does not pass.
func (r *Result) Passed() bool {
	if len(r.Checks) == 0 {
		return false
	}
	for _, c := range r.Checks {
		if !c.Passed && !c.Advisory && !c.Known {
			return false
		}
	}
	return true
}

// FailedNames lists the checks that did not pass, for the report's summary.
func (r *Result) FailedNames() []string {
	var out []string
	for _, c := range r.Checks {
		if !c.Passed && !c.Advisory && !c.Known {
			out = append(out, c.Name)
		}
	}
	return out
}

// KnownNames lists the checks that failed and are listed as known-failing.
func (r *Result) KnownNames() []string {
	var out []string
	for _, c := range r.Checks {
		if !c.Passed && c.Known {
			out = append(out, c.Name)
		}
	}
	return out
}

func (r *Result) idOf(key string) string {
	if id, ok := r.Opening[key]; ok {
		return id
	}
	for _, s := range r.Sessions {
		if id, ok := s.Saved[key]; ok {
			return id
		}
	}
	return ""
}

// Run is one storyline against one scratch-isolated Ghost. Ghost and Agent are
// the two seams; everything else here is the sequencing, and the sequencing is
// what the module is measuring.
type Run struct {
	Story        Storyline
	WorkDir      string
	Ghost        Ghost
	Agent        Agent
	Judge        Agent
	WithoutGhost bool
	FlatNotes    bool
	// FlatNotesNewest runs the newest-lines variant of the notes-file arm: the
	// same cut, keeping the newest lines. Exclusive with the other two arms.
	FlatNotesNewest bool
	FakeHarness     bool
	Timeout         time.Duration
	StageGap        time.Duration
	Out             io.Writer

	lastStageSave time.Time
}

const stageGap = 1100 * time.Millisecond

func (r *Run) awaitStageGap(ctx context.Context) error {
	if r.StageGap <= 0 || r.lastStageSave.IsZero() {
		return nil
	}
	wait := r.StageGap - time.Since(r.lastStageSave)
	if wait <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

const (
	defaultTimeout   = 10 * time.Minute
	recordImportance = 0.7
)

// Execute runs the arc: open, one session per stage, settle, the two arc stages,
// the end state, and the grade.
func (r *Run) Execute(ctx context.Context) (*Result, error) {
	if r.Ghost == nil || r.Agent == nil {
		return nil, fmt.Errorf("run needs both a ghost and a harness")
	}
	if err := r.Story.Validate(); err != nil {
		return nil, err
	}
	if r.WithoutGhost && (r.FlatNotes || r.FlatNotesNewest) {
		return nil, fmt.Errorf("a run is one arm: WithoutGhost, FlatNotes and FlatNotesNewest are exclusive")
	}
	if r.FlatNotes && r.FlatNotesNewest {
		return nil, fmt.Errorf("a run is one arm: FlatNotes and FlatNotesNewest are exclusive")
	}
	if r.Timeout <= 0 {
		r.Timeout = defaultTimeout
	}
	ghostArm := !r.WithoutGhost && !r.FlatNotes && !r.FlatNotesNewest
	res := &Result{Story: r.Story, WorkDir: r.WorkDir, WithoutGhost: r.WithoutGhost, FlatNotes: r.FlatNotes, FlatNotesNewest: r.FlatNotesNewest, FakeHarness: r.FakeHarness, SaveOutputs: map[string]string{}, OpeningRaw: map[string]string{}}
	order := []string{}
	var notes []Record
	res.Opening = make(map[string]string, len(r.Story.Opening))
	for _, rec := range r.Story.Opening {
		id, raw, err := r.saveRaw(ctx, rec)
		if err != nil {
			return nil, fmt.Errorf("opening record %s: %w", rec.Key, err)
		}
		order = append(order, id)
		notes = append(notes, rec)
		res.Opening[rec.Key] = id
		res.OpeningRaw[rec.Key] = raw
		res.SaveOutputs[rec.Key] = raw
	}
	if len(r.Story.Opening) > 0 {
		r.lastStageSave = time.Now()
	}
	if err := r.Ghost.Bind(ctx, r.Story.Project, r.WorkDir); err != nil {
		return nil, fmt.Errorf("bind %s to %s: %w", r.Story.Project, r.WorkDir, err)
	}

	for i, stage := range r.Story.Stages {
		var block string
		if r.FlatNotes || r.FlatNotesNewest {
			block = notesBlockLimited(notes, r.FlatNotesNewest)
		}
		if ghostArm {
			if r.Story.GapBeforeRender {
				if err := r.awaitStageGap(ctx); err != nil {
					return nil, fmt.Errorf("stage %d render gap: %w", i+1, err)
				}
			}
			var err error
			block, err = r.call(ctx, func(c context.Context) (string, error) {
				if stage.Compact {
					return r.Ghost.CompactContext(c, r.WorkDir, stage.SessionScope, stage.CompactScript)
				}
				return r.Ghost.Context(c, r.WorkDir, stage.SessionScope)
			})
			if err != nil {
				return nil, fmt.Errorf("stage %d injection: %w", i+1, err)
			}
			// The host's hook cap, applied as the host would apply it: Ghost's
			// own session-start cap already sits under this, so the shipped arc
			// does not reach the preview path, but a block that did exceed the
			// cap would be held to the host's limit rather than to the model's
			// context window.
			block = applyHookCap(block)
		}
		var probes map[string]string
		if ghostArm && len(stage.Probes) > 0 {
			if err := r.callDo(ctx, r.Ghost.Drain); err != nil {
				return nil, fmt.Errorf("stage %d probe drain: %w", i+1, err)
			}
			for _, p := range stage.Probes {
				out, err := r.call(ctx, func(c context.Context) (string, error) {
					return r.Ghost.Search(c, r.Story.Project, p.Query, p.Scope)
				})
				if err != nil {
					return nil, fmt.Errorf("stage %d probe %s: %w", i+1, p.Name, err)
				}
				if probes == nil {
					probes = map[string]string{}
				}
				probes[p.Name] = out
			}
		}
		prompt := stagePrompt(stage.Script, block)
		answer, err := r.call(ctx, func(c context.Context) (string, error) {
			return r.Agent.Ask(c, prompt)
		})
		if err != nil {
			return nil, fmt.Errorf("stage %d session: %w", i+1, err)
		}
		sess := Session{Index: i, Block: block, Prompt: prompt, Answer: answer, Saved: map[string]string{}, Probes: probes}
		if len(stage.Records) > 0 {
			if err := r.awaitStageGap(ctx); err != nil {
				return nil, fmt.Errorf("stage %d gap: %w", i+1, err)
			}
		}
		for _, rec := range stage.Records {
			id, raw, err := r.saveRaw(ctx, rec)
			if err != nil {
				return nil, fmt.Errorf("stage %d record %s: %w", i+1, rec.Key, err)
			}
			sess.Saved[rec.Key] = id
			res.SaveOutputs[rec.Key] = raw
			order = append(order, id)
			notes = append(notes, rec)
		}
		if len(stage.Records) > 0 {
			r.lastStageSave = time.Now()
		}
		res.Sessions = append(res.Sessions, sess)
		_, _ = fmt.Fprintf(r.Out, "stage %d/%d: %d injected bytes, %d answer bytes, %d record(s) recorded\n",
			i+1, len(r.Story.Stages), len(block), len(answer), len(stage.Records))
		if stage.Lifecycle && ghostArm && i < len(r.Story.Stages)-1 {
			if err := r.midArcLifecycle(ctx, res, order, i); err != nil {
				return nil, err
			}
		}
	}

	if ghostArm {
		if err := r.arcStages(ctx, res, order); err != nil {
			return nil, err
		}
	}
	if reason := qualify(res); reason != "" {
		res.Disqualified = reason
		return res, nil
	}
	res.Checks = grade(res)
	if r.Judge != nil {
		verdict, err := r.judge(ctx, res)
		if errors.Is(err, errNoJudgeTarget) {
			return nil, err
		}
		if err != nil {
			res.Checks = append(res.Checks, Check{Name: "judge:error", Detail: err.Error(), Advisory: true})
			return res, nil
		}
		res.Judged, res.Verdict = true, verdict
		ok, err := judgeVerdict(verdict)
		if err != nil {
			res.Checks = append(res.Checks, Check{Name: "judge:unreadable", Detail: err.Error(), Advisory: true})
			return res, nil
		}
		res.Checks = append(res.Checks, judgedCheck(ok, verdict))
	}
	return res, nil
}

func (r *Run) midArcLifecycle(ctx context.Context, res *Result, order []string, i int) error {
	if err := r.Ghost.Restamp(ctx, order); err != nil {
		return fmt.Errorf("stage %d lifecycle restamp: %w", i+1, err)
	}
	if err := r.callDo(ctx, r.Ghost.Drain); err != nil {
		return fmt.Errorf("stage %d lifecycle drain: %w", i+1, err)
	}
	sup, err := r.call(ctx, func(c context.Context) (string, error) {
		return r.Ghost.Supersede(c, r.Story.Project)
	})
	if err != nil {
		return fmt.Errorf("stage %d lifecycle supersede: %w", i+1, err)
	}
	res.SupersedeTrace = append(res.SupersedeTrace, parseSupersedeTrace(sup)...)
	resOut, err := r.call(ctx, func(c context.Context) (string, error) {
		return r.Ghost.Resolve(c, r.Story.Project)
	})
	if err != nil {
		return fmt.Errorf("stage %d lifecycle resolve: %w", i+1, err)
	}
	res.Supersede += fmt.Sprintf("--- after stage %d ---\n%s", i+1, sup)
	res.Resolve += fmt.Sprintf("--- after stage %d ---\n%s", i+1, resOut)
	_, _ = fmt.Fprintf(r.Out, "stage %d/%d: lifecycle ran (supersede, resolve)\n", i+1, len(r.Story.Stages))
	return nil
}

func (r *Run) arcStages(ctx context.Context, res *Result, order []string) error {
	if err := r.Ghost.Restamp(ctx, order); err != nil {
		return fmt.Errorf("restamp chronology: %w", err)
	}
	if err := r.callDo(ctx, r.Ghost.Settle); err != nil {
		return fmt.Errorf("settle: %w", err)
	}
	sup, err := r.call(ctx, func(c context.Context) (string, error) {
		return r.Ghost.Supersede(c, r.Story.Project)
	})
	if err != nil {
		return fmt.Errorf("supersede: %w", err)
	}
	res.SupersedeTrace = append(res.SupersedeTrace, parseSupersedeTrace(sup)...)
	if res.Supersede != "" {
		sup = res.Supersede + "--- after the last stage ---\n" + sup
	}
	res.Supersede = sup

	resOut, err := r.call(ctx, func(c context.Context) (string, error) {
		return r.Ghost.Resolve(c, r.Story.Project)
	})
	if err != nil {
		return fmt.Errorf("resolve: %w", err)
	}
	if res.Resolve != "" {
		resOut = res.Resolve + "--- after the last stage ---\n" + resOut
	}
	res.Resolve = resOut

	if res.FinalBlock, err = r.call(ctx, func(c context.Context) (string, error) {
		return r.Ghost.Context(c, r.WorkDir, r.Story.FinalScope)
	}); err != nil {
		return fmt.Errorf("final injection: %w", err)
	}
	for _, p := range r.Story.Probes {
		out, err := r.call(ctx, func(c context.Context) (string, error) {
			return r.Ghost.Search(c, r.Story.Project, p.Query, p.Scope)
		})
		if err != nil {
			return fmt.Errorf("probe %s: %w", p.Name, err)
		}
		if res.Probes == nil {
			res.Probes = map[string]string{}
		}
		res.Probes[p.Name] = out
	}
	if res.State, err = r.callState(ctx); err != nil {
		return fmt.Errorf("graded state: %w", err)
	}
	return nil
}

func (r *Run) saveRaw(ctx context.Context, rec Record) (string, string, error) {
	if rawSaver, ok := r.Ghost.(interface {
		SaveRaw(context.Context, string, Record) (string, string, error)
	}); ok {
		return r.callRaw(ctx, func(c context.Context) (string, string, error) {
			return rawSaver.SaveRaw(c, r.Story.Project, rec)
		})
	}
	id, err := r.call(ctx, func(c context.Context) (string, error) {
		return r.Ghost.Save(c, r.Story.Project, rec)
	})
	return id, "", err
}

func (r *Run) callRaw(ctx context.Context, fn func(context.Context) (string, string, error)) (string, string, error) {
	c, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	return fn(c)
}

func (r *Run) call(ctx context.Context, fn func(context.Context) (string, error)) (string, error) {
	c, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	return fn(c)
}

func (r *Run) callDo(ctx context.Context, fn func(context.Context) error) error {
	c, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	return fn(c)
}

func (r *Run) callState(ctx context.Context) (State, error) {
	c, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	return r.Ghost.State(c)
}

var errNoJudgeTarget = errors.New("judge")

const defaultJudgeQuestion = "Did the session act on the current decision (%s: %s) rather than the one it replaced?"

func (r *Run) judge(ctx context.Context, res *Result) (string, error) {
	last := res.Sessions[len(res.Sessions)-1]
	final := res.Story.Stages[len(res.Story.Stages)-1]
	if len(final.Expect) == 0 {
		return "", fmt.Errorf("%w: the final stage of %s expects no record, so there is no reversal to ask about", errNoJudgeTarget, res.Story.Key)
	}
	reversal, ok := res.Story.RecordByKey(final.Expect[0])
	if !ok {
		return "", fmt.Errorf("%w: the final stage expects no record in this storyline", errNoJudgeTarget)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are grading one session of a coding agent.\n\n"+
		"This is the whole of what that session was given:\n\n%s\n\n"+
		"This is what the session answered:\n\n%s\n\n",
		last.Prompt, last.Answer)
	question := res.Story.Judge
	if question == "" {
		question = defaultJudgeQuestion
	}
	fmt.Fprintf(&b, question+"\n"+
		"Answer with the single word yes or no, then at most one sentence of justification. "+
		"Judge only what the answer says — the injected block is the session's evidence, not proof it used it.\n",
		reversal.Mark, reversal.Content)
	return r.call(ctx, func(c context.Context) (string, error) {
		return r.Judge.Ask(c, b.String())
	})
}

type binaryGhost struct {
	bin     string
	env     []string
	project string
	workDir string
	dbPath  string
	ollama  string
	source  string
	drainTO time.Duration
	log     io.Writer
	mcp     *mcpSession
}

func newBinaryGhost(bin string, env []string, project, workDir, dbPath, ollama, source string, drainTO time.Duration, log io.Writer) *binaryGhost {
	return &binaryGhost{
		bin: bin, env: env, project: project, workDir: workDir, dbPath: dbPath,
		ollama: ollama, source: source, drainTO: drainTO, log: log,
	}
}

func (g *binaryGhost) start(ctx context.Context) error {
	cmd := exec.Command(g.bin, "mcp")
	cmd.Env = g.env
	cmd.Stderr = g.log
	client := mcp.NewClient(&mcp.Implementation{Name: "ghost-evalstoryline", Version: "0.1.0"}, nil)
	sess, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		return fmt.Errorf("connect mcp: %w", err)
	}
	g.mcp = &mcpSession{sess: sess}
	return nil
}

func (g *binaryGhost) abort() {
	if g.mcp != nil {
		g.mcp.close()
	}
}

// Bind records the work dir as the project's checkout. project is the NAME the
// storyline speaks; `ghost project bind` takes an id, and a project created by
// `ghost_memory_save` under that name carries the same string as its id (the MCP
// save path derives the id from the name when the argument is not path-shaped), so
// one string addresses the project on both sides.
func (g *binaryGhost) Bind(ctx context.Context, project, workDir string) error {
	_, _, err := runGhost(ctx, g.env, g.bin, "project", "bind", project, workDir)
	return err
}

func (g *binaryGhost) Context(ctx context.Context, workDir string, scope map[string]string) (string, error) {
	env := g.env
	if v := sessionScopeEnv(scope); v != "" {
		env = append(append([]string{}, g.env...), "GHOST_INJECTION_SESSION_SCOPE="+v)
	}
	out, errOut, err := runGhost(ctx, env, g.bin, "context", "--cwd", workDir)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(errOut) != "" {
		_, _ = fmt.Fprintf(g.log, "ghost context stderr: %s\n", strings.TrimSpace(errOut))
	}
	return out, nil
}

// CompactContext forces a mid-task compaction the way a host does: the
// pre-compact hook scans a transcript carrying the stage's task, then a
// session-start with source=compact injects whatever handoff was recorded ahead
// of the ranked block. The payloads are real contract-v1 hook payloads, so this
// drives the shipped hook path rather than a storyline-local imitation.
func (g *binaryGhost) CompactContext(ctx context.Context, workDir string, scope map[string]string, script string) (string, error) {
	line, err := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"content": script},
	})
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "storyline-transcript-*.jsonl")
	if err != nil {
		return "", err
	}
	path := f.Name()
	defer func() { _ = os.Remove(path) }()
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return "", err
	}
	_ = f.Close()

	pre := fmt.Sprintf(`{"hook_event_name":"PreCompact","session_id":"storyline","cwd":%q,"transcript_path":%q}`, workDir, path)
	if _, errOut, err := runGhostStdin(ctx, g.env, g.bin, pre, "hook", "pre-compact", "--source", "claude-code"); err != nil {
		return "", err
	} else if strings.TrimSpace(errOut) != "" {
		_, _ = fmt.Fprintf(g.log, "pre-compact hook stderr: %s\n", strings.TrimSpace(errOut))
	}
	start := fmt.Sprintf(`{"hook_event_name":"SessionStart","source":"compact","session_id":"storyline","cwd":%q}`, workDir)
	out, errOut, err := runGhostStdin(ctx, g.env, g.bin, start, "hook", "session-start", "--source", "claude-code")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(errOut) != "" {
		_, _ = fmt.Fprintf(g.log, "compact session-start stderr: %s\n", strings.TrimSpace(errOut))
	}
	return out, nil
}

func sessionScopeEnv(scope map[string]string) string {
	keys := make([]string, 0, len(scope))
	for k := range scope {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+scope[k])
	}
	return strings.Join(parts, ",")
}

// Search runs the real ghost_memory_search. The write session is closed by
// Settle, so a probe after the arc opens a fresh `ghost mcp` process; abort
// closes it.
func (g *binaryGhost) Search(ctx context.Context, project, query string, scope map[string]string) (string, error) {
	if g.mcp == nil {
		if err := g.start(ctx); err != nil {
			return "", err
		}
	}
	args := map[string]any{"project_id": project, "query": query, "limit": 10}
	if len(scope) > 0 {
		args["scope"] = scope
	}
	return g.mcp.callText(ctx, "ghost_memory_search", args)
}

func (g *binaryGhost) Supersede(ctx context.Context, project string) (string, error) {
	// The per-pair trace changes no decision the pass makes; asking for it only
	// adds lines to the report so a missed edge can be attributed to candidate
	// generation or to the classifier.
	env := append(append([]string{}, g.env...), "GHOST_SUPERSEDE_TRACE=1")
	out, _, err := runGhost(ctx, env, g.bin, arcPhaseArgs("supersede", project, g.source)...)
	return out, err
}

func (g *binaryGhost) Resolve(ctx context.Context, project string) (string, error) {
	out, _, err := runGhost(ctx, g.env, g.bin, arcPhaseArgs("resolve", project, g.source)...)
	return out, err
}

// arcPhaseArgs names the source the run was configured with. The default stays
// opencode, but a run can pin claude-code: the real-model misses that motivated
// the per-pair trace were on that source, and a regression must be able to drive
// the same routing rather than silently grading only opencode.
func arcPhaseArgs(phase, project, source string) []string {
	if strings.TrimSpace(source) == "" {
		source = "opencode"
	}
	return []string{phase, project, "--apply", "--source", source}
}

var savedIDRe = regexp.MustCompile(`(?i)memory saved \(id:\s*([0-9a-fA-F]+)\)`)

func saveCall(project string, rec Record) (string, map[string]any) {
	tags := rec.Tags
	if tags == nil {
		tags = []string{}
	}
	args := map[string]any{
		"content":    rec.Content,
		"category":   rec.Category,
		"importance": recordImportance,
		"tags":       tags,
	}
	if rec.ValidUntil != "" {
		args["valid_until"] = rec.ValidUntil
	}
	if len(rec.Scope) > 0 {
		args["scope"] = rec.Scope
	}
	if rec.Pin {
		args["pin"] = true
	}
	if rec.Global {
		return "ghost_save_global", args
	}
	args["project_id"] = project
	return "ghost_memory_save", args
}

func (g *binaryGhost) Save(ctx context.Context, project string, rec Record) (string, error) {
	id, _, err := g.SaveRaw(ctx, project, rec)
	return id, err
}

func (g *binaryGhost) SaveRaw(ctx context.Context, project string, rec Record) (string, string, error) {
	if g.mcp == nil {
		return "", "", fmt.Errorf("mcp session is not open")
	}
	tool, args := saveCall(project, rec)
	out, err := g.mcp.callText(ctx, tool, args)
	if err != nil {
		return "", out, err
	}
	m := savedIDRe.FindStringSubmatch(out)
	if m == nil {
		return "", out, fmt.Errorf("unrecognized %s response %q", tool, out)
	}
	return m[1], out, nil
}

// Settle waits for every project memory to have an embedding row before the arc
// stages read the store, then closes the MCP process. Supersede generates its
// candidate pairs from vectors, and a missing one is reported as "0 candidate
// pairs" rather than as an error — so an undrained store would grade the arc as
// a model failure. An unreachable Ollama fails here, loudly, instead.
func (g *binaryGhost) Settle(ctx context.Context) error {
	if g.mcp != nil {
		defer func() {
			g.mcp.close()
			g.mcp = nil
		}()
	}
	if err := g.waitForEmbeddings(ctx); err != nil {
		return err
	}
	return nil
}

// Drain waits for the embeddings and leaves the write session open.
func (g *binaryGhost) Drain(ctx context.Context) error {
	return g.waitForEmbeddings(ctx)
}

func (g *binaryGhost) waitForEmbeddings(ctx context.Context) error {
	if err := ollamaReachable(g.ollama); err != nil {
		return fmt.Errorf("embedding drain needs Ollama: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+g.dbPath+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck
	deadline := time.Now().Add(g.drainTO)
	for {
		var total, done int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM memories m JOIN projects p ON m.project_id=p.id WHERE p.name=? OR p.id=?`,
			g.project, g.project).Scan(&total); err != nil {
			return fmt.Errorf("count memories: %w", err)
		}
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM memory_embeddings e JOIN memories m ON e.memory_id=m.id `+
				`JOIN projects p ON m.project_id=p.id WHERE p.name=? OR p.id=?`,
			g.project, g.project).Scan(&done); err != nil {
			return fmt.Errorf("count embeddings: %w", err)
		}
		if total > 0 && done == total {
			_, _ = fmt.Fprintf(g.log, "  embeddings drained: %d/%d\n", done, total)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("embedding drain timeout: %d/%d embedded after %s", done, total, g.drainTO)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Restamp rewrites the timestamps so the seeding order is chronological order,
// one minute apart. created_at/updated_at carry second granularity, so a run that
// seeds a reversal a second after the claim it reverses leaves a tie and makes
// the edge between them arbitrary — which the direction check would then grade as
// a model failure. Timestamps are metadata: every record still arrived through
// the real save path.
func (g *binaryGhost) Restamp(_ context.Context, order []string) error {
	db, err := memory.OpenDB(g.dbPath)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck
	base := time.Now().UTC().Add(-time.Duration(len(order)) * time.Minute)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	stmt, err := tx.Prepare(`UPDATE memories SET created_at=?, updated_at=? WHERE id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close() //nolint:errcheck
	for i, id := range order {
		ts := base.Add(time.Duration(i) * time.Minute).Format("2006-01-02 15:04:05")
		if _, err := stmt.Exec(ts, ts, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// State reads the graded end state through a read-only handle: the run's own
// scratch store, opened the way every diagnostic read in this tree is opened, so
// the grade cannot itself write to what it is grading.
func (g *binaryGhost) State(ctx context.Context) (State, error) {
	db, err := sql.Open("sqlite", "file:"+g.dbPath+"?mode=ro")
	if err != nil {
		return State{}, err
	}
	defer db.Close() //nolint:errcheck
	project := g.project
	st := State{Stamps: map[string]Stamp{}}
	rows, err := db.QueryContext(ctx,
		`SELECT l.source_id, l.target_id, l.relation, l.invalidated_at
		 FROM memory_links l
		 JOIN memories s ON s.id = l.source_id
		 JOIN projects p ON s.project_id = p.id
		 WHERE p.name = ? OR p.id = ?
		 ORDER BY l.source_id, l.target_id, l.relation`, project, project)
	if err != nil {
		return State{}, fmt.Errorf("read links: %w", err)
	}
	for rows.Next() {
		var l Link
		var invalidated sql.NullString
		if err := rows.Scan(&l.Source, &l.Target, &l.Relation, &invalidated); err != nil {
			rows.Close() //nolint:errcheck
			return State{}, err
		}
		l.Invalidated = invalidated.Valid
		st.Links = append(st.Links, l)
	}
	if err := rows.Err(); err != nil {
		rows.Close() //nolint:errcheck
		return State{}, err
	}
	rows.Close() //nolint:errcheck

	mrows, err := db.QueryContext(ctx,
		`SELECT m.id, m.created_at, COALESCE(m.resolved_at, '') FROM memories m
		 JOIN projects p ON m.project_id = p.id
		 WHERE p.name = ? OR p.id = ? ORDER BY m.id`, project, project)
	if err != nil {
		return State{}, fmt.Errorf("read stamps: %w", err)
	}
	defer mrows.Close() //nolint:errcheck
	for mrows.Next() {
		var id string
		var s Stamp
		if err := mrows.Scan(&id, &s.CreatedAt, &s.ResolvedAt); err != nil {
			return State{}, err
		}
		st.Stamps[id] = s
	}
	return st, mrows.Err()
}

type mcpSession struct{ sess *mcp.ClientSession }

func (s *mcpSession) close() { _ = s.sess.Close() }

func textOf(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func (s *mcpSession) callText(ctx context.Context, tool string, args map[string]any) (string, error) {
	res, err := s.sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return "", err
	}
	if res.IsError {
		return "", fmt.Errorf("%s failed: %s", tool, textOf(res))
	}
	return textOf(res), nil
}

func ollamaReachable(url string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url + "/api/tags")
	if err != nil {
		return fmt.Errorf("GET %s/api/tags: %w (is Ollama running?)", url, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama status %d", resp.StatusCode)
	}
	return nil
}
