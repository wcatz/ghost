package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wcatz/ghost/internal/ai"
	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/embedding"
	"github.com/wcatz/ghost/internal/followup"
	"github.com/wcatz/ghost/internal/mcpinit"
	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
	"github.com/wcatz/ghost/internal/resolve"
	"github.com/wcatz/ghost/internal/scratch"
	"github.com/wcatz/ghost/internal/supersede"
)

// lifecycleUsage is the help for the internal `ghost lifecycle` subcommand:
// stderr for its usage error, stdout for -h/--help (see handleHelp).
const lifecycleUsage = `Usage: ghost lifecycle --project <name> [--source <src>]

Internal subcommand spawned by the Stop hook: runs the enabled
auto-consolidation phases — reflect, then resolve, then supersede — for one
project in order, in a single process. Not the normal way to start
maintenance; run ghost reflect <project> (or resolve/supersede) by hand.
A positional project is accepted, but --project takes the next argument
verbatim, so dash-prefixed names work.
`

// lifecycleExecutable is os.Executable, a var so a test can force the
// "locate ghost binary" failure branch without touching the process's own
// executable.
var lifecycleExecutable = os.Executable

// runLifecycle runs the enabled auto-consolidation phases for one project, in
// order, inside a single process: reflect (which rewrites memories), then
// resolve (which stamps resolved_at), then supersede (which links memories).
//
// Each phase is a separate `ghost` child process, so a failure in one phase
// cannot corrupt the next, and a failing phase does not abort the remaining
// ones — the stop hook spawns this detached and never reads its exit status,
// so this log (stderr below) plus the lifecycle-last-failure marker recorded
// at the end of the run — which the next session-start surfaces as an alert —
// are the record. Running them sequentially here is the whole point: spawned
// as three independent processes they raced, and reflect's rewrite could
// replace rows while supersede was classifying them (foreign-key aborts and
// lost resolved_at stamps).
//
// Internal subcommand: not listed in help.
func runLifecycle() int {
	projectName, source, err := parseLifecycleArgs(os.Args[2:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	// _global has no unattended fold (#1846): the stop hook refuses it after
	// resolution, and a manual or scripted `ghost lifecycle` naming it must not
	// be the way around that (#2379). Refused before the lock, the start stamp
	// and any failure marker, so a refused run leaves no file behind.
	if lifecycleOperandIsGlobal(projectName) {
		lifecycleLogf(projectName, "error: lifecycle refuses %s: it has no unattended maintenance; run `ghost maintenance consolidate-global --apply` or `ghost reflect _global --apply` by hand",
			memory.GlobalProjectID)
		return 1
	}

	// The run's opening line, before anything else it writes and before the
	// lock, so even a run the lock turns away has a start its refusal can be
	// matched to. Every later line carries the same project and its own time
	// (lifecycleLine), which is what lets interleaved runs be told apart.
	lifecycleLogf(projectName, "run started pid=%d", os.Getpid())

	// Hold the per-project lifecycle claim for the whole chain. The claim is
	// keyed on the RESOLVED project id, so a manual run by name and a
	// hook-spawned run (which passes the id) contend for the same file. A lock
	// that cannot be evaluated at all is a warning, not a stop: the phases are
	// convergent, and a skipped maintenance run is worse than a rare overlap.
	release, ok, lockErr := mcpinit.AcquireLifecycleLock(projectName)
	switch {
	case lockErr != nil:
		lifecycleLogf(projectName, "warning: could not take the per-project lock (%v); continuing unlocked", lockErr)
	case !ok:
		lifecycleLogf(projectName, "%s", lifecycleLockRefusal(projectName))
		return 0
	}
	defer release()

	// Catch SIGINT/SIGTERM (and SIGHUP on unix, unless it was already ignored)
	// for the rest of the run, exactly as the phase commands do. A signal aimed
	// at this process alone — `kill <pid>`, Ctrl-C on a foreground run, a closed
	// terminal, or a supervisor stopping only this pid — would
	// otherwise take Go's default action and kill the coordinator while its
	// phase, in a process group of its own, kept running and writing; the
	// per-project claim's pid file would then name a dead pid, so the next
	// Stop hook would claim it and start a second chain beside the orphan.
	// Cancelling this root cancels the phase in flight, which delivers the
	// group SIGTERM through the phase's Cancel, and the loop below stops
	// rather than starting the next phase.
	rootCtx, stopSignals := maintenanceContext()
	defer stopSignals()

	cfg, err := config.Load()
	if err != nil {
		lifecycleLogf(projectName, "error: load config: %v", err)
		// A config the coordinator cannot load used to kill the run here,
		// before the failure marker and the start stamp were written, so the
		// next session showed nothing and the stop hook kept spawning one
		// every turn. Record the failure (attributed to whatever the
		// environment still enables, since the file is unreadable) and touch
		// the start stamp so the cooldown holds and the alert surfaces.
		fallback := config.FallbackConfig()
		var phases []string
		if fallback.Reflection.AutoReflect {
			phases = append(phases, "reflect")
		}
		if fallback.Reflection.AutoResolve {
			phases = append(phases, "resolve")
		}
		if fallback.Reflection.AutoSupersede {
			phases = append(phases, "supersede")
		}
		// Written even when no phase is enabled: the marker renders an empty
		// list as "none", and skipping it would leave the next session silent.
		if werr := mcpinit.WriteLifecycleFailure(projectName, phases, fmt.Sprintf("error: load config: %v", err)); werr != nil {
			lifecycleLogf(projectName, "warning: could not record run outcome: %v", werr)
		}
		if terr := mcpinit.TouchLifecycleStart(projectName); terr != nil {
			lifecycleLogf(projectName, "warning: could not record the run start (%v)", terr)
		}
		return 1
	}
	exe, err := lifecycleExecutable()
	if err != nil {
		lifecycleLogf(projectName, "error: locate ghost binary: %v", err)
		return 1
	}

	// Consolidation is only worth an unattended write when a real LLM tier is
	// reachable: without one, reflect's --tier auto would fall through to the
	// Jaccard-only sqlite tier and rewrite every non-manual memory for no
	// quality gain. resolve/supersede have no local fallback, so a missing
	// harness simply makes their phase fail fast and be logged.
	llmOK := ai.NewCLIProviderWithBinaries(cfg.CLI.ClaudeBinary, cfg.CLI.OpenCodeBinary, cfg.CLI.CodexBinary, cfg.CLI.GooseBinary).Available() ||
		ai.NewSourceProviderForSource(source, cfg.CLI.ClaudeBinary, cfg.CLI.OpenCodeBinary, cfg.CLI.CodexBinary, cfg.CLI.GooseBinary).Available()

	reflectSkipped := cfg.Reflection.AutoReflect && !llmOK
	if reflectSkipped {
		lifecycleLogf(projectName, "skipping reflect — no CLI binary available")
	}

	// A reflection.supersede_consensus below the minimum makes the supersede phase
	// run UNGATED, and NOTHING on that phase's own report says so — an ungated
	// pass prints no gate line, so a clamped phase's output is byte-identical to
	// one with no key at all. This is what makes the clamp findable, and it is
	// said here, beside the reflect-skip notice and in the same voice, because
	// this function reports its own preconditions on stderr and that is where the
	// unattended path collects them.
	if cfg.Reflection.AutoSupersede {
		if notice := supersedeConsensusClampNotice(projectName, cfg.Reflection.SupersedeConsensus); notice != "" {
			lifecycleLogf(projectName, "%s", notice)
		}
	}

	// Stale per-invocation scratch dirs from crashed harness children would
	// otherwise accumulate between lifecycles; reap before this run's own
	// children start creating new ones. A reap failure is a warning, not a
	// stop: the phases are the point of this process and they converge.
	if removed, failed, reapErr := scratch.Reap(24 * time.Hour); reapErr != nil {
		lifecycleLogf(projectName, "warning: scratch reap failed: %v", reapErr)
	} else if failed > 0 {
		lifecycleLogf(projectName, "scratch reap removed=%d failed=%d", removed, failed)
	} else {
		lifecycleLogf(projectName, "scratch reap removed=%d", removed)
	}

	// Outcome tracking for the end-of-run marker: a phase that could not run
	// (skipped for want of an LLM backend — the original silent incident) or
	// exited non-zero counts as failed; success counts only phases that
	// actually ran.
	phasesRan := 0
	var failedPhases []string
	var firstPhaseErr string
	recordFailure := func(phase, msg string) {
		failedPhases = append(failedPhases, phase)
		if firstPhaseErr == "" {
			firstPhaseErr = msg
		}
	}
	if reflectSkipped && projectHasConsolidatableInput(projectName) {
		recordFailure("reflect", mcpinit.NoLLMBackendError)
	}

	// Record the START for lifecycle.min_interval (#541): the stop hook reads
	// this stamp to decide whether the next turn's spawn is inside the cooldown.
	//
	// Placed here, after the preconditions above that can exit non-zero — an
	// unlocatable binary — because a run that dies before doing any work must
	// not burn a 30m window.
	//
	// A config file that does not parse is the one deliberate exception: that
	// branch touches this stamp itself, and writes the failure marker, before it
	// returns. The death is then not silent (the next session-start surfaces the
	// marker) and the cooldown holds, so the stop hook does not respawn a run
	// that can only fail the same way on every turn until the config is fixed.
	// A manual `ghost lifecycle` does not consult the cooldown, so the retry
	// after the fix is not blocked.
	//
	// It is NOT conditional on holding the lock. A run turned away because
	// another one holds it has already returned above; this one proceeds, and
	// whether it held the lock or merely failed to take it, it is a real run
	// that the next turn's cooldown should account for. A foreground
	// `ghost lifecycle` writes it too, which is what a user retrying the alert's
	// command wants.
	//
	// Best-effort: a missing stamp only costs one extra spawn.
	if err := mcpinit.TouchLifecycleStart(projectName); err != nil {
		lifecycleLogf(projectName, "warning: could not record the run start (%v)", err)
	}

	// The signal's own record, kept out of the per-phase bookkeeping because it
	// is not a phase's failure. interruptedRunning is the phase the signal
	// caught in flight — it started, so it may be named; interruptedNext is the
	// enabled phase the chain never reached — it did not run, so naming it
	// would claim work that never happened; interruptedTail is the caught
	// phase's output, the only record of what it was doing when it stopped.
	var interruptedRunning, interruptedNext, interruptedTail string

	// The chain itself, with the production escalation's timing. The loop is
	// lifecycleChain.runPhases below, extracted so its wiring — above all the
	// wait between one phase's reaping and the next phase's start — is
	// testable without the production grace period or the production binary.
	chain := &lifecycleChain{
		rootCtx:     rootCtx,
		projectName: projectName,
		exe:         exe,
		source:      source,
		grace:       phaseGracePeriod,
		poll:        phaseGroupPollInterval,
	}
	phasesRan, interruptedRunning, interruptedNext, interruptedTail = chain.runPhases(
		lifecyclePhases(cfg, projectName, llmOK), recordFailure)

	// A signal that stopped the chain is its own outcome rather than a phase's
	// failure, and it is recorded only when something was actually left
	// unfinished. A chain that finished every enabled phase records nothing:
	// every phase ran, so nothing is paused and the success below heals.
	//
	// applyInterrupt returns the run's bookkeeping unchanged when no signal
	// stopped it, and folds the interrupt's outcome into it — the phases the
	// marker names and the one error string it carries — when one did.
	var interruptedRunCause string
	failedPhases, firstPhaseErr, interruptedRunCause = applyInterrupt(
		failedPhases, firstPhaseErr, interruptedRunning, interruptedNext, interruptedTail)

	// Record the outcome durably: any failed phase leaves an atomic
	// lifecycle-last-failure.json marker that the next session-start turns
	// into a visible alert (detached runs otherwise speak only to
	// lifecycle.log); a run where every phase that ran succeeded clears an
	// earlier marker. The per-phase stderr lines above are unchanged — for a
	// foreground run they are already the terminal's visible record.
	if interruptedRunCause != "" {
		if err := mcpinit.WriteLifecycleFailure(projectName, nil, interruptedRunCause); err != nil {
			lifecycleLogf(projectName, "warning: could not record run outcome: %v", err)
		}
	} else if err := mcpinit.FinishLifecycleRun(projectName, phasesRan, failedPhases, firstPhaseErr); err != nil {
		lifecycleLogf(projectName, "warning: could not record run outcome: %v", err)
	}
	// The status says what the marker says. Anything that wrote a failure
	// record (a phase that failed, reflect skipped for want of a backend, a
	// signal that cut the chain short) is 1, so a script or supervisor can tell
	// it from a run that succeeded; a clean run is 0, and so is a run that
	// recorded nothing because it had already finished every enabled phase when
	// the signal landed. The returns for a lock another live run holds and for
	// a config layer that fails to load are above. This is a return and not an
	// exit so the deferred lock release and signal teardown still run.
	if len(failedPhases) > 0 || interruptedRunCause != "" {
		return 1
	}
	return 0
}

// lifecycleOperandIsGlobal reports whether a `ghost lifecycle` operand names
// _global: the literal id, or any operand the store resolves to it (its name,
// for one). A store that cannot be read is not _global as far as this check
// knows, and the run goes on to the lock, which resolves through the same
// store and reports the failure itself.
func lifecycleOperandIsGlobal(projectName string) bool {
	if projectName == memory.GlobalProjectID {
		return true
	}
	dataDir, err := config.DataDirPath()
	if err != nil {
		return false
	}
	db, err := memory.OpenReadDB(filepath.Join(dataDir, "ghost.db"))
	if err != nil {
		return false
	}
	defer db.Close() //nolint:errcheck
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, _, err := memory.NewStore(db, nil).ResolveProject(ctx, projectName)
	return err == nil && id == memory.GlobalProjectID
}

// projectHasConsolidatableInput reports whether projectName has an input the
// reflect phase may consolidate: at least one memory and no more than the
// consolidation bound. Any condition that prevents a confident answer — a
// missing or unreadable store, an unresolved project, a failed count — reports
// true, so the caller keeps its existing failure record rather than treating
// an error as a frozen or over-bound project.
func projectHasConsolidatableInput(projectName string) bool {
	dataDir, err := config.DataDirPath()
	if err != nil {
		return true
	}
	db, err := memory.OpenReadDB(filepath.Join(dataDir, "ghost.db"))
	if err != nil {
		return true
	}
	defer db.Close() //nolint:errcheck
	store := memory.NewStore(db, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A miss is an empty id with a nil error, and counting it would read as a
	// confident zero.
	projectID, _, err := store.ResolveProject(ctx, projectName)
	if err != nil || projectID == "" {
		return true
	}
	count, err := store.CountConsolidatableMemories(ctx, projectID)
	if err != nil {
		return true
	}
	return count > 0 && count <= reflection.MaxConsolidationInput
}

// lifecyclePhaseOutcome is what one phase's iteration decided for the chain.
type lifecyclePhaseOutcome int

const (
	// lifecyclePhaseSucceeded: the phase ran and exited zero.
	lifecyclePhaseSucceeded lifecyclePhaseOutcome = iota
	// lifecyclePhaseFailed: the phase failed; the chain continues.
	lifecyclePhaseFailed
	// lifecyclePhaseInterrupted: a signal caught the phase in flight; the
	// chain stops.
	lifecyclePhaseInterrupted
)

// lifecycleChain is the coordinator's phase loop: the enabled phases in
// order, each a child process in its own process group with its own
// deadline.
//
// The grace period and the poll interval are the chain's own rather than the
// package constants, so a test can drive the loop with a grace short enough
// to watch rather than the production thirty seconds. Everything else about
// the escalation — the group question, the kill, the clock — is the
// production one.
//
// It is extracted from runLifecycle so the loop's wiring is testable: the
// wait between one phase's reaping and the next phase's start is what keeps
// a timed-out phase's group from being overtaken by the next phase, and a
// test of the wait helper alone cannot show that the loop calls it.
type lifecycleChain struct {
	rootCtx     context.Context
	projectName string
	exe         string
	source      string
	grace       time.Duration
	poll        time.Duration

	// The run's bookkeeping, filled by runPhases.
	phasesRan          int
	interruptedRunning string
	interruptedNext    string
	interruptedTail    string
}

// runPhases runs the phases in order and returns the run's bookkeeping: how
// many phases completed, the phase a signal caught in flight, the enabled
// phase the chain never reached, and the caught phase's output.
//
// recordFailure is called for a phase that failed and whose failure the
// chain continues past.
func (c *lifecycleChain) runPhases(phases []lifecyclePhase, recordFailure func(phase, msg string)) (int, string, string, string) {
	for _, ph := range phases {
		// A signal that landed BETWEEN phases stops the chain here. The phase
		// below never started, so it has no failure of its own to record, and
		// starting it under a cancelled context would only spawn a process that
		// dies with "context canceled" — a marker blaming a phase that never
		// ran, which is the misattribution this record is careful about.
		if c.rootCtx.Err() != nil {
			c.interruptedNext = ph.name
			lifecycleLogf(c.projectName, "interrupted before %s; not starting the remaining phases", ph.name)
			break
		}
		outcome := c.runPhase(ph, recordFailure)
		if outcome == lifecyclePhaseInterrupted {
			break
		}
		if outcome == lifecyclePhaseSucceeded {
			c.phasesRan++
		}
	}
	return c.phasesRan, c.interruptedRunning, c.interruptedNext, c.interruptedTail
}

// runPhase runs one phase and reports what the chain should do next.
//
// The phase's group escalation is awaited on EVERY path, through the defer
// below, and one call site is what keeps the three exits — a success, a
// failure, an interrupt — from drifting apart. cmd.Wait returns the moment
// the phase is REAPED, while a member of its group that ignored the SIGTERM
// is still running: the next phase must not start beside that member, and a
// run whose remaining phases finish quickly must not exit before the
// watchdog fires, or the member is left with no sweep and the per-project
// claim released beside it.
func (c *lifecycleChain) runPhase(ph lifecyclePhase, recordFailure func(phase, msg string)) lifecyclePhaseOutcome {
	phaseArgs := append([]string{}, ph.args...)
	if c.source != "" {
		phaseArgs = append(phaseArgs, "--source", c.source)
	}
	// One context per branch, so nothing is created and then abandoned. Each
	// derives from rootCtx, so a signal to the coordinator cancels the phase
	// in flight — the same cancel a deadline causes — and stops the chain.
	var ctx context.Context
	var cancel context.CancelFunc
	if ph.timeout > 0 {
		ctx, cancel = context.WithTimeout(c.rootCtx, ph.timeout)
	} else {
		ctx, cancel = context.WithCancel(c.rootCtx)
	}
	cmd := exec.CommandContext(ctx, c.exe, phaseArgs...)
	// A deadline must not SIGKILL a phase mid-write: the phase runs in its
	// own process group, gets a SIGTERM first — which its own handler turns
	// into the end of each harness it spawned, every one in a group of its
	// own — and only the phase's group is force-killed if it misses the
	// grace period.
	setPhaseProcessGroup(cmd)
	cmd.Cancel = func() error { return terminatePhaseProcess(cmd) }
	// WaitDelay is a backstop for Wait itself; the group-wide escalation is
	// the watchdog below, because WaitDelay would kill only the direct child
	// and leave any other member of the phase's group that ignored SIGTERM
	// orphaned.
	cmd.WaitDelay = c.grace + 5*time.Second
	// Tee into a bounded tail. The child's output still reaches the
	// terminal (and lifecycle.log for a detached run) unchanged — but
	// runErr.Error() alone is "exit status 1", and that is all the marker
	// ever recorded. When a phase dies without saying why, the tail is the
	// only record of what it printed last.
	tail := newPhaseTail(phaseFailureTailMax)
	cmd.Stdout = io.MultiWriter(os.Stdout, tail)
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)

	phaseDone := make(chan struct{})
	var watchdogDone <-chan struct{}
	// Registered first so it runs LAST: the watchdog must be told the phase
	// is over (the defer below) before anything waits for it, or the wait
	// would hold until the deadline instead of returning at once.
	defer func() {
		awaitPhaseSweep(watchdogDone, time.After)
	}()
	defer func() {
		close(phaseDone)
		cancel()
	}()

	start := time.Now()
	// The watchdog is started only once the phase EXISTS: it signals the
	// phase's process group, and a goroutine launched before Start reads
	// cmd.Process while Start is writing it — a race on the one field the
	// kill is decided by. It also cannot have anything to escalate before
	// then, since the deadline's Cancel needs a process to signal.
	runErr := cmd.Start()
	// Whether the phase ever existed. A Start failure is the phase's own
	// failure to record; only a phase that actually STARTED can be the one
	// a signal caught, and a signal that races a failed spawn must not name
	// a phase that never ran.
	phaseStarted := runErr == nil
	if runErr == nil {
		done := make(chan struct{})
		watchdogDone = done
		go func() {
			defer close(done)
			phaseWatchdog(c.rootCtx, ctx, phaseDone, cmd, phaseEscalation{
				grace:          c.grace,
				poll:           c.poll,
				after:          time.After,
				groupInhabited: phaseGroupInhabited,
				kill:           killPhaseProcess,
			})
		}()
		runErr = cmd.Wait()
	}
	// A signal to the coordinator cancels rootCtx, which cancels this
	// phase's context: the phase's Cancel delivers the group SIGTERM, and
	// the wait above returns the context error even for a phase that exits
	// zero. No further phase starts under a cancelled context — the run was
	// asked to stop — and the phase the signal caught is recorded as its own
	// outcome so the next session start surfaces an alert instead of
	// silence.
	if runErr != nil {
		if phaseStarted && c.rootCtx.Err() != nil {
			// The signal caught this phase in flight. It started, so it is
			// the one phase that may be named, and the SIGNAL — not the
			// "context canceled" the cancellation produced — is its cause.
			c.interruptedRunning, c.interruptedTail = ph.name, tail.String()
			lifecycleLogf(c.projectName, "%s interrupted after %s; not starting the remaining phases", ph.name, time.Since(start).Round(time.Second))
			return lifecyclePhaseInterrupted
		}
		// The cause, not the exit status: with no output this becomes
		// "exit 1; argv: ghost reflect --project x --apply; ghost dev"
		// instead of the bare "exit status 1" that made 357 log entries
		// indistinguishable.
		cause := phaseFailureCause(phaseArgs, runErr, tail.String())
		recordFailure(ph.name, cause)
		lifecycleLogf(c.projectName, "%s failed after %s (continuing): %v", ph.name, time.Since(start).Round(time.Second), runErr)
		return lifecyclePhaseFailed
	}
	lifecycleLogf(c.projectName, "%s completed in %s", ph.name, time.Since(start).Round(time.Second))
	// A phase that succeeded while a signal was landing is NOT an
	// interrupted phase: it ran, and the loop's next iteration records the
	// interrupt against the phase it never reached. When it was the last
	// enabled phase, every phase has run and there is nothing left to
	// record at all — the run was cut short after its work was done.
	return lifecyclePhaseSucceeded
}

// phaseSweepTimeout is the backstop on the wait for a phase's escalation.
// The escalation is itself bounded by phaseGracePeriod and returns sooner
// still when the group empties, so this is only a guard against a clock or
// an escalation that never returns — never a second deadline.
const phaseSweepTimeout = phaseGracePeriod + 5*time.Second

// awaitPhaseSweep blocks until the escalation for one phase has returned.
// cmd.Wait returns the moment the phase is REAPED, while a member of its
// group that ignored the SIGTERM is still running, so going on without this
// wait would orphan that member: the next phase would start beside it, and
// if the remaining phases finished quickly the coordinator could exit
// before the watchdog fires, with the per-project claim released beside
// the member. The wait is therefore per phase and unconditional — a
// deadline's escalation owes it exactly as a signal's does — and a phase
// that ended on its own ends its watchdog at once, so waiting for it costs
// a moment rather than the grace.
//
// It returns at once when no phase ever launched an escalation. The bound,
// which the caller supplies as a clock so a test can fire it rather than
// wait, is a backstop and not a second deadline.
func awaitPhaseSweep(done <-chan struct{}, within func(time.Duration) <-chan time.Time) {
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-within(phaseSweepTimeout):
	}
}

// interruptOutcome is what a signal that stopped the lifecycle chain records,
// in one pure function so each shape is testable without a coordinator.
//
// running is the phase that was in flight when the signal landed ("" when the
// chain was between phases or had not started) and next is the enabled phase
// the chain never reached ("" when every enabled phase has run). tail is the
// caught phase's output, the only record of what it was doing when it stopped.
//
// A phase that never started is never NAMED: it did not run, so a failure
// attributed to it would claim work that never happened — the old shape
// recorded "context canceled" against the next phase in line, which blamed a
// phase for a process that was never meaningfully started. The phase the signal
// DID catch is named, because it started and did not finish, and the phase it
// was never reached before travels in the cause alone. ok is false when there is
// nothing to record at all: every enabled phase completed, so the run was not
// cut short in any phase's work and nothing is paused.
func interruptOutcome(running, next, tail string) (phases []string, cause string, ok bool) {
	switch {
	case running != "":
		cause = mcpinit.InterruptedBySignal + " while running " + running
		if t := strings.TrimSpace(tail); t != "" {
			cause += "\n" + t
		}
		return []string{running}, cause, true
	case next != "":
		return nil, mcpinit.InterruptedBySignal + " before " + next, true
	default:
		return nil, "", false
	}
}

// applyInterrupt folds a signal's outcome (see interruptOutcome) into the run's
// failure bookkeeping — the phases_failed list and the marker's single error
// string — and reports the one shape that has to be written directly.
//
// failedPhases and firstPhaseErr are the run's state before the signal; the
// return values are that state after, plus the direct-write cause ("" when
// there is none).
//
// The marker carries ONE error string, and recordFailure keeps the FIRST
// cause, so an interrupt that follows an earlier phase's failure is APPENDED to
// that cause rather than dropped: without this, a phase caught in flight after
// an earlier phase failed would be named in phases_failed while its own cause —
// and the output tail that is the only record of what it was doing — went
// unwritten.
//
// When no phase may be named and nothing failed, the run ITSELF is what the
// interrupt stopped. FinishLifecycleRun reads an empty failure list as a
// successful run — success heals — which would leave that record unwritten and
// clear an earlier one, so the cause is returned for the caller to write
// directly.
func applyInterrupt(failedPhases []string, firstPhaseErr, running, next, tail string) ([]string, string, string) {
	phases, cause, ok := interruptOutcome(running, next, tail)
	if !ok {
		return failedPhases, firstPhaseErr, ""
	}
	if firstPhaseErr != "" {
		firstPhaseErr += "; " + cause
	}
	if len(phases) > 0 {
		failedPhases = append(failedPhases, phases[0])
		if firstPhaseErr == "" {
			firstPhaseErr = cause
		}
		return failedPhases, firstPhaseErr, ""
	}
	if firstPhaseErr == "" {
		return failedPhases, firstPhaseErr, cause
	}
	return failedPhases, firstPhaseErr, ""
}

// parseLifecycleArgs parses the internal lifecycle subcommand's arguments. The
// project comes from --project when given, so a project whose name begins with
// a dash — or is literally "--source" — cannot be misread as a flag: without
// that, the hook's argv realigned and the write phases ran against a different
// project than the one whose pid file was claimed. A lone positional is still
// accepted for manual use, but a bare dash-leading positional is an unknown
// flag (it is indistinguishable from one; use --project for such names). The
// phase subcommands take the same verbatim --project form, so a dash-prefixed
// name round-trips through the whole chain. Anything unexpected is an error
// rather than being ignored, because a silently misparsed project is a
// wrong-project write.
func parseLifecycleArgs(args []string) (project, source string, err error) {
	projectSet, sourceSet := false, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project":
			if projectSet {
				return "", "", fmt.Errorf("--project given more than once")
			}
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--project requires a value")
			}
			if args[i+1] == "" {
				return "", "", fmt.Errorf("--project requires a value")
			}
			project, projectSet = args[i+1], true
			i++
		case "--source":
			if sourceSet {
				return "", "", fmt.Errorf("--source given more than once")
			}
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--source requires a value")
			}
			source, sourceSet = args[i+1], true
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				return "", "", fmt.Errorf("unknown flag %s", memory.RefusalArg("argument", args[i]))
			}
			if projectSet {
				return "", "", fmt.Errorf("unexpected extra argument %s", memory.RefusalArg("project", args[i]))
			}
			project, projectSet = args[i], true
		}
	}
	if !projectSet || project == "" {
		return "", "", fmt.Errorf("--project is required (usage: ghost lifecycle --project <name> [--source <src>])")
	}
	return project, source, nil
}

// maintenanceContext is the root context of a maintenance command that spawns
// CLI harnesses: `ghost reflect`, `ghost resolve`, `ghost supersede` and
// `ghost opencode cleanup-sessions`. Cancelling on SIGINT/SIGTERM, and on unix
// on SIGHUP when it is not already ignored (maintenanceSignals, one per OS), is
// what keeps the harnesses from being orphaned when the process is asked to
// stop or its terminal goes away.
//
// The lifecycle coordinator holds the same root for the length of its phase
// chain: the phases derive their contexts from it, so a signal aimed at the
// coordinator alone cancels the phase in flight — turning into that phase's
// group SIGTERM through its Cancel — rather than letting Go's default action
// kill the coordinator and leave the phase running.
//
// Harness children run in their own process group, so this process's group is
// no longer the umbrella that reaches them: the phase's own deadline (the
// lifecycle phase group signal) and a terminal Ctrl-C would otherwise end this
// process and leave a harness with no deadline of its own, because its context
// lives here. Cancelling this context makes each in-flight harness's own Cancel
// signal its group before this process exits — the harness call is what the
// process is blocked on, so the signal has been delivered by the time the
// cancellation unwinds to the exit. The lifecycle watchdog's group sweep stays
// as the backstop for a command that does not wind down.
func maintenanceContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), maintenanceSignals()...)
}

// consolidationContext bounds a single consolidation call by
// reflection.consolidation_timeout_minutes. It exists because the bound used to
// be a hardcoded 3 minutes, which a large project's prompt hits (the opencode
// backend takes about that long for ~190 memories), and a kill there is fatal
// on the autonomous --require-llm path, which has no fallback tier.
//
// Zero means NO bound: context.WithTimeout(parent, 0) would cancel the call
// immediately, which is the opposite of what "unset" should mean. The caller
// passes config.ReflectionConfig.ConsolidationTimeout, which resolves a
// negative key to the default and clamps an oversized one, so only an explicit
// 0 reaches this branch.
//
// A context with no deadline is not enough for that, because every harness
// client gives a deadline-less context its own per-call default (5 minutes,
// internal/ai defaultTimeout): it cannot tell a caller that removed the bound
// from one that never set it. So the zero branch also marks the context with
// ai.WithoutDefaultBound, and this is the only place that marker is set. Every
// other caller of the clients — resolve, supersede, the ghost_resolve tool —
// keeps the default (or its own deadline, when its context carries one), and a
// positive timeout needs no marker because its
// deadline already wins over the default.
//
// It wraps the whole consolidation, so the LLM tier's one repair turn shares this
// budget rather than getting a deadline of its own: a run that needs the repair
// has what is left of it. That is deliberate — the phase timeout above is the
// bound an operator can raise, and a per-call budget here would let a single
// pass outlive the phase it runs in.
func consolidationContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(ai.WithoutDefaultBound(parent))
	}
	return context.WithTimeout(parent, timeout)
}

// consolidateBounded runs one consolidation under the bound that
// reflection.consolidation_timeout_minutes puts on it and reports the error
// that must stop the run before it applies. The check after the call reads the
// consolidation context, not the maintenance context it derives from: that is
// where the deadline lives, and a bare mechanical tier returns its result
// without ever consulting the context, so an expired bound would otherwise be
// invisible and the pass would be applied and reported as a success.
//
// A context that has ended for either reason is fatal. Cancellation is the
// operator stopping the command; a deadline is the bound this call was given.
// Neither may fall through to a rewrite of the corpus.
func consolidateBounded(ctx context.Context, consolidator reflection.Consolidator, input reflection.ReflectionInput, timeout time.Duration) (reflection.ReflectionResult, error) {
	consolidateCtx, cancel := consolidationContext(ctx, timeout)
	defer cancel()

	result, err := consolidator.Consolidate(consolidateCtx, input)
	if err != nil {
		return reflection.ReflectionResult{}, fmt.Errorf("consolidation failed: %w", err)
	}
	if err := consolidateCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return reflection.ReflectionResult{}, fmt.Errorf("consolidation did not finish within its deadline: %w", err)
		}
		return reflection.ReflectionResult{}, fmt.Errorf("consolidation cancelled: %w", err)
	}
	return result, nil
}

const (
	// phaseGracePeriod is how long a phase has to exit after its deadline's
	// SIGTERM before its whole process group is force-killed.
	phaseGracePeriod = 30 * time.Second

	// phaseGroupPollInterval is how often the escalation re-asks whether the
	// phase's process group is still inhabited while the grace runs. The
	// question is a signal-0 probe, so asking it this often costs nothing, and
	// an "empty" answer is what ends the grace early — the same shape the
	// harness escalation already uses (harnessGracePoll, internal/ai). A phase
	// that exits a moment after the SIGTERM must not hold the coordinator open
	// for the rest of the grace: the loop waits for this escalation to finish
	// before it returns, and a thirty-second exit on every Ctrl-C would be the
	// price of a fixed sleep.
	phaseGroupPollInterval = 50 * time.Millisecond
)

// phaseEscalation is the impure edge of a phase's deadline: the grace period,
// the clock that measures it, how often the group is re-asked while the grace
// runs, the question of whether anything is still in the phase's process group,
// and the signal itself. They are fields so a test can set the boundary where
// the grace is up and the group has emptied at once, rather than waiting for it
// to arrive.
type phaseEscalation struct {
	grace          time.Duration
	poll           time.Duration
	after          func(time.Duration) <-chan time.Time
	groupInhabited func(*exec.Cmd) bool
	kill           func(*exec.Cmd)
}

// phaseWatchdog is the second half of a phase interruption. The phase context's
// Cancel has already asked the phase's whole process group to shut down; this is
// the escalation for a phase that ignored it, and it returns without escalating
// when the phase ends before it is interrupted.
//
// The question it asks before signalling is about the GROUP, not the phase
// process, and the difference is the whole point. cmd.Wait returns the instant
// the direct child is reaped, while another member of the phase's group can
// ignore or slowly handle the signal and survive as an orphan. That orphan is
// the reason killPhaseProcess exists, so "the phase has been waited for" is not
// a reason to stay the escalation; "the group is empty" is. The CLI harnesses
// the phase spawned are not in this group — each runs in a group of its own —
// and the phase's own SIGTERM handling (maintenanceContext, then each harness's
// Cancel) is what ends them, before the phase exits. Asking the group is also what keeps the id safe to
// signal: an empty group is the one whose id belongs to no run here and, on a
// busy machine, can already have been reused. Go's select picks a ready case at
// random, but the phaseDone/ctx.Done choice below no longer decides anything:
// both cases fall through to the interruption test.
//
// rootCtx is the coordinator's own root context, the one a SIGINT/SIGTERM
// cancels (see maintenanceContext). It is a second argument rather than the
// phase context because the phase context alone cannot tell the two cancels
// apart: the phase loop cancels it once the phase has returned, and that cancel
// means the phase ended on its own and has nothing to sweep, while a root
// cancellation is a signal that terminated the phase in flight.
//
// The grace period is a deadline on the KILL, not a sleep: the group is
// re-asked every phaseGroupPollInterval and the escalation returns the moment
// it is empty. That is what makes the loop's wait for it cheap — the loop
// holds this goroutine's return open before it goes on to the next phase or
// releases the per-project claim, so a fixed sleep here would be a fixed
// thirty-second exit on every phase.
func phaseWatchdog(rootCtx, ctx context.Context, phaseDone <-chan struct{}, cmd *exec.Cmd, esc phaseEscalation) {
	// Wait for the deadline or the signal, or for the phase to end first.
	select {
	case <-phaseDone:
	case <-ctx.Done():
	}

	// Only an interruption escalates: the phase's own deadline, or a signal
	// that cancelled the coordinator's root context and so cancelled this
	// phase's context with it. The phase loop also cancels ctx once the phase
	// has returned, and a context the loop cancelled is neither — a phase that
	// ended on its own has nothing to sweep. When the deadline fired, it fired
	// BEFORE the SIGTERM that ends the phase, and a signal cancelled rootCtx
	// before the phase it terminated is reaped, so neither check races the
	// signal that caused it.
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) && rootCtx.Err() == nil {
		return
	}

	// The deadline fired, or a signal cancelled the coordinator's root context.
	// The group has the grace period to empty out on the SIGTERM it was sent,
	// and whatever is still in it when the grace is up is force-killed.
	//
	// The grace is re-asked rather than slept out, because an empty group is
	// the end of the escalation — there is nothing left to signal — and the
	// loop waits for this function to finish before it goes on. A phase that
	// takes the SIGTERM and exits a moment later must therefore cost a
	// moment, not the rest of the grace: the kill is the only
	// thing the grace is a deadline FOR, and a group that has already emptied
	// has no kill to wait for.
	graceUp := esc.after(esc.grace)
	poll := esc.poll
	if poll <= 0 {
		poll = phaseGroupPollInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-graceUp:
			if esc.groupInhabited(cmd) {
				esc.kill(cmd)
			}
			return
		case <-ticker.C:
			if !esc.groupInhabited(cmd) {
				return
			}
		}
	}
}

// lifecyclePhase is one step of the auto-consolidation chain: a ghost
// subcommand, its arguments, and the outer bound on how long it may run. A
// zero timeout means no bound.
type lifecyclePhase struct {
	name    string
	args    []string
	timeout time.Duration
}

// lifecyclePhases returns the enabled phases in execution order: reflect, then
// resolve, then supersede. The order is the contract — consolidation rewrites
// memories, so it has to finish before resolve stamps resolved_at or supersede
// links rows. Reflect is dropped when llmOK is false (no real LLM tier means a
// Jaccard-only rewrite for no quality gain). Extracted from runLifecycle so the
// ordering is unit-testable without spawning processes.
//
// Every phase shares reflection.lifecycle_timeout_minutes, which defaults to a
// generous 60 minutes: unbounded is unsafe because the stop hook keeps one
// per-project PID file keyed to this parent's liveness, so a single hung phase
// would silently disable auto-consolidation for that project until the process
// was killed by hand. The bound is long enough that a legitimately slow pass
// (resolve classifies up to 8 candidates per CLI-harness call, several seconds
// each) completes; set the value to 0 to remove the bound entirely. A negative
// value keeps the default and an oversized one is clamped, both with a warning
// (config.ReflectionConfig.LifecycleTimeout), so neither removes it.
//
// The project is passed to every phase with the explicit --project form (not
// positionally) so a dash-prefixed project name is parsed as a name by the
// phase subcommands rather than as a flag — one uniform emission for all
// projects, dash-leading or not.
func lifecyclePhases(cfg *config.Config, projectName string, llmOK bool) []lifecyclePhase {
	timeout := cfg.Reflection.LifecycleTimeout()
	var phases []lifecyclePhase
	if cfg.Reflection.AutoReflect && llmOK {
		phases = append(phases, lifecyclePhase{"reflect", []string{"reflect", "--project", projectName, "--apply", "--require-llm", "--skip-unchanged"}, timeout})
	}
	if cfg.Reflection.AutoResolve {
		phases = append(phases, lifecyclePhase{"resolve", []string{"resolve", "--project", projectName, "--apply"}, timeout})
	}
	if cfg.Reflection.AutoSupersede {
		args := []string{"supersede", "--project", projectName, "--apply"}
		// The flag is emitted only when the gate is actually on, rather than
		// always with the clamped number: a phase that printed `--consensus 1`
		// would be asserting a gate it is not running, and the parser refuses 1
		// precisely because a gate of one gates on nothing. Omitting it is also
		// what makes the ungated automatic phase byte-identical to the argv this
		// emitted before the key existed.
		//
		// The phase's TIMEOUT is deliberately NOT scaled with N. That bound is a
		// HANG DETECTOR — it exists so a phase that will not finish stops holding
		// the per-project PID claim instead of wedging maintenance until someone
		// kills it by hand — and multiplying it by the work factor makes it N
		// times longer to notice a model that never answers, which is how a hang
		// detector stops being one. The multiplier therefore lands on the operator
		// instead, and the cost of an expired deadline is stated in the three
		// places the key is described.
		if n := supersedePhaseConsensus(cfg); n >= supersede.MinConsensus {
			args = append(args, "--consensus", strconv.Itoa(n))
		}
		phases = append(phases, lifecyclePhase{"supersede", args, timeout})
	}
	return phases
}

// supersedePhaseConsensus is the --consensus the automatic supersede phase runs
// with, clamped into the range the flag accepts.
//
// The clamp is here rather than in the config package so the rule sits with the
// one caller that turns the number into a command line, and so a config value of
// zero or a negative reaches the same ungated pass an operator would get by
// leaving the flag off. Refusing it would fail a phase nobody is watching, hours
// after the typo, with a message about quorum arithmetic; running the ordinary
// pass is the safe reading of a value the operator could not have meant as a
// smaller gate.
//
// A CLAMP IS NOT VISIBLE ON THE PHASE'S OWN REPORT, and this function's callers
// have to say so rather than imply otherwise: `lifecyclePhases` omits the flag
// entirely, the pass runs with Consensus == 1, and supersedeReport prints its
// gate line only when Consensus > 1 — so a clamped phase's stdout is
// byte-identical to a phase with no key at all. What makes it visible instead is
// the notice runLifecycle prints beside its reflect-skip notice, which on the
// unattended path is the phase tail and the lifecycle.log beneath it. That is
// the right place for it: the phase's own report is the thing that cannot say
// it, and the config line that caused it is in a file the operator wrote, so a
// line they can find is worth more than one they would have to know to read.
//
// The boundary is MinConsensus, not 1: below it there is no gate, not a smaller
// one, which is why the flag is omitted rather than emitted as a number the
// parser refuses.
//
// WHY THE DEFAULT IS 3 lives with the key, in config.Reflection.SupersedeConsensus
// — it is that field's value, not a second constant here, and a second copy of a
// tunable is a second place for it to be wrong. Briefly: 3 is the number #779's
// own measurement used, and the only unanimity subset that cleared a bar worth
// automating (0.79 for edges proposed in all three runs against 0.55 over
// distinct proposals and 0.33 for one proposed in a single run), so a lower
// default would be a gate chosen for costing less than the evidence supports.
//
// A value ABOVE MinConsensus is honoured as typed, however large: it costs more
// calls and buys a stricter gate, and a cap would make a number in the config a
// different number from the one written there.
func supersedePhaseConsensus(cfg *config.Config) int {
	n := cfg.Reflection.SupersedeConsensus
	if n < supersede.MinConsensus {
		return 1
	}
	return n
}

// lifecycleLine is one line the coordinator writes, in the shape of the hook's
// cooldown-skip line: an RFC3339 time in UTC, `lifecycle:`, then the project
// the run is for. lifecycle.log is shared by every project's detached chain,
// and two chains that end close together append to it interleaved, so a line
// that names neither its run nor its time cannot be matched to anything.
//
// The project is the run's own operand, which is the session's clone URL about
// as often as a name (#1087), so it goes through memory.RefusalArg like every
// other project operand in this file: an ordinary one quoted, a token-shaped
// one withheld behind a placeholder, an oversized one withheld with its length.
// The quoting also escapes a newline, so the operand cannot split the line.
func lifecycleLine(now time.Time, projectName, msg string) string {
	return fmt.Sprintf("%s lifecycle: project %s: %s\n",
		now.UTC().Format(time.RFC3339), memory.RefusalArg("project", projectName), msg)
}

// lifecycleLogf writes one coordinator line for projectName's run to stderr,
// which the detached path appends to lifecycle.log.
func lifecycleLogf(projectName, format string, args ...any) {
	fmt.Fprint(os.Stderr, lifecycleLine(time.Now(), projectName, fmt.Sprintf(format, args...)))
}

// lifecycleLockRefusal is the message runLifecycle prints, through
// lifecycleLine, when another live run holds the per-project claim, and it
// exists as a function so the operand it names is testable: runLifecycle spawns
// child processes, so the early-return branch is not reachable from a test.
//
// It is a refusal sentence, so its project operand goes through
// `memory.RefusalArg` rather than `%q`: the refusal is printed to stderr, which
// the detached path appends to `lifecycle.log`, and `--project` is the session's
// own clone URL about as often as it is a project name (#1087). RefusalArg is the
// bounded renderer the neighbouring refusals in `internal/mcpinit` already use: an
// ordinary value comes back quoted, a credential-shaped one as the guard's
// placeholder, and a value past `ArgEchoMaxBytes` is withheld with its length
// rather than repeated whole.
func lifecycleLockRefusal(projectName string) string {
	return fmt.Sprintf("another lifecycle is already running for project %s; exiting",
		memory.RefusalArg("project", projectName))
}

// supersedeConsensusClampNotice is the message of the one line
// `ghost lifecycle` prints, through lifecycleLine, when
// reflection.supersede_consensus is below the minimum, and it exists because the
// clamp is otherwise invisible: lifecyclePhases omits --consensus entirely, the
// pass runs with Consensus == 1, and supersedeReport prints its gate line only
// when Consensus > 1 — so a clamped phase's output is byte-identical to a phase
// with no key at all. An operator who typed `supersede_consensus: 0` to be safe
// would get an ungated phase and nothing anywhere saying so.
//
// Empty above the minimum, so the ordinary path is unchanged, and it names the
// project, the key, the value and the boundary: "ran ungated" without them is
// not actionable, and a reader who does not know the minimum cannot tell whether
// their number was off by a little or by an order of magnitude. The boundary is
// supersede.MinConsensus rather than 1 because below it there is no gate at all,
// not a smaller one.
func supersedeConsensusClampNotice(projectName string, n int) string {
	if n >= supersede.MinConsensus {
		return ""
	}
	return fmt.Sprintf("reflection.supersede_consensus is %d, below the minimum of %d — the supersede phase for %s runs UNGATED (one classification pass, no agreement gate)",
		n, supersede.MinConsensus, memory.RefusalArg("project", projectName))
}

// clampReflectMemories applies the shared content cap (memory.MaxContentLen)
// to consolidation output before it reaches the store, so reflection
// proposals obey the same single-cap contract as MCP saves: content over the
// cap is cut at a rune boundary with the explicit truncation marker appended
// instead of being stored silently. Returns how many contents were cut.
func clampReflectMemories(mems []reflection.ReflectMemory) int {
	cut := 0
	for i := range mems {
		if clamped, wasCut := memory.ClampContent(mems[i].Content); wasCut {
			mems[i].Content = clamped
			cut++
		}
	}
	return cut
}

// consolidatable returns the memories reflection may rewrite: non-resolved,
// unpinned, non-manual/non-builtin rows — and, like every other pass reflection
// could reach with a rewrite, NOT a persistent row. ReplaceNonManual preserves
// exactly the excluded set, so this is the input the consolidator sees — and
// therefore the set the skip-unchanged fingerprint must cover.
func consolidatable(mems []memory.Memory) []memory.Memory {
	out := make([]memory.Memory, 0, len(mems))
	for _, m := range mems {
		if !memory.IsConsolidatable(m) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// reflectSkipDecision reports whether a --skip-unchanged run may skip: the
// flag is set on an apply run and the stored fingerprint matches the current
// input. Pure so the decision is testable without a store.
func reflectSkipDecision(skipUnchanged, apply bool, stored, current string) bool {
	return skipUnchanged && apply && stored != "" && stored == current
}

// promotionOutcome is what is knowable about --promote-globals at the moment the
// reduction report is printed.
//
// It is a type rather than a bare count because zero kept is AMBIGUOUS: after an
// apply it means every candidate became a _global row, and before one it means
// nothing has been written at all. Inferring the state from the count produced a
// report that told the operator a promotion "would" happen, printed after the
// write that had already promoted all nine — the same untruth as the note this
// replaced, pointing the other way. A count that is meaningful on its own cannot
// also be the answer to "has this happened yet".
type promotionOutcome struct {
	// applied is whether ApplyReflection has run. False for a dry run, and for the
	// pre-apply report on a run that will apply.
	applied bool
	// kept is how many candidates failed promotion and were written back into the
	// project. Only meaningful once applied.
	kept int
	// retained is how many rows the project holds that the corpus it was handed
	// carried and that are still there, plus the rows the replace wrote. It
	// counts rows rather than proposals because a refused proposal writes none
	// of its own and leaves all of its sources live. Only meaningful once
	// applied AND retainedKnown.
	retained      int
	retainedKnown bool
}

// keptInProject is how many candidates the project still holds. Before the apply
// that is unknowable, so it is 0 and the report labels the count optimistic
// rather than printing a number it cannot stand behind.
func (o promotionOutcome) keptInProject() int {
	if !o.applied {
		return 0
	}
	return o.kept
}

// reflectRetained is how many memories the project ends up holding from one
// applied result: its own project-scoped memories, plus the cross-project
// candidates that did not become _global rows and were written back into the
// project instead. It mirrors applyReflection's own rule rather than restating
// it, so the reduction warning below measures the set the project actually ends
// up with — the count that decides whether a memory survived. Reading
// len(projectMems) alone understates retention by the whole candidate set and
// fires the warning on rounds that lost nothing.
//
// After a write that handed the corpus to a project replace, the caller has
// already read the count off the replace (promotion.retained): the corpus rows
// it left live plus the rows it wrote. A returned candidate is written inside
// that replace, so Retained already counts it. Counting one per proposal also
// got a refused merge wrong — the store writes no row for it and keeps all N of
// its sources, so the project holds N rows where the proposal counted one.
// retainedKnown is false before the write and on a dry run, where the fallbacks
// above still apply.
func reflectRetained(projectMems, globalMems []reflection.ReflectMemory, promoteGlobals bool, promotion promotionOutcome) int {
	if promotion.retainedKnown {
		return promotion.retained
	}
	if promoteGlobals {
		return len(projectMems) + promotion.keptInProject()
	}
	return len(projectMems) + len(globalMems)
}

// reflectPromotionOutcomeAfterApply records the retained row count after an
// apply. When a project replace ran, its Retained already includes rows it left
// live, rows it wrote, and any returned candidate written inside that same
// replace. A global-only apply runs no replace and leaves the consolidatable
// corpus in place; returned candidates were written back into the project.
func reflectPromotionOutcomeAfterApply(promotion promotionOutcome, liveCount, droppedProjectRetained int, replaceRan bool) promotionOutcome {
	if replaceRan {
		promotion.retained = droppedProjectRetained
		promotion.retainedKnown = true
		return promotion
	}
	promotion.retained = liveCount
	promotion.retainedKnown = true
	return promotion
}

// reductionWarnMinInput is the corpus size below which no ratio is reported.
// A 4-memory corpus compressing to 1 is a 75% reduction and says nothing, and
// a warning on nearly every such run is noise. The threshold is 6 for the same
// reason the quality gate's is: the gate's smallest input is gateMinInput = 6,
// so below it the gate judges nothing at all and this is the only signal there
// is — which is exactly when a percentage is worth least.
const reductionWarnMinInput = 6

// reportDisposedClaims prints what the response CLAIMED it disposed of. Nothing
// acts on these claims — an unattended reflect never deletes a memory on the
// model's say-so alone (#549) — so this is the only place a person deciding
// whether to pass --apply can see that the model tried to drop something.
//
// It deliberately does NOT say what became of a claim. The guarded-drop report
// already prints the outcome, and a second opinion about it would be a second
// implementation of the guard's decision waiting to disagree with the first. Read
// the two together: this says what was claimed, that says what was kept or
// deleted.
//
// Whether the claimed replacement survived into the result IS stated, because
// that is a fact about the result rather than an opinion about the guard, and
// because executeOps records Replacement.Text before the post-filters run:
// dropForeignProjectMemories deletes a memory naming a project the input corpus
// never mentioned. Printing a replacement this same run discarded would be the
// one thing a report meant to inform an --apply decision must not do.
//
// It is a function taking a writer rather than an inline loop because runReflect
// exits the process, so the loop is not reachable from a test. The limit is the
// caller's, so `ghost reflect --full` reaches the claim's text as well as the
// proposal list's, and the claim's text goes through displayClaim for the same
// reason the proposal list's does: it is derived from stored text and can carry
// a value a pre-guard row held.
func reportDisposedClaims(w io.Writer, limit int, result reflection.ReflectionResult) {
	if len(result.Replacements) == 0 {
		return
	}
	inResult := make(map[string]bool, len(result.Memories))
	for _, m := range result.Memories {
		inResult[m.Content] = true
	}
	// Discarded on purpose, as everywhere else on this path: a write that fails
	// cannot be reported through the same failed write, and the report lands on
	// the stdout of a dry run a person is reading.
	for _, r := range result.Replacements {
		switch {
		case r.Text == "":
			_, _ = fmt.Fprintln(w, "  Disposed of (model's claim): (no replacement text recorded)")
		case !inResult[r.Text]:
			_, _ = fmt.Fprintf(w, "  Disposed of (model's claim): its replacement is NOT in this result — %s\n",
				displayClaim(r.Text, limit))
		default:
			_, _ = fmt.Fprintf(w, "  Disposed of (model's claim): replaced by %s\n", displayClaim(r.Text, limit))
		}
	}
}

// reportReductionWarning prints the >50% reduction warning when a consolidation
// kept less than half its consolidatable input, and prints nothing otherwise.
//
// It is called exactly once per run, and WHERE depends on what is knowable. A
// dry run writes nothing so nothing can fail, so it reports before the
// (absent) write — and it counts the proposals BEFORE the drop, because the
// drop of a token-shaped proposal happens inside applyReflection and a dry
// run never calls it. A dry run's count can therefore differ from the count
// the apply prints, which counts the proposals that were written. A run that
// applies reports after the write, in BOTH promotion states, because the
// count moves there: the write boundary drops a proposal whose content holds
// a token-shaped value, and a proposal that was never written is not a memory
// the project holds. With promotion ON the count moves for a second reason as
// well — a candidate may fail to become a _global row and land back in the
// project instead. The pre-apply report is skipped rather than printed
// optimistically and corrected, because a candidate set large enough to cross
// the 50% line would otherwise produce a report of a reduction that did not
// happen, followed by silence about it.
//
// It takes the slices rather than two pre-counted numbers so the count it
// reports is derived where it is printed: on the unattended lifecycle path this
// line is the only report of a hard compression, so a wrong count here is a
// warning that fires on rounds which lost nothing, and one that stays silent on
// rounds that lost most of the corpus.
//
// The retained side is reflectRetained, not len(projectMems): with promotion off
// applyReflection folds the cross-project candidates back into the project, so
// they are survivors, and with promotion ON the ones that failed come back the
// same way. The input side is len(live) — manual, builtin, pinned and resolved
// rows are already excluded upstream, and every row left is one ReplaceNonManual
// would delete.
//
// The slices it is handed are the POST-drop ones wherever the count is taken
// after the write, so a proposal the write boundary refused is in neither of
// them: it is not a memory the project holds, and counting it would report a
// corpus that kept more than it did. The store can also refuse a proposal
// after that filter, and it keeps every source row live when it does — so a
// post-write count does not come from the slices at all. promotion.retained is
// the project replace's own record of the corpus rows it left live plus the
// rows it wrote, and it is what makes a refused N-source merge count as N held
// rows rather than the one proposal it never wrote.
func reportReductionWarning(w io.Writer, live []memory.Memory, projectMems, globalMems []reflection.ReflectMemory, promoteGlobals bool, promotion promotionOutcome) {
	if len(live) < reductionWarnMinInput {
		return
	}
	retained := reflectRetained(projectMems, globalMems, promoteGlobals, promotion)
	// Doubled rather than len(live)/2: integer division rounds the half DOWN, so
	// 3 of 7 reads as "at least half" and prints nothing, when 3/7 is a 57%
	// reduction — more than the half the message names. The boundary is only
	// reachable on an odd corpus, which is why it was easy to miss.
	if retained*2 >= len(live) {
		return
	}
	// os.Stderr is best-effort here, as it is for every other report on this
	// path — a write that fails cannot be reported through the same failed write,
	// and on the unattended lifecycle path this stream is the stderr of a
	// detached process nobody reads. The guarded-drop report a few lines above
	// discards its results the same way.
	_, _ = fmt.Fprintf(w, "WARNING: consolidation left %d memories in the project vs %d consolidatable (>50%% reduction)\n",
		retained, len(live))
	if len(globalMems) == 0 {
		return
	}
	// The note states only what is true at this point in the run, and the three
	// states are distinguished by whether the apply has HAPPENED rather than by
	// the kept count. Before it, a candidate is classified global and nothing
	// more; calling them "promoted" there would claim a write that has not
	// occurred, and calling the whole set survivors would be wrong the other way,
	// since a candidate that promotes has left the project. After it, the split is
	// known and a candidate that promoted really did leave the project, so it is
	// not counted as retained and saying otherwise would overstate survival.
	switch {
	case !promoteGlobals:
		_, _ = fmt.Fprintf(w, "  (%d memories classified as global — kept project-scoped; check scope accuracy)\n", len(globalMems))
	case !promotion.applied:
		_, _ = fmt.Fprintf(w, "  (%d memories classified as global — would be promoted to _global on apply; a failed promotion keeps them in the project; check scope accuracy)\n",
			len(globalMems))
	case promotion.kept > 0:
		_, _ = fmt.Fprintf(w, "  (%d memories classified as global — %d promoted to _global, %d could not be and are back in the project; check scope accuracy)\n",
			len(globalMems), len(globalMems)-promotion.kept, promotion.kept)
	default:
		_, _ = fmt.Fprintf(w, "  (%d memories classified as global — all %d promoted to _global; check scope accuracy)\n",
			len(globalMems), len(globalMems))
	}
}

// reflectMaySkip additionally honors the two flags that change what an apply
// DOES rather than what it reads. The input signature describes the project
// corpus, not what was done to it, so neither may inherit a prior default
// apply's unchanged verdict: --promote-globals moves cross-project candidates
// into _global, and --allow-drops deletes the inputs no output referenced
// instead of re-adding them verbatim.
func reflectMaySkip(skipUnchanged, apply, promoteGlobals, allowDrops bool, stored, current string) bool {
	return !promoteGlobals && !allowDrops && reflectSkipDecision(skipUnchanged, apply, stored, current)
}

// maxConsolidationInput is the most consolidatable memories one
// `ghost reflect` rewrites. Every tier rewrites its whole input at once: a
// harness tier is sent all of it as text, and the SQLite floor compares every
// pair (measured on a raw-SQL-seeded store: 1.8s at 2000 rows, 43s at 10000),
// so above the bound a run would either overrun the model's context or stall.
// The value is re-exported from reflection.MaxConsolidationInput; this alias
// stays so the many call sites in this package keep their current name.
const maxConsolidationInput = reflection.MaxConsolidationInput

// consolidationBound decides what `ghost reflect` does with a consolidatable
// set of n memories. At or below maxConsolidationInput it returns "" and the
// run goes on. Above it the run writes nothing, and the line says why and
// what to do:
//
//   - refuse is true for a manual run, which exits 1 with the line on stderr;
//   - refuse is false under --skip-unchanged with --apply, the form the
//     lifecycle phase runs. That run reports a skip on stdout and exits 0, as
//     the unchanged-set skip does. A failure there would leave the lifecycle
//     failure marker on every run, and the session-start alert with it, for a
//     condition no rerun can change.
//
// What to do names only actions that shrink the consolidatable set: a
// resolved memory and an expired session memory removed by a prune are no
// longer in it. When more than maxConsolidationInput consolidatable rows are
// standing-category rows (convention or preference) that are not
// session-retained, neither shrink command can remove enough of them to reach
// the bound, so the sentence names the standing categories and manual
// reduction instead of recommending work that cannot change the bound.
// The project operand renders through lifecycleProjectLabel so a
// token-shaped value is withheld rather than printed. A pure function, because
// runReflect exits the process.
func consolidationBound(projectName string, n int, skipUnchanged, apply bool, standingOverBound ...bool) (line string, refuse bool) {
	if n <= maxConsolidationInput {
		return "", false
	}
	projectLabel := lifecycleProjectLabel(projectName)
	fix := fmt.Sprintf("consolidate it, bring it to at most %d: `ghost resolve <project> --apply` marks resolved-evidence memories and `ghost prune --project <project> --apply` removes expired session ones (pinned, manual and persistent memories do not count)",
		maxConsolidationInput)
	if len(standingOverBound) > 0 && standingOverBound[0] {
		fix = fmt.Sprintf("reduce it to at most %d — more than %d of its consolidatable memories are standing-category rows (`convention`/`preference`) that the retirement and pruning passes leave alone, so delete or pin memories manually — then run `ghost reflect <project> --apply`",
			maxConsolidationInput, maxConsolidationInput)
	}
	if skipUnchanged && apply {
		return fmt.Sprintf("reflect: skipping — project %s has %d consolidatable memories, above the %d limit for a single consolidation; nothing written, and not a failure. To %s\n",
			projectLabel, n, maxConsolidationInput, fix), false
	}
	return fmt.Sprintf("error: project %s has %d consolidatable memories, above the %d limit for a single consolidation — nothing written; to %s\n",
		projectLabel, n, maxConsolidationInput, fix), true
}

// standingOverBoundConsolidatable counts loaded rows that neither shrink
// command can remove, using memory.StandingNotSessionRetained so the Go and
// SQL forms of the predicate have one definition.
func standingOverBoundConsolidatable(mems []memory.Memory) int {
	n := 0
	for _, m := range mems {
		if memory.StandingNotSessionRetained(m.Category, m.Retention) {
			n++
		}
	}
	return n
}

// reflectArgs is one parsed `ghost reflect` invocation.
type reflectArgs struct {
	project        string
	tier           string
	source         string
	apply          bool
	restore        bool
	requireLLM     bool
	allowDrops     bool
	skipUnchanged  bool
	promoteGlobals bool
	// full asks for the whole text of every memory the run reports, instead of
	// the compact preview (#684). It is a display flag and nothing else: the
	// stored text, the content cap and the operations are identical either way,
	// and it is deliberately not on the unattended lifecycle path, whose stdout
	// is an append-only log a longer report would fill for nobody to read.
	full bool
}

// parseReflectArgs parses `ghost reflect`'s arguments (everything after the
// subcommand word). Hand-rolled, matching the historical loop exactly: value
// flags accept both "--flag value" and "--flag=value", unknown flags are
// silently ignored, and exactly one project is named — by --project or by a
// bare positional — because two of them is a command line whose scope is
// ambiguous and last-one-wins would silently rewrite whichever project's
// memories the last spelling happened to name. The caller prints the usage
// block when no project comes out at all. The project may come from --project,
// which takes the NEXT argument verbatim — a dash-leading name such as -x or
// --odd is a name, not a flag — so the lifecycle coordinator can emit one
// uniform form for every project; the positional form is unchanged for manual
// use. A valueless --project (no argument, or an empty --project=) is an error
// rather than a silent fall back to another interpretation. Extracted from
// runReflect so the argv contract is unit-testable without spawning.
func parseReflectArgs(args []string) (reflectArgs, error) {
	p := reflectArgs{tier: "auto"}
	// projectSeen counts OCCURRENCES of a project rather than testing the value
	// for emptiness, and the POSITIONAL sets it too. All three spellings that
	// name the scope — `--project X`, `--project=X` and the positional — ask the
	// same two questions through this one bool, so a project is counted whether
	// it arrived as a flag or as a word: a value test cannot see a second
	// occurrence that is empty, and a guard only the flag arms consult is
	// invisible to a positional, which would make `ghost reflect --project a b`
	// act on b while `ghost reflect b --project a` was refused. The duplicate is
	// asked FIRST, as it is in every other parser that takes a scope; two empty
	// values stop at the first one, because with no first value there is no scope
	// in the command line to be a duplicate of.
	projectSeen := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--project":
			if i+1 >= len(args) {
				return p, errors.New("--project requires a value")
			}
			if projectSeen {
				return p, errors.New("expected exactly one project")
			}
			if args[i+1] == "" {
				return p, errors.New("--project requires a value")
			}
			p.project = args[i+1]
			projectSeen = true
			i++
		case strings.HasPrefix(args[i], "--project="):
			if projectSeen {
				return p, errors.New("expected exactly one project")
			}
			p.project = strings.TrimPrefix(args[i], "--project=")
			if p.project == "" {
				return p, errors.New("--project requires a value")
			}
			projectSeen = true
		case args[i] == "--tier" && i+1 < len(args):
			p.tier = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--tier="):
			p.tier = strings.TrimPrefix(args[i], "--tier=")
		case args[i] == "--apply":
			p.apply = true
		case args[i] == "--restore":
			p.restore = true
		case args[i] == "--require-llm":
			p.requireLLM = true
		case args[i] == "--allow-drops":
			p.allowDrops = true
		case args[i] == "--skip-unchanged":
			p.skipUnchanged = true
		case args[i] == "--full":
			p.full = true
		case args[i] == "--promote-globals":
			p.promoteGlobals = true
		case args[i] == "--source" && i+1 < len(args):
			p.source = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--source="):
			p.source = strings.TrimPrefix(args[i], "--source=")
		case !strings.HasPrefix(args[i], "-"):
			if projectSeen {
				return p, errors.New("expected exactly one project")
			}
			if args[i] == "" {
				return p, errors.New("--project requires a value")
			}
			p.project = args[i]
			projectSeen = true
		}
	}
	return p, nil
}

// reflectTiers is every value `ghost reflect --tier` selects a backend with.
// The removed "haiku" tier is not one of them, but validateReflectSelection
// lets it through so the tier switch keeps answering it with its own
// removal message.
var reflectTiers = []string{"auto", "cli", "opencode", "sqlite"}

// validateReflectSelection refuses a --tier or --source value outside the
// documented sets. Both used to reach the tier switch's "auto" default, where
// an unknown tier skipped the undetectable-caller refusal and an unknown source
// only printed a warning, so a typo ran the SQLite floor and exited 0 — with
// --apply, it rewrote the project's memories. runReflect asks this before the
// store is opened, so a refused value has touched nothing.
//
// Case is exact, as the switch compares it. An empty --source is the flag left
// off (the parser cannot tell `--source=` from no flag), and only the explicit
// value is asked: a detected source comes from ai.DetectSource. A known source
// whose binary is missing is not refused here; that is the documented SQLite
// fallback, or a failure under --require-llm.
func validateReflectSelection(p reflectArgs) error {
	if p.tier != "haiku" && !slices.Contains(reflectTiers, p.tier) {
		return fmt.Errorf("unknown --tier %s (allowed: %s)", memory.RefusalArg("tier", p.tier), strings.Join(reflectTiers, ", "))
	}
	if p.source != "" && !ai.IsKnownSource(p.source) {
		return fmt.Errorf("unknown --source %s (allowed: %s)", memory.RefusalArg("source", p.source), strings.Join(ai.KnownSources(), ", "))
	}
	return nil
}

// reflectProposalLimit is how many bytes of a memory `ghost reflect` prints by
// default. A proposal list is a summary — 120 is a screenful of context per
// memory and a large project has hundreds — and the section that accounts for
// every input id is where a reader looks for detail when a line says something
// surprising. `ghost reflect --full` removes the cut everywhere at once, so the
// compact default and the whole text are one flag apart rather than two modes.
const reflectProposalLimit = 120

// reflectTextLimit resolves --full against one print site's compact default: no
// limit at all under --full, and the site's own default otherwise. It is a
// function rather than a bare `if full` at each site so the flag cannot reach
// some of them and not others, which is the failure mode a display flag spread
// across five call sites has.
func reflectTextLimit(full bool, compact int) int {
	if full {
		return 0
	}
	return compact
}

// reflectUsage is the help for `ghost reflect`: stderr when the project comes
// out empty (a usage error, exit 1), stdout for -h/--help (help is a
// question, not an error, exit 0 — see handleHelp). One text for both, so the
// two can never drift.
const reflectUsage = `Usage: ghost reflect <project> [flags]

Flags:
  --tier string   Consolidation tier: auto, cli, opencode, sqlite (default "auto")
  --apply         Save results (default is dry-run/preview only)
  --restore       Undo the last consolidation from snapshot
  --require-llm   Fail instead of falling back to the Jaccard-only sqlite tier
  --allow-drops   Apply even when memories would be deleted without a merge
  --promote-globals Write cross-project candidates to _global (default: keep them project-scoped)
  --skip-unchanged Skip when the consolidatable set is unchanged since the last
                   applied consolidation (used by the auto lifecycle)
  --full           Print every reported memory whole, instead of truncating it
                   to a compact preview. Display only: the result and the write
                   are identical either way.
  --source string CLI harness for the auto tier: claude-code, opencode, codex,
                   goose, or antigravity (which runs through claude).
                   Defaults to the calling harness (detected from
                   the environment and process ancestry); an undetectable
                   caller is an error. Ignored by explicit --tier cli/opencode/sqlite,
                   though an unknown value is refused under any tier.
  --project string Project name; an alternative to the positional form that
                   takes the next argument verbatim, so dash-prefixed names work.
`

// gatedLLMTier is the consolidator an explicitly-selected LLM backend runs
// through, and it is a named seam because the decision is not the obvious one:
// naming the backend outright used to also opt out of the quality gate, because
// the bare LlmConsolidator is not where the gate lives — that is inside
// reflection.TieredConsolidator, which the `auto` tier has always used. So the
// default and the unattended lifecycle path were bounded while
// `ghost reflect --tier cli --apply` applied a harness answer of any size, and
// eval/cycle, which measures with `--tier opencode --apply`, was grading an
// ungated consolidator while production ran a gated one (issue #549).
//
// The wrapper adds no fallback tier, so the selection still means "exactly this
// backend"; it only makes a too-small answer a failed run, which is the honest
// reading of that request when the answer came back truncated. It is a function
// rather than an inline call because runReflect exits the process, so the tier
// switch is not reachable from a test and the behaviour has to be pinned here.
func gatedLLMTier(c reflection.Consolidator, logger *slog.Logger) reflection.Consolidator {
	return reflection.NewGatedConsolidator(c, logger)
}

// reflectWindowStamp is the consolidation window's stamp: the store's own
// notion of "now", the same clock that writes created_at. It is a seam so
// the command-level same-second test can pin the window to a seeded row's
// second without racing the wall clock; production always uses the store's
// clock.
var reflectWindowStamp = func(ctx context.Context, s *memory.Store) (string, error) {
	return s.CurrentTimestamp(ctx)
}

// runReflect manually triggers memory consolidation for a project.
// Defaults to dry-run (preview only). Use --apply to save results.
// Use --restore to undo the last consolidation from snapshot.
// reflectProjectHeader renders the reflect phase's "Project:" line. Both fields
// consult the secret detector first, because assemble.Label/Token only escape
// line-breaking characters and this line reaches the append-only lifecycle log
// on the detached `ghost lifecycle` path (#1895, #2254).
func reflectProjectHeader(projectName, projectID string) string {
	renderedProjectID := assemble.Token(projectID)
	if placeholder, withheld := memory.TokenGuardPlaceholder("project", projectID); withheld {
		renderedProjectID = placeholder
	}
	return fmt.Sprintf("Project:      %s (%s)", lifecycleProjectLabel(projectName), renderedProjectID)
}

// lifecycleProjectLabel renders a project operand as a line label: the
// guard placeholder when it is token-shaped, otherwise assemble.Label.
func lifecycleProjectLabel(projectName string) string {
	if placeholder, withheld := memory.TokenGuardPlaceholder("project", projectName); withheld {
		return placeholder
	}
	return assemble.Label(projectName)
}

func runReflect() {
	parsed, parseErr := parseReflectArgs(os.Args[2:])
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", parseErr)
		os.Exit(1)
	}
	if err := validateReflectSelection(parsed); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	projectName := parsed.project
	tierValue := parsed.tier
	source := parsed.source
	apply, restore, requireLLM, allowDrops, skipUnchanged := parsed.apply, parsed.restore, parsed.requireLLM, parsed.allowDrops, parsed.skipUnchanged
	if projectName == "" {
		fmt.Fprint(os.Stderr, reflectUsage)
		os.Exit(1)
	}

	cfg, logger, store := bootstrap(os.Stderr, cliLogLevel(), failOnConfig)
	defer store.Close() //nolint:errcheck

	ctx, stopSignals := maintenanceContext()
	defer stopSignals()

	projectID := resolveProjectOrExit(ctx, store, projectName)

	if restore {
		res, err := store.RestoreSnapshot(ctx, projectID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Restored %d memories from snapshot for %s\n", res.Restored, lifecycleProjectLabel(projectName))
		// An undo the snapshot cannot complete is said so, not assumed: a
		// snapshot taken before the retention column recorded no tier, so
		// those rows keep the tier they had rather than the one they were
		// captured at (#1341). Silence here would read as a full revert.
		if res.UncapturedRetention > 0 {
			fmt.Printf("Note: the snapshot predates the retention column: %d rows recorded no tier, so their lifetime was not restored\n",
				res.UncapturedRetention)
		}
		return
	}

	// Unconditional selection refusals stay ahead of the empty-input no-op:
	// these combinations are rejected whatever the project holds.
	if tierValue == "haiku" {
		// Removed: Ghost's memory management no longer calls the Anthropic
		// API. Use --tier auto (default), --tier cli, or --tier opencode.
		fmt.Fprintln(os.Stderr, "error: haiku tier removed — Ghost's memory management no longer calls the Anthropic API; use --tier auto (default) or --tier cli")
		os.Exit(1)
	}
	if tierValue == "sqlite" && requireLLM {
		fmt.Fprintln(os.Stderr, "error: --require-llm conflicts with --tier sqlite")
		os.Exit(1)
	}

	// Decide whether the project has any consolidatable input before selecting
	// or refusing a backend. A project whose live rows are all frozen needs no
	// model, so an unavailable CLI must not fail the run before the no-op is
	// reached. The count is read before loading rows so an over-bound project
	// is still refused from the count alone.
	consolidatableCount, err := store.CountConsolidatableMemories(ctx, projectID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: count consolidatable memories: %v\n", err)
		os.Exit(1)
	}
	if consolidatableCount == 0 {
		existingMemories, err := store.GetAll(ctx, projectID, -1)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: get memories: %v\n", err)
			os.Exit(1)
		}
		live := consolidatable(existingMemories)
		if len(live) == 0 {
			resolvedCount := 0
			for _, m := range existingMemories {
				if m.ResolvedAt != nil {
					resolvedCount++
				}
			}
			if !apply {
				fmt.Println("DRY RUN (use --apply to save results)")
				fmt.Println()
			}
			fmt.Println(reflectProjectHeader(projectName, projectID))
			if resolvedCount > 0 {
				fmt.Printf("Memories:     %d existing (%d resolved, excluded from consolidation)\n", len(existingMemories), resolvedCount)
			} else {
				fmt.Printf("Memories:     %d existing\n", len(existingMemories))
			}
			fmt.Printf("No consolidatable memories for project %s; skipping consolidation (no LLM call).\n", lifecycleProjectLabel(projectName))
			return
		}
	}
	// Check the consolidation bound from the count, before backend selection
	// and without loading row content. An over-bound run writes nothing and
	// needs no model, so, as with the empty-input no-op above, an undetectable
	// caller or an unavailable harness must not turn the lifecycle form's skip
	// into a failure, or a manual run's bound refusal into a backend error
	// (#2372). Materialising every row's full content only to discard it is the
	// cost the bound exists to make cheap; rows are loaded only for a project
	// within the bound.
	boundStandingOver := false
	if consolidatableCount > maxConsolidationInput {
		standingCount, sErr := store.ConsolidatableStandingCount(ctx, projectID)
		if sErr != nil {
			fmt.Fprintf(os.Stderr, "error: inspect consolidatable memories: %v\n", sErr)
			os.Exit(1)
		}
		boundStandingOver = standingCount > maxConsolidationInput
	}
	if line, refuse := consolidationBound(projectName, consolidatableCount, skipUnchanged, apply, boundStandingOver); line != "" {
		if refuse {
			fmt.Fprint(os.Stderr, line)
			os.Exit(1)
		}
		fmt.Print(line)
		return
	}

	// An explicit --source always wins; otherwise the auto tier needs the
	// calling harness so consolidation runs through the session's own
	// configured billing path. This runs after --restore, which is a pure DB
	// undo and must work without any harness. Explicit tiers (cli/opencode/sqlite)
	// select their backend directly and keep working without a detectable
	// caller — in particular the offline sqlite floor stays available from
	// any shell.
	if tierValue == "auto" {
		detected, err := detectPhaseSource(source)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		source = detected
	}

	var consolidator reflection.Consolidator

	// Source-aware auto tier: source is always resolved (explicit --source or
	// detectPhaseSource), so the auto tier runs the same CLI harness that
	// served the session. This lets the stop-hook or cron reflect run through
	// the configured harness, whose authentication and billing Ghost leaves alone.
	if tierValue == "auto" && source != "" {
		sp := ai.NewSourceProviderForSource(source, cfg.CLI.ClaudeBinary, cfg.CLI.OpenCodeBinary, cfg.CLI.CodexBinary, cfg.CLI.GooseBinary)
		if sp.Available() {
			var tiers []reflection.Consolidator
			tiers = append(tiers, reflection.NewNamedConsolidator(sp, sp.Name()))
			if !requireLLM {
				tiers = append(tiers, reflection.NewSQLiteConsolidator())
			}
			consolidator = reflection.NewTieredConsolidator(tiers, logger)
		} else {
			// Falling through silently here hides a misconfiguration: the
			// caller asked for the source-matched backend and would otherwise
			// see no indication that the offline tier was used instead.
			fmt.Fprintf(os.Stderr, "warning: no CLI binary matches source %q; falling through to the auto tier's SQLite floor (or failing under --require-llm)\n", source)
		}
	}

	// If source-aware path above didn't build a consolidator, fall through
	// to the standard tier switch.
	if consolidator == nil {
		switch tierValue {
		case "cli":
			binary := "claude"
			if cfg.CLI.ClaudeBinary != "" {
				binary = cfg.CLI.ClaudeBinary
			}
			if _, err := exec.LookPath(binary); err != nil {
				hint := "set cli.claude_binary"
				if cfg.CLI.ClaudeBinary != "" {
					hint = "check that cli.claude_binary (" + binary + ") is a valid, executable path"
				}
				fmt.Fprintf(os.Stderr, "error: cli tier requires the `%s` binary on PATH (or %s)\n", binary, hint)
				os.Exit(1)
			}
			consolidator = gatedLLMTier(reflection.NewNamedConsolidator(ai.NewCLIClientWithBinary(binary), "cli"), logger)
		case "opencode":
			binary := "opencode"
			if cfg.CLI.OpenCodeBinary != "" {
				binary = cfg.CLI.OpenCodeBinary
			}
			if _, err := exec.LookPath(binary); err != nil {
				hint := "set cli.opencode_binary"
				if cfg.CLI.OpenCodeBinary != "" {
					hint = "check that cli.opencode_binary (" + binary + ") is a valid, executable path"
				}
				fmt.Fprintf(os.Stderr, "error: opencode tier requires the `%s` binary on PATH (or %s)\n", binary, hint)
				os.Exit(1)
			}
			consolidator = gatedLLMTier(reflection.NewNamedConsolidator(ai.NewOpenCodeClientWithBinary(binary), "opencode"), logger)
		case "sqlite":
			consolidator = reflection.NewSQLiteConsolidator()
		default: // "auto"
			// Route through the calling harness resolved by detectPhaseSource
			// (--source or caller detection) — never the old claude-first
			// cascade. The offline SQLite tier is the only fallback;
			// --require-llm is the autonomous-reflect guard and forbids it, so
			// an unavailable harness exits non-zero without touching the DB.
			var tiers []reflection.Consolidator
			if sp := ai.NewSourceProviderForSource(source, cfg.CLI.ClaudeBinary, cfg.CLI.OpenCodeBinary, cfg.CLI.CodexBinary, cfg.CLI.GooseBinary); sp.Available() {
				tiers = append(tiers, reflection.NewNamedConsolidator(sp, sp.Name()))
			}
			if !requireLLM {
				tiers = append(tiers, reflection.NewSQLiteConsolidator())
			}
			consolidator = reflection.NewTieredConsolidator(tiers, logger)
		}
	}

	// Pin the harness model now that the tier/source resolves the harness: the
	// env is read per opencode invocation, so setting it after the consolidator
	// is built but before it runs is safe, and only here can we tell whether
	// the pin actually applies (a pin for a non-opencode harness is inert and
	// warned about above the pin itself).
	reflectHarness := tierValue
	if tierValue == "auto" {
		reflectHarness = source
	}
	applyPhaseModel(cfg.CLI.ModelReflect, reflectHarness)

	if !consolidator.Available(ctx) {
		fmt.Fprintf(os.Stderr, "error: consolidator %q is not available\n", consolidator.Name())
		os.Exit(1)
	}

	if !apply {
		fmt.Println("DRY RUN (use --apply to save results)")
		fmt.Println()
	}
	fmt.Println(reflectProjectHeader(projectName, projectID))
	fmt.Printf("Consolidator: %s\n", consolidator.Name())

	// Captured BEFORE fetching the consolidation input, then handed to
	// ReplaceNonManual: ghost reflect runs as a separate process from the live
	// MCP server, so any non-manual memory saved from this instant on wasn't
	// seen by the consolidator and must survive the replace. Capturing after
	// GetAll would leave a gap where a concurrent save is neither in the
	// snapshot nor recent enough to be preserved.
	consolidatedSince, err := reflectWindowStamp(ctx, store)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: get timestamp: %v\n", err)
		os.Exit(1)
	}
	// Load every memory, not a capped page: ReplaceNonManual replaces the whole
	// non-manual/unpinned/unresolved/non-persistent set for the project, so the
	// input must cover exactly that set. A LIMIT silently dropped the overflow
	// (memories beyond the cap were deleted by the replace but never seen by the
	// consolidator, surviving only in the snapshot), reachable as soon as a
	// project exceeds the cap. GetAll applies no source/pinned/retention filter,
	// so consolidatable below excludes manual, pinned, resolved, and persistent
	// rows — ReplaceNonManual preserves all four and inserts the consolidator
	// output alongside, so feeding them in would duplicate each as a fresh
	// reflection row on every apply (measured for a persistent row: the sqlite
	// tier "passed through (not named)" a keep-forever memory and the replace
	// inserted a project-tier reflection copy beside it).
	existingMemories, err := store.GetAll(ctx, projectID, -1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: get memories: %v\n", err)
		os.Exit(1)
	}
	// Resolved-evidence memories are excluded from consolidation input: ghost
	// resolve de-weighted them and they must survive reflect untouched, not be
	// re-emitted as fresh unresolved duplicates by the consolidator (see issue
	// #318). ReplaceNonManual independently excludes them from its delete, so
	// they are never touched either way.
	live := consolidatable(existingMemories)
	resolvedCount := 0
	for _, m := range existingMemories {
		if m.ResolvedAt != nil {
			resolvedCount++
		}
	}
	if skipUnchanged && apply {
		currentSig := reflection.InputSignature(live)
		storedSig, err := store.GetReflectInputSignature(ctx, projectID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: read reflect signature: %v\n", err)
		} else if reflectMaySkip(skipUnchanged, apply, parsed.promoteGlobals, parsed.allowDrops, storedSig, currentSig) {
			fmt.Printf("reflect: consolidatable set unchanged since the last applied consolidation — skipping (%d memories, no LLM call)\n", len(live))
			return
		}
	}
	// Second bound check, on the rows actually loaded: the count above and this
	// load are separate reads, so a save between them can take a project over
	// the bound. It also covers a disagreement between the SQL predicate and the
	// in-memory filter.
	if line, refuse := consolidationBound(projectName, len(live), skipUnchanged, apply, standingOverBoundConsolidatable(live) > maxConsolidationInput); line != "" {
		if refuse {
			fmt.Fprint(os.Stderr, line)
			os.Exit(1)
		}
		fmt.Print(line)
		return
	}
	currentContext, _ := store.GetLearnedContext(ctx, projectID)

	if resolvedCount > 0 {
		fmt.Printf("Memories:     %d existing (%d resolved, excluded from consolidation)\n", len(existingMemories), resolvedCount)
	} else {
		fmt.Printf("Memories:     %d existing\n", len(existingMemories))
	}
	// A project whose live rows are all frozen (pinned, persistent, manual,
	// builtin or resolved) has nothing to consolidate. Calling the harness
	// with an empty id list cannot succeed — the reader refuses an empty ops
	// array — so the run is a successful no-op that spawns no harness and
	// leaves no failure marker.
	if len(live) == 0 {
		fmt.Printf("No consolidatable memories for project %s; skipping consolidation (no LLM call).\n", lifecycleProjectLabel(projectName))
		return
	}
	fmt.Println("Running consolidation...")

	// Recent git activity and a language hint ground the prompt and give the
	// fabrication guard a set of SHAs that legitimately exist in the repo.
	// Both are best-effort: a project with no recorded path, no repository, or
	// no git binary simply contributes nothing.
	projectPath, _ := store.GetProjectPath(ctx, projectID)
	lastCommits, projectLanguage := reflection.CollectGitContext(projectPath)

	// Known other-project names feed the cross-project contamination guard:
	// consolidation only sees this project's data, so an emitted memory that
	// names another project never mentioned in the input is dropped.
	otherNames, nameErr := store.ListProjectNames(ctx)
	if nameErr != nil {
		fmt.Fprintf(os.Stderr, "warning: list projects for contamination guard: %v\n", nameErr)
	}
	filteredNames := make([]string, 0, len(otherNames))
	for _, n := range otherNames {
		if n != projectName && n != "_global" {
			filteredNames = append(filteredNames, n)
		}
	}

	// One bounded read of the flags an agent has filed against this project's
	// memories, and it FAILS OPEN — consolidation is worth doing without it, so
	// an unreadable store costs the prompt the annotation and nothing else.
	// Reading it here, before the input is built, is what makes it one read per
	// run rather than one per memory.
	//
	// It is deliberately NOT part of InputSignature, so --skip-unchanged still
	// skips a corpus whose only change is that an agent flagged a memory: the
	// gate would otherwise stop skipping on any flagged store, which is a cost
	// this slice would introduce. The flags are an input to the judgement, not a
	// change in the corpus.
	var flags map[string]memory.FlagEvidence
	if ev, evErr := store.FlagsByMemory(ctx, projectID); evErr != nil {
		fmt.Fprintf(os.Stderr, "warning: flag evidence unavailable: %v\n", evErr)
	} else {
		flags = ev
	}

	input := reflection.ReflectionInput{
		ExistingMemories:   live,
		CurrentContext:     currentContext,
		LastCommits:        lastCommits,
		ProjectLanguage:    projectLanguage,
		ProjectName:        projectName,
		OtherProjectNames:  filteredNames,
		Flags:              flags,
		NearDuplicatePairs: memory.NearDuplicatePairs(live),
		// The prompt tells the model what omitting an input costs, and that is
		// the other side of this run's --allow-drops: without it an unreferenced
		// memory is re-added verbatim, with it the memory is deleted.
		AllowDrops: allowDrops,
	}

	// The bound is reflection.consolidation_timeout_minutes, carried by
	// consolidateBounded's own context. A cancelled run must not apply: the
	// tier guard inside a tiered list makes a cancellation fatal there, and
	// consolidateBounded covers the consolidators that are not one — a bare
	// mechanical tier returns a result without ever looking at the context —
	// so neither a command the operator stopped nor a pass that outlived its
	// deadline can rewrite the corpus and exit 0.
	result, err := consolidateBounded(ctx, consolidator, input, cfg.Reflection.ConsolidationTimeout())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	var validMemories []reflection.ReflectMemory
	for _, m := range result.Memories {
		if strings.TrimSpace(m.Content) != "" {
			validMemories = append(validMemories, m)
		}
	}
	result.Memories = validMemories

	fmt.Print(reflectResultLine(result))
	fmt.Println()

	var projectMems, globalMems []reflection.ReflectMemory
	for _, m := range result.Memories {
		if m.Scope == "global" {
			globalMems = append(globalMems, m)
		} else {
			projectMems = append(projectMems, m)
		}
	}

	if len(projectMems) > 0 {
		fmt.Printf("  Project-scoped (%d):\n", len(projectMems))
		for _, m := range projectMems {
			fmt.Printf("    [%s] (%.1f) %s\n", m.Category, m.Importance, displayProposal(m.Content, m.Category, reflectTextLimit(parsed.full, reflectProposalLimit)))
		}
	}
	if len(globalMems) > 0 {
		if parsed.promoteGlobals {
			fmt.Printf("  Global-scoped (%d):\n", len(globalMems))
		} else {
			fmt.Printf("  Cross-project (%d) — kept project-scoped unless --promote-globals:\n", len(globalMems))
		}
		for _, m := range globalMems {
			fmt.Printf("    [%s] (%.1f) %s\n", m.Category, m.Importance, displayProposal(m.Content, m.Category, reflectTextLimit(parsed.full, reflectProposalLimit)))
		}
	}
	fmt.Println()

	if len(result.Memories) == 0 {
		fmt.Println("No memories returned from consolidation.")
		return
	}

	// Drop audit (#337, covering every category since #549): no input memory
	// may be deleted without a merge target. The autonomous phase spawned by
	// lifecyclePhases (`reflect --apply --require-llm`) runs unattended, which
	// is exactly where an unreferenced architecture or decision memory
	// disappears, and the `manual` source excluded below covers none of it:
	// seeds are 'builtin' and agent saves are 'mcp'. Refusing the whole
	// consolidation preserved fidelity but meant a rich project was never
	// consolidated at all (measured: 1 success in 13 attempts on a 220-memory
	// project), so the dropped memories are now retained VERBATIM instead: the
	// zero-loss invariant still holds and the rest of the consolidation
	// applies. Because the retained content is byte-identical to the stored
	// memory, ReplaceNonManual reuses its row and its embedding/links survive
	// (#452). --allow-drops keeps its meaning: accept the deletions.
	guardedDrops := reflection.AuditGuardedDrops(input, result)
	if len(guardedDrops) > 0 {
		fmt.Fprintf(os.Stderr, "WARNING: %d memory(ies) had no surviving merge target:\n", len(guardedDrops))
		for _, d := range guardedDrops {
			fmt.Fprintf(os.Stderr, "  [%s] %s\n", d.Category, displayProposal(d.Content, d.Category, reflectTextLimit(parsed.full, 100)))
		}
		if allowDrops {
			fmt.Fprintf(os.Stderr, "  --allow-drops set: these %d memories will be DELETED\n", len(guardedDrops))
		} else {
			retained := reflection.RetainGuardedDrops(guardedDrops)
			result.Memories = append(result.Memories, retained...)
			projectMems = append(projectMems, retained...)
			fmt.Fprintf(os.Stderr, "  retained %d verbatim — nothing dropped\n", len(retained))
		}
	}

	// One cap for every writer: consolidation output obeys the same
	// memory.MaxContentLen as MCP saves, cut with the same explicit marker,
	// so a reflection proposal can never store content the save path would
	// have refused to store silently.
	if cuts := clampReflectMemories(projectMems) + clampReflectMemories(globalMems); cuts > 0 {
		fmt.Fprintf(os.Stderr, "warning: %d consolidation memory content(s) exceeded the %d-byte cap and were truncated with an explicit marker\n", cuts, memory.MaxContentLen)
	}

	// What became of every input id (#684). Printed here, after the drop guard has
	// run and the cap has been applied and BEFORE the write, so a dry run and an
	// apply read the same and the dry run previews this section exactly. It is
	// the part of the report a person is actually auditing: the result list
	// above says what the corpus became, and this says what became of the rows
	// the run was given, which is the only place a merge is distinguishable from
	// a loss.
	reportInputAccounting(os.Stdout, reflectRun{
		input:      input,
		result:     result,
		guarded:    guardedDrops,
		allowDrops: allowDrops,
		full:       parsed.full,
	})

	// What the response claimed it disposed of, and whether the claimed
	// replacement survived into the result. See reportDisposedClaims.
	reportDisposedClaims(os.Stdout, reflectTextLimit(parsed.full, 80), result)

	// The >50% reduction warning. On the unattended lifecycle path this is the
	// only report of a hard compression, and it goes to the stderr of a process
	// nobody reads while the exit status stays 0 — so the count it prints has to
	// be the one that decides whether a memory survived.
	//
	// A DRY RUN reports it here: it writes nothing, so nothing can fail. It
	// counts the proposals BEFORE the drop, because the drop of a token-shaped
	// proposal happens inside applyReflection, which a dry run never calls, so
	// its count can differ from the count the apply prints. The drop disposition
	// itself is surfaced here so the preview does not hide that --apply will
	// refuse the proposal. An apply reports it after the write instead, in BOTH
	// promotion states, because the count does move there: the write boundary
	// drops a proposal whose content holds a token-shaped value, and a proposal
	// that was never written is not a memory the project holds. Counting the
	// caller's pre-drop lists said the corpus kept more than it did — a round
	// whose every proposal was dropped wrote nothing and still announced a
	// reduction, and a round that kept a third of the corpus after a partial
	// drop reported the pre-drop count, which crossed the line the warning
	// names. The promotion-on branch already reported after the write, from the
	// post-drop sets, for the same reason and one more: a candidate that fails
	// to become a _global row lands back in the project, so a pre-apply count
	// of projectMems alone understates retention by the whole candidate set.
	if !apply {
		dropCredentialProposals(projectMems, globalMems)
		reportReductionWarning(os.Stderr, live, projectMems, globalMems, parsed.promoteGlobals, promotionOutcome{})
		fmt.Println("Dry run complete. Re-run with --apply to save these results.")
		return
	}

	// Cross-project candidates are NOT promoted to _global unless asked.
	//
	// _global is injected into every future session in every project. Even the
	// cautious session-start wording does not make reflection output
	// user-confirmed, so letting a reflection pass write there unattended
	// moved content — potentially summarised from an untrusted repository —
	// straight into every project's shared context with no human in the loop
	// (issue #545). Keeping them project-scoped is
	// still useful and fully reversible, so promotion is now an explicit
	// decision: `ghost reflect --apply --promote-globals`.
	projectForSummary := projectMems
	if !parsed.promoteGlobals && len(globalMems) > 0 {
		projectForSummary = append(append([]reflection.ReflectMemory(nil), projectMems...), globalMems...)
	}

	// One call, one transaction. applyReflection is the store's apply
	// boundary: the project replace, every _global write, and the recovery of
	// any candidate that could not be promoted either commit together or roll
	// back together. Doing the parts here instead — as an earlier revision of
	// this PR did — put two failure windows between them. A crash or a signal
	// after the replace and before promotion left a candidate in neither place,
	// and with promotion OFF every cross-project candidate was deleted from the
	// project by the replace and then written nowhere at all, because promotion
	// returns early and the recovery list was empty. applyReflection folds
	// those candidates back into the project itself when promotion is off.
	// The POST-drop sets, not the caller's pre-drop ones: the summary below counts
	// them, and a partial drop — one good proposal and one credential — has to
	// report only what was written.
	//
	// The corpus this pass READ, carried into the write so a row edited or
	// deleted while the harness was answering is kept as it is and the emission
	// claiming it is dropped rather than overwriting the edit or resurrecting
	// the delete (#1051).
	fed := make([]memory.CorpusRow, 0, len(live))
	for _, m := range live {
		fed = append(fed, memory.CorpusRow{
			ID:         m.ID,
			Content:    m.Content,
			UpdatedAt:  m.UpdatedAt,
			Category:   m.Category,
			Importance: m.Importance,
			Tags:       m.Tags,
		})
	}
	appliedRes, err := applyReflection(ctx, store, projectID, projectMems, globalMems, consolidatedSince, parsed.promoteGlobals, replacedIDsFor(&result), fed)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: save memories: %v\n", err)
		os.Exit(1)
	}
	keptProjectMems := appliedRes.KeptProject
	keptGlobalMems := appliedRes.KeptGlobal
	preserved := appliedRes.Preserved
	promoted := appliedRes.Promoted
	keptMems := appliedRes.KeptMems
	droppedProject := appliedRes.ProjectDropped
	droppedGlobal := appliedRes.GlobalDropped
	deleted := appliedRes.Deleted
	appliedByCategory := appliedRes.AppliedByCategory
	credDropped := appliedRes.CredDropped
	applied := appliedRes.Applied
	// The store's refusals split by reason, and every report below reads one of
	// the two separately. A drop the corpus guard made claims a row that moved,
	// so the report names that row and suppresses the skip fingerprint; an
	// overflow drop is a merge whose decision links do not fit in a source_ref,
	// which no later run can write either — the report names the links and the
	// bound, and the round is still allowed to record its fingerprint (#1228).
	// A scope drop is a merge whose sources' scopes disagree: as permanent as an
	// overflow, so it is reported on its own and does not withhold the
	// fingerprint either (#1492).
	//
	// A proposal held back because its memory was written in the SAME SECOND
	// the window opened is counted apart from the concurrent change (#1745):
	// nothing moved, the refusal is the window's fail-safe and not an edit, and
	// the next pass can apply it. It is still a refusal, so it still withholds
	// the fingerprint — the row it claimed is live and still needs merging.
	refusals := reflectRefusals{
		scopeRefused:  droppedProject.Scope + droppedGlobal.Scope,
		changed:       droppedProject.Changed + droppedGlobal.Changed,
		sameSecond:    droppedProject.SameSecond + droppedGlobal.SameSecond,
		overflowed:    droppedProject.Overflow + droppedGlobal.Overflow,
		overflowLinks: droppedProject.OverflowLinks + droppedGlobal.OverflowLinks,
		credDropped:   credDropped,
		refusalKept:   droppedProject.RefusalKept + droppedGlobal.RefusalKept,
	}
	if promoted > 0 {
		fmt.Printf("Promoted %d/%d global memories\n", promoted, len(globalMems))
	}
	if len(globalMems) > 0 && parsed.promoteGlobals {
		// A partial promotion is reported, never counted as a clean success:
		// the candidate is back in the project, so the count of "kept" is the
		// part that still needs a decision from the operator.
		if len(keptMems) > 0 {
			fmt.Fprintln(os.Stderr, recoveryWarning(len(keptMems), len(globalMems)))
		}
	}

	// Nothing was written, and the reason has to be stated rather than left to
	// inference. Two paths reach here, and both mean the corpus still holds
	// whatever it held. A round whose only proposals held credentials is dropped
	// down to nothing, applyReflection returns without calling the store, and
	// the corpus is byte-identical to what it was. A round where the store
	// refused every emission it was handed (#1051) ran a transaction but wrote
	// nothing either: every proposal claimed a memory that changed or was
	// deleted while the harness was answering, or was held back because its
	// memory was written in the same second the window opened, and those rows
	// were left exactly as they are — this branch is reachable only when that
	// transaction ALSO deleted nothing, so "left exactly as they are" is the
	// store's done work, not a guess at it. In both cases a report that went on
	// to say "Applied" and record the skip fingerprint would be telling the
	// operator the round landed while the value is still in the store, still
	// injected into every later session, and now pinned by a signature that
	// makes --skip-unchanged skip the project forever. That is the worst
	// possible outcome for this control, and it is one branch below the one
	// that is careful.
	//
	// The reduction report is the else branch rather than a second if because the
	// two contradict each other in this case: nothing was written, so the corpus
	// still holds every row it held, and a reduction report would announce a
	// compression that did not happen immediately after the line explaining that
	// every proposal held a credential. #664's condition and its output are
	// untouched in every case that already existed; the only behaviour this adds
	// is in the !applied case, which did not exist before.
	if !applied {
		reportAppliedNothing(os.Stdout, refusals)
	} else {
		// The reduction warning, after the write, for every apply.
		//
		// Two things are knowable only now. A candidate that failed promotion is
		// a row the project still holds, so it counts as retained — the count
		// that decides whether a memory survived, which is the whole point of
		// the line. And the rows a refused proposal leaves live are not the one
		// proposal the caller still holds: the store writes none of it and keeps
		// all of its sources, so the count comes from the replace's own record
		// of what it left live rather than from the proposals. A refused merge
		// counted as one would report a compression that did not happen beside
		// the refusal note saying its sources are still there.
		//
		// Printed even when nothing failed, because the skipped pre-apply report
		// means this run would otherwise say nothing at all about how hard it
		// compressed. The POST-drop sets, like every other report after the
		// apply: the pre-apply report above passes projectMems/globalMems and
		// is right to, it runs before applyReflection, so the kept sets do not
		// exist yet. This one runs after, so a proposal that was dropped for
		// holding a token is in neither list — and passing the caller's pre-drop
		// lists counted it as retained, which is the same miscount this
		// function's own commit set out to fix everywhere else. A partial drop
		// — one good proposal and one credential — has to report only what was
		// written.
		promotion := promotionOutcome{applied: true, kept: len(keptMems)}
		// A project replace is the only caller of the store that hands it the
		// corpus and gets the rows it left live back. With promotion off the
		// cross-project candidates are folded into it, and a reflect of _global
		// folds them too; with promotion on a project proposal is what makes
		// the replace run. A global-only apply runs no replace and consumes
		// nothing, so the project still holds every consolidatable row it held.
		replaceRan := appliedRes.ReplaceRan
		promotion = reflectPromotionOutcomeAfterApply(promotion, len(live), droppedProject.Retained, replaceRan)
		reportReductionWarning(os.Stderr, live, keptProjectMems, keptGlobalMems, parsed.promoteGlobals, promotion)
	}

	// A round that wrote something counts as applied, and that includes a
	// candidate that could not be promoted and was written back into the
	// project: it is a row the project now holds, so it belongs in the count
	// and in the category breakdown, or the summary would report fewer
	// memories than the project actually has.
	//
	// Keying this on the project-memory count alone dropped both the summary
	// and the learned context for a promotion-only round — exactly the round
	// the flag was added for.
	if summary, wrote := writeAppliedReport(os.Stdout, applied, parsed.promoteGlobals, appliedByCategory,
		keptProjectMems, keptGlobalMems, keptMems, projectForSummary, promoted, droppedGlobal.Total(), deleted); wrote {

		// One cap for every writer, learned-context summary included: the
		// consolidator's own output is clamped with the same marker as its
		// memories so the "any Ghost writer" claim on memory.MaxContentLen
		// holds for every field this command writes. This stays outside the
		// project-count guard so an only-global round still records context.
		if learned, learnedCut := memory.ClampContent(result.LearnedContext); learned != "" {
			if learnedCut {
				fmt.Fprintf(os.Stderr, "warning: learned context exceeded the %d-byte content cap and was truncated with an explicit marker\n", memory.MaxContentLen)
			}
			if err := store.UpdateLearnedContext(ctx, projectID, learned, summary); err != nil {
				fmt.Fprintf(os.Stderr, "warning: update learned context: %v\n", err)
			}
		}
	}

	// An overflow drop is reported on its own terms and before the branches
	// below, because it is neither of the two things they are about: no
	// credential was held, and no row changed underneath the pass — the merge
	// simply stood for more decision links than one source_ref can carry. It is
	// also the one refusal a later run cannot act on, which is what the chain
	// below has to notice: re-proposing that merge re-produces the same overflow,
	// so this round stays recordable rather than held open forever (#1228).
	if refusals.overflowed > 0 {
		fmt.Fprintf(os.Stderr, "note: %d emission(s) stood for %d decision link(s) whose joined source_ref would exceed the %d-byte bound, and were dropped with every merged memory left live; the same merge would overflow again, so split it\n", refusals.overflowed, refusals.overflowLinks, memory.MaxSourceRefLen)
	}
	// A scope refusal is reported on its own terms for the same reason: no row
	// moved, and the merge was refused because the scopes its sources carry
	// disagree, which a later run would find again (#1492).
	if refusals.scopeRefused > 0 {
		fmt.Fprintf(os.Stderr, "note: %d merge(s) were refused because their sources' scopes disagree, and every source was left live under its own scope; the same merge would be refused again, so merge them by hand under one scope if they are one fact\n", refusals.scopeRefused)
	}
	// A proposal held back because its memory was written in the same second the
	// window opened is reported on its own terms too: nothing changed, the
	// refusal is the window's fail-safe, and the next pass — a second later —
	// can apply it (#1745).
	if refusals.sameSecond > 0 {
		fmt.Fprintf(os.Stderr, "note: %d proposal(s) were held back because their memories were written in the same second this pass started; run the pass again to apply them\n", refusals.sameSecond)
	}

	actionablePreserved := len(preserved) - refusals.refusalKept
	if actionablePreserved < 0 {
		actionablePreserved = 0
	}
	// A save that raced the LLM round trip is preserved untouched by
	// ReplaceNonManual and is merged by the NEXT reflection. Recording a
	// fingerprint over the post-apply corpus would absorb that survivor and make
	// --skip-unchanged skip the merge, so record nothing when one happened; the
	// next run re-consolidates and merges it.
	//
	// `!applied && overflowedTotal == 0` rather than plain `!applied`: an
	// overflow-only round wrote nothing either, but nothing there is waiting to
	// be consolidated — the merged memories are all live and unchanged, and the
	// proposal that would have folded them cannot be written at all. Holding it
	// open is what re-proposed and dropped the same merge on every later run.
	// A round whose refusals were all scope refusals is the same case (#1492).
	if !applied && refusals.overflowed == 0 && refusals.scopeRefused == 0 {
		// Not "no preserved survivors" — nothing at all was replaced, so the
		// corpus still holds whatever it held. Recording a fingerprint over an
		// unchanged corpus is what would make --skip-unchanged skip this project
		// permanently, which is how a stored credential stops being revisited at
		// all. The round did not happen; it must not be recorded as having.
		fmt.Fprintln(os.Stderr, "note: nothing was written this round, so no skip fingerprint is recorded — the next run will reconsider this project")
	} else if note := reflectPreservedNote(actionablePreserved, refusals); note != "" {
		fmt.Fprintf(os.Stderr, "note: %s\n", note)
	} else if postMemories, err := store.GetAll(ctx, projectID, -1); err != nil {
		fmt.Fprintf(os.Stderr, "warning: record reflect signature: reload memories: %v\n", err)
	} else if err := store.SetReflectInputSignature(ctx, projectID, reflection.InputSignature(consolidatable(postMemories))); err != nil {
		fmt.Fprintf(os.Stderr, "warning: record reflect signature: %v\n", err)
	}
}

// applyPhaseModel pins the opencode harness model for this phase process when
// the config sets one, and warns when the chosen harness cannot honor the pin.
// ai.OpenCodeClient reads GHOST_OPENCODE_MODEL per invocation; each lifecycle
// phase runs as its own process, so setting it here cannot leak across phases.
// An empty config leaves any inherited value alone. harness is the resolved
// CLI-harness token ("opencode", "claude-code", "codex", "goose", or the
// explicit reflect tiers) — a non-empty model with a non-opencode harness is a
// silently-inert pin (claude/codex/goose have no model flag), surfaced once
// here rather than ignored.
func applyPhaseModel(model, harness string) {
	if model == "" {
		return
	}
	_ = os.Setenv("GHOST_OPENCODE_MODEL", model)
	if harness != "" && harness != "opencode" {
		fmt.Fprintf(os.Stderr, "warning: cli.model_* pin %q configured but the %s harness has no model flag; the pin will not apply (only the opencode harness honors model pins)\n", model, harness)
	}
}

// detectCallingSource is the process/env self-detection used when --source is
// absent. It is a package variable so tests can pin the undetected case: the
// test process's own ancestor chain can legitimately contain a harness (running
// `go test` from an opencode session), which would otherwise make that case
// environment-dependent.
var detectCallingSource = ai.DetectSource

// detectPhaseSource resolves the CLI-harness source for reflect/resolve/
// supersede: an explicit --source always wins; otherwise the calling harness is
// detected from the environment and process ancestry. There is no fallback
// cascade — an undetectable caller is an error, because silently classifying
// through a different harness than the session's would use the wrong
// configured billing path and betray the user's routing choice.
func detectPhaseSource(flagSource string) (string, error) {
	if flagSource != "" {
		return flagSource, nil
	}
	source := detectCallingSource()
	if source == "" {
		return "", ai.ErrUndetectableHarness
	}
	fmt.Fprintf(os.Stderr, "ghost: using calling harness %q (detected)\n", source)
	return source, nil
}

// buildClassifyProviderForSource builds the Provider resolve/supersede classify
// through: the CLI harness matching the resolved source. An empty source is an
// error, not a fallback — callers resolve it with detectPhaseSource (--source
// or caller detection). The Anthropic HTTP API no longer exists, so these
// commands only need the source's CLI binary on PATH (or configured via
// cli.*_binary).
func buildClassifyProviderForSource(cfg *config.Config, source string) (ai.Provider, error) {
	if source == "" {
		return nil, ai.ErrUndetectableHarness
	}
	sp := ai.NewSourceProviderForSource(source, cfg.CLI.ClaudeBinary, cfg.CLI.OpenCodeBinary, cfg.CLI.CodexBinary, cfg.CLI.GooseBinary)
	if !sp.Available() {
		return nil, fmt.Errorf("source %q: no CLI binary available", source)
	}
	return sp, nil
}

// supersedePair is one `--withdraw <source-id> <target-id>` pair as it was typed,
// before the refs are resolved. Source is the superseding memory (a
// 'supersedes' edge is written newer→older) and Target the superseded one.
//
// It carries NO relation: `--relation` is one flag applying to every `--withdraw`
// on the command line, so the relation is a property of the REQUEST rather than of
// a pair, and `toWithdrawPairs` is where the two meet. A per-pair field would be
// the shape that lets a request name two relations in one command, and
// `parseSupersedeArgs` cannot express that — so the field would be dead weight
// inviting exactly the ambiguity the single flag exists to prevent.
type supersedePair struct{ source, target string }

// parseSupersedeArgs parses `ghost supersede`'s arguments (everything after
// the subcommand word). Hand-rolled, matching the historical loop exactly:
// value flags accept both "--flag value" and "--flag=value", exactly one
// project is named (by --project or by a bare positional — two of them is a
// command line whose scope is ambiguous, and last-one-wins would silently
// answer for whichever project the last spelling named), a --threshold
// that is not a number in (0, 1] is refused (parseSupersedeThreshold),
// --reassess selects the repair
// pass over the edges already in the graph (issue #686), --withdraw names the
// edges to remove outright, and any other flag is an unknown-flag error (which
// the caller prints and exits on). The project may come from --project, which
// takes the NEXT argument verbatim — a dash-leading name such as -x or --odd is
// a name, not a flag — so the lifecycle coordinator can emit one uniform form
// // for every project; a valueless --project is an error, and so is an empty one —
// `--project "$VAR"` with an unset VAR is a command line that looks scoped and
// is not, and this command writes links and deletes withdrawn edges under it.
// Extracted from runSupersede so the argv contract is unit-testable without
// os.Exit.
//
// --consensus N gates what a pass ACTS ON at N independent classification passes
// over the same pairs, and is off unless typed (one pass, the historical
// behaviour). N below supersede.MinConsensus is refused rather than clamped: a
// gate of 1 runs the pass again and acts on whatever the first answer proposed,
// which is the ungated pass wearing the flag of a safety control, and an operator
// who typed the flag meant to gate something. It applies to the creation pass and
// to --reassess (both of which write or delete graph rows on a model's verdict),
// and is still refused beside --withdraw, which asks no model at all.
//
// --withdraw takes TWO operands and is refused alongside --reassess, for the two
// reasons that are load-bearing rather than stylistic. Its operands are
// consumed by the flag, so they can never be mistaken for the positional
// project — which is the trap a bare-word project makes of any operand this
// parser does not claim, and the reason the pair is read inside the flag's own
// clause instead of being collected as positionals. Neither operand may look
// like a flag, so `--withdraw <id> --apply` is a missing operand rather than a
// pair whose target is the string "--apply": the ids Ghost mints are
// hex(randomblob(16)), so neither a full one nor a prefix of one begins with a
// dash, and that is what makes the leading character usable as the test here.
//
// It is a CLI-ONLY limit, and the resolution half is deliberately wider: an
// imported id is whatever its artifact said (ghost import writes ids verbatim),
// so one beginning with a dash is nameable through `ghost_link_withdraw`, which
// parses no flags, and not from here. That asymmetry is the cost of reading a
// dash as a flag at all, it is loud — the pair is reported as a missing operand
// rather than resolved to the wrong memory — and it is the reason the flag form
// is documented as ids and prefixes of them rather than as "any id".
//
// And a command that re-judged every edge AND removed named ones would have two
// dry-run answers, so the reader is told which of the two repairs they asked for
// twice.
//
// The 1 here is not a default anyone chose for the AUTOMATIC path: that number
// lives in config.Reflection.SupersedeConsensus, whose own comment says why it
// is 3, and this comment deliberately does not restate it — a second copy of a
// tunable is a second place for it to be wrong, and the config field is the one
// the lifecycle phase reads.
// checkSupersedeConsensus refuses a gate below supersede.MinConsensus. It is one
// function rather than a check in each of the two flag arms because the message
// is the contract: both spellings have to refuse identically, and a duplicated
// fmt.Errorf is a sentence a later edit fixes in one arm and forgets in the
// other, which is a silent divergence in an error path nothing else tests.
func checkSupersedeConsensus(n int) error {
	if n < supersede.MinConsensus {
		return fmt.Errorf("--consensus needs at least %d passes (1 would run the pass again and gate on nothing)", supersede.MinConsensus)
	}
	return nil
}

// parseSupersedeThreshold reads a --threshold value and refuses one that is not a
// number in (0, 1]. The threshold is the minimum cosine similarity a neighbour
// needs to become a candidate pair (supersede.SelectCandidates drops a neighbour
// whose score is below it), and every candidate that survives the filters is a
// billed classify call. Cosine lies in [-1, 1], so a threshold of 0 or below
// admits every neighbour however unrelated, and one above 1 admits nothing: the
// pass runs and proposes no pair. Neither is a value an operator means, and a
// value that does not parse (a typo, a decimal comma) used to be dropped in
// favour of the 0.80 default, so the pass ran at a threshold nobody typed.
//
// The check is written as "inside the range" rather than "outside it" so NaN,
// which every comparison answers false for, is refused rather than admitted:
// `score < NaN` is false, so a NaN threshold would filter nothing. It is applied
// after the float32 conversion, so a value too small for float32 (1e-50 rounds
// to 0) is judged by what the pass would actually compare against. One function
// for both spellings, for the reason checkSupersedeConsensus gives. The operand
// is echoed through memory.RefusalArg, as every refusal that repeats caller
// text is.
func parseSupersedeThreshold(raw string) (float32, error) {
	v, err := strconv.ParseFloat(raw, 32)
	t := float32(v)
	if err != nil || !(t > 0 && t <= 1) {
		return 0, fmt.Errorf("--threshold needs a cosine similarity in (0, 1], e.g. 0.85: got %s", memory.RefusalArg("threshold", raw))
	}
	return t, nil
}

func parseSupersedeArgs(args []string) (project, source string, apply, reassess bool, threshold float32, consensus int, withdraw []supersedePair, relation string, err error) {
	threshold = 0.80 // supersession candidates are the SAME fact — tighter than the 0.70 'related' floor
	consensus = 1    // one pass: the flag is off until it is typed
	// relationSeen is what tells "the operator typed --relation with an empty
	// value" from "the operator did not type it", and the empty `relation` string
	// cannot: it is the auto-select value. One bool for BOTH spellings, so the
	// refusal cannot be satisfied by choosing the other one — which is what a check
	// living in only the `--relation=` arm did, leaving `--relation "$VAR"` with an
	// unset VAR silently meaning auto-select on exactly the pair the flag exists to
	// disambiguate.
	relationSeen := false
	// projectSeen counts OCCURRENCES of a project rather than testing the value
	// for emptiness, and the POSITIONAL sets it too. Both flag spellings and the
	// bare word ask the same two questions through this one bool, so a project is
	// counted whether it arrived as a flag or as an operand: a value test cannot
	// see a second occurrence that is empty, and a guard only the flag arms
	// consult is invisible to an operand, which would make
	// `ghost supersede --project a b` answer for b while
	// `ghost supersede b --project a` was refused. That matters more here than
	// anywhere else: this command writes supersedes/causes links and, with
	// --withdraw --apply, DELETES edges, so a command line naming the scope
	// twice must not be answered for whichever project the operand happened to
	// name. The duplicate is asked FIRST, as it is in every other parser that
	// takes a scope; two empty values stop at the first one, because with no
	// first value there is no scope in the command line to be a duplicate of.
	projectSeen := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--apply":
			apply = true
		case args[i] == "--reassess":
			reassess = true
		case args[i] == "--consensus" && i+1 < len(args):
			v, cerr := strconv.Atoi(args[i+1])
			if cerr != nil {
				return "", "", false, false, 0, 0, nil, "", fmt.Errorf("--consensus needs a whole number of passes: %q", args[i+1])
			}
			if verr := checkSupersedeConsensus(v); verr != nil {
				return "", "", false, false, 0, 0, nil, "", verr
			}
			consensus = v
			i++
		case strings.HasPrefix(args[i], "--consensus="):
			v, cerr := strconv.Atoi(strings.TrimPrefix(args[i], "--consensus="))
			if cerr != nil {
				return "", "", false, false, 0, 0, nil, "", fmt.Errorf("--consensus needs a whole number of passes")
			}
			if verr := checkSupersedeConsensus(v); verr != nil {
				return "", "", false, false, 0, 0, nil, "", verr
			}
			consensus = v
		case args[i] == "--withdraw" && i+2 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.HasPrefix(args[i+2], "-"):
			withdraw = append(withdraw, supersedePair{source: args[i+1], target: args[i+2]})
			i += 2
		case args[i] == "--withdraw":
			return "", "", false, false, 0, 0, nil, "", fmt.Errorf("--withdraw needs a source id and a target id: --withdraw <source-id> <target-id>")
		case args[i] == "--relation" && i+1 < len(args):
			relation = args[i+1]
			relationSeen = true
			i++
		case strings.HasPrefix(args[i], "--relation="):
			relation = strings.TrimPrefix(args[i], "--relation=")
			relationSeen = true
		case args[i] == "--project":
			if i+1 >= len(args) {
				return "", "", false, false, 0, 0, nil, "", errors.New("--project requires a value")
			}
			if projectSeen {
				return "", "", false, false, 0, 0, nil, "", errors.New("expected exactly one project")
			}
			if args[i+1] == "" {
				return "", "", false, false, 0, 0, nil, "", errors.New("--project requires a value")
			}
			project = args[i+1]
			projectSeen = true
			i++
		case strings.HasPrefix(args[i], "--project="):
			if projectSeen {
				return "", "", false, false, 0, 0, nil, "", errors.New("expected exactly one project")
			}
			v := strings.TrimPrefix(args[i], "--project=")
			if v == "" {
				return "", "", false, false, 0, 0, nil, "", errors.New("--project requires a value")
			}
			project = v
			projectSeen = true
		case args[i] == "--threshold" && i+1 < len(args):
			v, terr := parseSupersedeThreshold(args[i+1])
			if terr != nil {
				return "", "", false, false, 0, 0, nil, "", terr
			}
			threshold = v
			i++
		case strings.HasPrefix(args[i], "--threshold="):
			v, terr := parseSupersedeThreshold(strings.TrimPrefix(args[i], "--threshold="))
			if terr != nil {
				return "", "", false, false, 0, 0, nil, "", terr
			}
			threshold = v
		case args[i] == "--source" && i+1 < len(args):
			source = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--source="):
			source = strings.TrimPrefix(args[i], "--source=")
		case !strings.HasPrefix(args[i], "-"):
			if projectSeen {
				return "", "", false, false, 0, 0, nil, "", errors.New("expected exactly one project")
			}
			if args[i] == "" {
				return "", "", false, false, 0, 0, nil, "", errors.New("--project requires a value")
			}
			project = args[i]
			projectSeen = true
		default:
			return "", "", false, false, 0, 0, nil, "", fmt.Errorf("unknown flag %s", memory.RefusalArg("argument", args[i]))
		}
	}
	if len(withdraw) > 0 && reassess {
		return "", "", false, false, 0, 0, nil, "", errors.New("--withdraw removes the edges you name and --reassess re-judges every edge in the graph; run them as two commands")
	}
	// --relation is validated by WHETHER IT WAS TYPED, never by whether its value
	// is non-empty, because the empty value IS the auto-select value and a script's
	// unset variable produces it silently.
	//
	// It is also refused without --withdraw rather than ignored: a command that
	// accepted it and ran the ordinary pass is a command whose argv does not
	// describe what it did.
	if relationSeen {
		if len(withdraw) == 0 {
			return "", "", false, false, 0, 0, nil, "", errors.New("--relation names which edge --withdraw acts on; use it with --withdraw")
		}
		if rerr := checkSupersedeRelation(relation); rerr != nil {
			return "", "", false, false, 0, 0, nil, "", rerr
		}
	}
	// --consensus is ACCEPTED beside --reassess since #862, because the reason it
	// was refused is gone: it was refused because a split would withhold the
	// withdrawal the repair exists to perform, which is exactly what a gate does
	// — and that objection was made while --reassess was the only remaining
	// deletion path, reading ONE verdict per edge. #845 measured that verdict at
	// 6 wrong withdrawals in 11 even when three passes agreed (#845's run, restated
	// in #862), so the ungated
	// repair was the least-gated deletion path in the product. The gate costs N
	// times the classify calls and lets a split stand instead of deleting a
	// correct edge; that is the operator's trade to make, and it is why the
	// default stays ungated rather than being turned on for everyone's scripts.
	//
	// --withdraw still refuses it, for the reason that never changed: that flag
	// judges NOTHING, so N passes would buy no agreement at all — it would only
	// make the operator wait N times to be told what they already named.
	if consensus > 1 && len(withdraw) > 0 {
		return "", "", false, false, 0, 0, nil, "", errors.New("--withdraw judges nothing: it removes the edge you name without asking a model, so --consensus would spend N classify calls to reach a decision you have already made")
	}
	return project, source, apply, reassess, threshold, consensus, withdraw, relation, nil
}

// checkSupersedeRelation refuses a --relation that is not one of the two
// relations a withdrawal can act on. It is one function for the same reason
// checkSupersedeConsensus is: both spellings of the flag have to refuse the same
// words with the same sentence, and the pair a caller was refused over is the pair
// it would then have withdrawn nothing about.
//
// It accepts exactly 'supersedes' and 'causes' because those are the two the
// withdrawal writes and the two the refusal names. A typo that silently fell back
// to the default would withdraw the OTHER edge of a pair that holds both, which
// is the one case where the operator's own word is the only thing that decides
// which edge moves.
func checkSupersedeRelation(relation string) error {
	if relation == "" {
		// Reached only when the flag was TYPED, because the caller gates on that
		// rather than on this value. The empty string is also what an unset shell
		// variable expands to, so this is a spelling a script produces by accident:
		// `--relation "$REL"` with REL unset must not read as "the operator chose
		// the default", because on a pair holding both relations that withdraws the
		// edge they did not name.
		return errors.New("--relation requires a value: supersedes or causes")
	}
	if relation != string(supersede.RelationSupersedes) && relation != string(supersede.RelationCauses) {
		return fmt.Errorf("--relation takes supersedes or causes, not %q", relation)
	}
	return nil
}

// supersedeUsage is the help for `ghost supersede`: stderr when the project
// comes out empty (a usage error, exit 1), stdout for -h/--help (see
// handleHelp). One text for both, so the two can never drift.
const supersedeUsage = `Usage: ghost supersede <project> [flags]

Flags:
  --apply             Write the supersedes/causes links (default is dry-run/preview).
                      It does NOT withdraw a supersedes link: a denying verdict on
                      a live one is REPORTED (see below), never applied.
  --reassess          Re-judge the supersedes links ALREADY in the graph and, with
                      --apply, withdraw the ones that no longer hold. This is how a
                      wrong supersession is repaired, and the only way an ordinary
                      pass reports one out of the graph. Takes --consensus N,
                      which gates the classifier's verdicts: an edge the classifier
                      decided moves only when all N passes agree, and a pair they
                      did not all agree on keeps its edge and is reported. The
                      deterministic veto is NOT gated: it is settled before the
                      gate, costs no classify call, and is never voted on, so a
                      vetoed edge is withdrawn on the first pass. --threshold is
                      not used: there are no candidates to select.
  --withdraw <source-id> <target-id>
                      Withdraw the ONE link from source-id to target-id: the
                      supersedes link if the pair has one, else the causes link
                      (see --relation). Each id may be a full memory id or an
                      unambiguous prefix of one (8 or more characters).
                      Repeatable. --apply on a supersedes edge writes the
                      unsupersede history row; on a causes edge it writes no row,
                      because a causes claim never held its target down. Without
                      --apply nothing is written. --source and --threshold are not
                      used: nothing is classified. Cannot be combined with
                      --reassess (run them as two commands).
  --relation supersedes|causes
                      Which edge --withdraw acts on, for a pair that holds more
                      than one. Default: the 'supersedes' edge if the pair has
                      one, else the 'causes' edge. --relation is required to
                      reach a 'causes' edge on a pair that ALSO has a live
                      'supersedes' one. Only valid with --withdraw. Withdrawing
                      a 'causes' edge invalidates that edge and writes no
                      unsupersede history row, because a 'causes' claim never
                      held its target down.
  --consensus N       Classify the same pairs N times and act only on what all N
                      passes agreed (N >= 2; default 1, which is no gate). A pair
                      the passes did not all agree on is reported as "not agreed"
                      with its count and ids, and nothing is written for it and
                      nothing is withdrawn. Costs N times the classify calls of an
                      ungated pass. Applies to the creation pass and to --reassess,
                      where it gates the classifier's verdicts and not the
                      deterministic veto: the veto is settled before the gate,
                      costs no classify call, and is never voted on. Refused with
                      --withdraw, which asks no model at all. In a dry run it tells
                      you what --apply would do.
  --threshold float   Min cosine similarity for a candidate pair, in (0, 1]
                      (default 0.80). Anything else is refused.
  --source string     CLI harness to classify through: claude-code, opencode,
                      codex, goose, or antigravity (which runs through
                      claude). Defaults to the calling harness
                      (detected from the environment and process ancestry); an
                      undetectable caller is an error.
  --project string    Project name; an alternative to the positional form that
                      takes the next argument verbatim, so dash-prefixed names work.

Classifies each candidate as supersedes, causes, reversed, or neither. A
supersedes answer has to name the older note's claim that no longer holds, and
one that cannot is neither: a supersedes link demotes its target in ranking and
marks it resolved, so an edge between two notes that are both still true takes a
live memory out of every later session. It has to retire EVERY claim the older
note makes, not one of them, and a release/status/changelog/incident entry, a
recurring defect seen twice, and two parallel investigation notes are never a
chain of replacements. A reversed verdict — the older note is the current one
and the newer note restates an obsolete claim — is refused rather than written,
because a supersedes link only ever points from the newer note to the older one.
Runs through the configured CLI harness of the calling session (--source
overrides; otherwise detected from the environment and process ancestry — an
undetectable caller is an error, never a fallback to a different harness). The
harness owns its authentication and billing.

--consensus is the gate for a pass you intend to APPLY, and it is the one the
measurement points at: over copies of three real stores, edges the classifier
proposed in all three dry runs were 79% correct against 55% over distinct
proposals and 33% for the ones proposed in a single run. So it requires
unanimity rather than a majority — a 2-of-3 majority would write exactly the
middle row — and it reports every pair it suppressed, with the ids and the tally,
because a gated run that wrote nothing and said nothing reads as a run that found
nothing. Pairs skip-if-unchanged or the NEITHER cache would have skipped are
skipped once and not asked N times, so the multiplier falls on the pairs that
were going to be asked anyway.

An ordinary pass WRITES links and never WITHDRAWS one. A live supersedes link whose
endpoints moved is re-judged like any other candidate, and if the verdict denies it
the pass prints the edge — both ids, the verdict, and the fact that the edge is
still live — and leaves it there, in a dry run and under --apply alike. Measured
over a real store, 6 of 11 of those withdrawals were wrong, and they shared a
shape: a newer note retiring ONE claim of an older note whose other claims still
held. That verdict is a fair reading of the two bodies under the every-claim rule,
and deleting the edge promoted a memory that was current and un-hid one that was
not, both behind a flag the operator set for WRITES. So the edge stays until you
remove it on purpose: --reassess --consensus 3 --apply re-judges it under the
current rules and withdraws what does not hold AND, for every edge the classifier
decided, what all 3 passes agree does not. The deterministic veto is not part of
that gate (the next paragraph says why). --withdraw removes the edge you name
without asking a model.

Read the --reassess dry run before its --apply, and pass --consensus 3 to it. The
measurement above is about the VERDICT, and --reassess acts on that same verdict —
so on ONE answer it can still delete a correct edge: on a copy of a production-shaped
store, 6 of 11 withdrawals on a NEITHER verdict were wrong even when three unanimous
passes produced them (#845's run, restated in #862), which is the number that makes a
single answer worse. --reassess therefore takes --consensus N: with it an edge the
classifier decided moves only when all N passes agree, and a pair they do not all
agree on keeps its edge and is reported with its tally, at N times the classify
calls. A VETOED edge is not part of that, and the reason is the veto's own nature
rather than an exemption granted to it: the deterministic veto is settled before the
gate, costs no classify call, and is never voted on, so N passes of a model cannot
agree a rule about two note bodies more than one does -- a vetoed edge is withdrawn
on the first pass, as it always has. The default stays one pass so an existing
script's --reassess --apply keeps doing what it always did, and an ungated --apply
that withdrew an edge on a classifier's verdict says so in a note rather than
changing under you. --withdraw carries no such caveat:
it removes the edge you name, on your say-so, with no model involved.

A withheld edge is not cached either, so it is reported again on
every later pass until it goes. The 'causes' sweep is not withheld: --reassess
loads live 'supersedes'/'llm' edges only and so can never see a 'causes' edge, so
leaving one contradicting a supersession would put a contradiction in the graph
under a repair line that cannot reach it, and nothing in the ranking demotes on a
'causes' edge, so the harm the withholding buys on 'supersedes' does not apply.

--withdraw is the other repair, and the one for an edge the rules still accept:
--reassess withdraws what the current rubric rejects, so a pair that is wrong for
a reason no rubric can see (the newer note is not a replacement of the older one
at all) keeps its edge and buries its target. --withdraw removes the edge you
name, on your say-so, without asking a model. It settles the WHOLE request before
writing anything, so a pair that names no live edge withdraws none of them, and
an ambiguous prefix is a refusal listing the matches rather than a guess.

--withdraw names EITHER relation. A pair whose only edge is a 'causes' one is
reachable without any flag — it has no 'supersedes' edge to pick instead — and a
pair holding both needs --relation, because 'supersedes' is the default and the
pair is the case where guessing wrong withdraws the edge you did not mean. A
refusal names the live edges of BOTH relations, since the missing one is the
common case for an operator who has the pair but not the relation.

Withdrawing a SUPERSEDES edge — which only --reassess --consensus 3 --apply or
--withdraw --apply does, never an ordinary pass — writes the unsupersede history
row and leaves the resolution it may have caused in place:
resolve treats a live edge as a floor, so that resolution becomes clearable only
now. BOTH runs therefore print their own follow-up — the exact

  ghost resolve <project> --reassess --only <those ids> --apply

— and writes the same id list under the data dir's scratch, ready for
--only-file. Prefer that scoped command over a bare "ghost resolve <project>
--reassess": an unscoped repair re-judges every resolved memory in the project,
not only the ones this withdrawal orphaned.

Withdrawing a CAUSES edge writes no history row and prints NO follow-up, because a
'causes' claim never demoted its target and never stamped resolved_at on it: there
is no resolution for the repair to clear, and naming the target would send you to
clear a memory nothing is holding down.
`

// verdictWithdrawn counts the edges this run withdrew on the CLASSIFIER's answer,
// which is the population the --consensus note is about: rows the deterministic
// veto settled carry `Vetoed` and spent no classify call, so counting them would
// recommend a gate for a pass that asked no model.
//
// `Written` is the filter as well as `Vetoed`, because the note is advice about a
// DELETION: a row under --apply that a concurrent pass took first is not one this
// run removed, and its own marker already says "already gone".
func verdictWithdrawn(withdrawn []supersede.WithdrawnEdge) int {
	n := 0
	for _, w := range withdrawn {
		if w.Written && !w.Vetoed {
			n++
		}
	}
	return n
}

// reassessConsensusNote is the one-line recommendation an ungated
// `--reassess --apply` prints after a run that withdrew an edge ON A VERDICT.
//
// It is a FUNCTION and not a Printf at the call site because the conditions are
// the contract, and four of them have to hold together: --apply really wrote (a
// dry run withdrew nothing, so there is no deletion to gate), no --consensus was
// typed (printing "try --consensus 3" to someone who just ran `--consensus 5`
// is noise), at least one edge really went (a run that withdrew nothing has no
// finding to advise about), and at least one of those went on the CLASSIFIER's
// answer rather than the deterministic veto.
//
// That last condition is the one that would otherwise make the note a lie. A
// vetoed edge is settled from the two note bodies with no harness call at all, so
// "that withdrew 1 edge on ONE verdict per edge" over a row the report itself
// just printed as `[veto, no harness call]` claims a verdict that was never read
// — and an operator who reads it as a claim about the model would gate a pass
// that never asked one. byVerdict is that count.
//
// So the note's claim is SCOPED to the classifier-decided edge it names —
// "withdraws one only when all N passes agree on it" — rather than making the
// gate's claim about the whole command. A vetoed edge is settled before the
// gate, costs no classify call and is never voted on, so a note saying the
// gated form "withdraws only what all N passes agree on" would be false of
// every vetoed edge in the run, and those rows are printed directly above it.
// The help and the docs state the exemption outright; this is the surface that
// cannot, because it is a per-run recommendation about one edge.
//
// The command is rendered through internal/followup, with the real project name
// and its shell quoting, for the reason every other repair line on these reports
// does: a command printed with a literal `<project>` is one the operator has to
// edit before it runs, and an edit is where a repair lands in the wrong project.
func reassessConsensusNote(projectName string, apply bool, consensus, byVerdict int) string {
	if !apply || byVerdict <= 0 || consensus >= supersede.MinConsensus {
		return ""
	}
	note := fmt.Sprintf("  note: that withdrew %d edge(s) on ONE classifier verdict each; `%s` withdraws one only when all %d passes agree on it, at %dx the classify calls\n",
		byVerdict, followup.ReassessCommand(projectName, supersedeConsensusRecommended), supersedeConsensusRecommended, supersedeConsensusRecommended)
	if _, withheld := memory.TokenGuardPlaceholder("project", projectName); withheld {
		note += "  (name the project in place of '<project-withheld>'; the stored project id was withheld)\n"
	}
	return note
}

// supersedeConsensusRecommended is the N the CLI names when it tells an operator
// that an ungated `--reassess --apply` acted on one verdict per edge. It is 3 for
// #779's reason and not for roundness: the measurement behind the gate is over
// three passes, and a recommendation of a number nobody measured would be an
// invented claim.
//
// It is NOT reflection.supersedeConsensus, and it is deliberately not that key's
// value: that key is read ONLY when auto_supersede is true (its own comment says
// so), so honouring it here would make the automatic phase's tunable silently
// change what a hand-run report recommends. The two numbers can disagree, and
// when they do the report is quoting the measurement rather than the config.
const supersedeConsensusRecommended = 3

// supersedeWithdrawReport renders the --withdraw result: the count, then one line
// per named edge carrying the memory it was burying, and the step that un-hides
// it. The per-edge row is the point of the pass — an operator withdrawing an
// edge they believe is wrong has to be able to confirm from the output that it
// was the right edge, which is why the target's own first line is on it and not
// only its id.
//
// Four markers, because under --apply a row can be in none of the two states the
// other modes use. A concurrent pass withdrew the edge first, so this run moved
// nothing: "already gone", because claiming a withdrawal would claim a deletion
// that did not happen. Or an earlier row's write failed and this one was never
// reached, so the edge is STILL LIVE: "not reached", which is the marker a reader
// must not mistake for either of the others.
func supersedeWithdrawReport(projectName string, res supersede.WithdrawResult, apply bool) string {
	// A request that named no edge says nothing. It always came with an error —
	// a refused pair is the only way to get here — and a header reading "0
	// supersedes edge(s) named, withdrew 0" above that error is a report about a
	// graph nobody asked about, printed as though it were the answer.
	if res.Resolved == 0 {
		return ""
	}
	verb, count := "would withdraw", res.Resolved
	if apply {
		verb, count = "withdrew", res.Withdrawn
	}
	var b strings.Builder
	// The header names the RELATIONS it counted, because the request may name
	// 'causes' edges and the row below says which one each was: a report reading
	// "2 supersedes edge(s) named" over two 'causes' rows is a claim about edges
	// the operator never named, and it is the number they quote when they ask
	// why a 'causes' pair could not be withdrawn.
	fmt.Fprintf(&b, "%s: %d %s edge(s) named, %s %d\n", lifecycleProjectLabel(projectName), res.Resolved, relationsNamed(res.Links), verb, count)
	for _, l := range res.Links {
		marker := "would withdraw"
		if apply {
			switch {
			case l.Withdrawn:
				marker = "withdrew   "
			case l.NotAttempted:
				marker = "not reached"
			case l.WithdrawalFailed:
				marker = "FAILED    "
			default:
				marker = "already gone"
			}
		}
		// The edge's own source column, because it decides the follow-up: only a
		// 'supersedes'/'llm' edge is one resolve's piggyback ever stamps on
		// account of. The target's text goes through the stored-content
		// substitution with no category, because an edge records none: the marker
		// says the format and the length, which is all a reader of this line has.
		// The edge's RELATION is on the line, not only in the header: a request may
		// name a mix of the two, and the relation is what decides whether the
		// row's withdrawal also cleared a resolution (a 'supersedes' edge demotes
		// its target and stamps it resolved; a 'causes' edge does neither). A
		// reader checking they withdrew the right edge cannot see the relation
		// from a header that aggregates two.
		fmt.Fprintf(&b, "  %s  %s -> %s  [%s, strength %.2f]  %s\n",
			marker, shortID(l.SourceID), shortID(l.TargetID),
			edgeKind(l.Relation, l.LinkSource), l.Strength,
			displayStored(l.TargetText, "", 70))
	}
	if !apply {
		b.WriteString("\nRe-run with --apply to withdraw these edges.\n")
	}
	// The report ends here. The other half of the repair — the resolve pass that
	// clears the resolution this edge justified — is printed by the caller through
	// the SAME formatter --reassess uses, so both repairs emit one scoped command
	// for it. A second, hand-written hint here would be a second command string to
	// keep current, and #702 made the unscoped one wrong to suggest.
	return b.String()
}

// edgeKind renders the bracketed edge descriptor on a --withdraw row: the
// RELATION first, then the edge's own `source` column, which says what created it
// ('llm' for a pass's own verdict). The relation is new and the source column is
// not: the source decides the follow-up, because only a 'supersedes'/'llm' edge
// is one resolve's piggyback ever stamps resolved_at on account of, so a row
// printed without it cannot be matched against that rule.
//
// A row whose relation is empty renders 'supersedes' rather than a blank: an
// empty Relation is the zero value of a struct a caller may have built by hand,
// and a report printing an empty bracket over one of its own rows is a report
// that cannot be matched against the rule above.
func edgeKind(relation, linkSource string) string {
	if relation == "" {
		relation = string(supersede.RelationSupersedes)
	}
	if linkSource == "" {
		return relation
	}
	return relation + ", source " + linkSource
}

// relationsNamed describes the relations a withdrawal actually resolved, for the
// header. A request holding both reports "supersedes and causes", because
// aggregating either into one word would be the claim #833 was filed about: the
// header's number is what an operator reads back, and a "1 supersedes edge"
// over a 'causes' withdrawal is a report that disagrees with the rows under it.
func relationsNamed(links []supersede.WithdrawnLink) string {
	seen := map[string]bool{}
	for _, l := range links {
		if l.Relation != "" {
			seen[l.Relation] = true
		}
	}
	// The FIXED relation order, not the rows' order, and the reason is that a
	// report which read "2 causes and supersedes" on one request and
	// "2 supersedes and causes" on the next is a second, invisible ordering rule
	// with nothing behind it. It is the same order the pair resolution walks and
	// the same order `LinksInto` returns, so a reader comparing this header with
	// the selection that produced it is not comparing two different orders.
	var order []string
	for _, r := range []string{string(supersede.RelationSupersedes), string(supersede.RelationCauses)} {
		if seen[r] {
			order = append(order, r)
		}
	}
	if len(order) == 0 {
		return string(supersede.RelationSupersedes)
	}
	if len(order) == 1 {
		return order[0]
	}
	return strings.Join(order, " and ")
}

// supersedeReassessReport renders the --reassess result: the per-outcome counts,
// then one line per edge the pass withdrew or would withdraw. The list is the
// point of the pass — a repair whose edges cannot be read is a repair nobody
// can decide about — and each line names the rule that withdrew the edge, which
// is what separates a wrong edge from a genuinely obsolete one.
//
// The count follows resolve's repair report: a dry run reports what the pass
// would do (the list it is about to print) and --apply reports what it did.
// Printing ReassessResult.Withdrawn in a dry run would put "would withdraw 0"
// above a list of three edges, because that field counts only invalidations that
// actually landed.
// unjudgedReason is why a pair reached the unjudged list, in one sentence, and
// it is WORDS rather than a format because the two modes differ in a way one
// sentence cannot cover without asserting something false.
//
// Ungated, every unjudged pair is a pair NO pass answered — the classify call
// failed, or its reply carried the wrong number of verdicts — and the row says
// exactly that. Under a gate (#862) that stops being true: a pair can have been
// answered by the first of three passes and then missed by the one that died,
// and it is unjudged for the narrower reason that it never collected all N
// answers. "no verdict" would be a false claim about the harness for that row,
// and the remedy — a rerun — is the same either way.
func unjudgedReason(consensus int) string {
	if consensus > 1 {
		return fmt.Sprintf("no quorum: fewer than the %d passes answered the pair (a classify call failed, or answered with the wrong number of verdicts)", consensus)
	}
	return "no verdict: the classify call failed or answered with the wrong number of verdicts"
}

func supersedeReassessReport(projectName string, res supersede.ReassessResult, apply bool, withdrawn []supersede.WithdrawnEdge, calls, retries int) string {
	verb := "would withdraw"
	causesVerb := "would sweep"
	count := len(withdrawn)
	if apply {
		verb = "withdrew"
		causesVerb = "swept"
		count = res.Withdrawn
	}
	var b strings.Builder
	sweptNote := ""
	if res.CausesSweepFailed > 0 {
		sweptNote = fmt.Sprintf(", %d causes sweep(s) FAILED (unknown)", res.CausesSweepFailed)
	}
	// A prediction the pass could not read is its own sentence, beside the sweep
	// failures rather than inside them: no sweep ran, so "FAILED" would name a
	// write that never happened — and "would sweep 0" for a read that never
	// happened would tell an operator about to apply that there is nothing else
	// to delete.
	if res.CausesPredictionFailed > 0 {
		sweptNote += fmt.Sprintf(", %d causes prediction(s) unavailable (read failed, unknown)", res.CausesPredictionFailed)
	}
	// Pairs the classifier never answered (#699). The count and the list are
	// both here because the withdrawal lines below can look like the whole
	// story: a pass that withdrew six vetoed edges and judged nothing else is a
	// partial repair, and the edges it never reached have to be findable rather
	// than countable. The wording names BOTH ways a pair reaches this list — a
	// call that failed and a reply whose verdict count did not match the pairs
	// asked about — because on the second one the harness is fine and sending
	// the operator after the network would be a wrong lead printed by the
	// report whose whole job is the partial state.
	unjudgedNote := ""
	if n := len(res.Unjudged); n > 0 {
		unjudgedNote = ", " + strconv.Itoa(n) + " unjudged (" + unjudgedReason(res.Consensus) + "; their edges stand)"
	}
	// The gate, and its multiplier, when the repair ran one. "0 withdrawn" over a
	// gated run and the same total over an ungated one are different claims, and
	// the ungated one is the weaker of the two (#845), so a reader cannot be left
	// to infer which they are looking at. Printed only above one pass, so an
	// ungated run's line is byte-for-byte what it always was.
	gateNote := ""
	if res.Consensus > 1 {
		gateNote = fmt.Sprintf(", consensus %d", res.Consensus)
	}
	fmt.Fprintf(&b, "%s: %d live supersedes edge(s), %d not judged, %d vetoed, %d still supersedes, %d neither, %d causes, %d reversed, %d UNKNOWN%s%s, %s %d, %s %d causes edge(s)%s (%d classify call(s)%s)\n",
		lifecycleProjectLabel(projectName), res.Loaded, res.Skipped, res.Vetoed, res.Confirmed, res.Neither, res.Causes, res.Reversed,
		res.Unclassified, unjudgedNote, gateNote, verb, count, causesVerb, res.CausesWithdrawn, sweptNote, calls, retryNote(retries))
	for _, w := range withdrawn {
		// Three markers, because under --apply a row can be neither of the two
		// the other modes use: a concurrent pass withdrew the supersedes edge
		// first, and this run's own sweep may still have taken the 'causes' one.
		// Calling that "would withdraw" would claim a deletion that did not
		// happen and hide one that did.
		marker := "would withdraw"
		switch {
		case w.Written:
			marker = "withdrew   "
		case apply:
			marker = "already gone"
		}
		// A vetoed row was settled with no harness call, and a false veto here
		// deletes a correct edge the ordinary pass will not re-create, so the
		// line says which of the two decided it rather than leaving the reader
		// to infer it from the reason's wording.
		by := "classifier"
		if w.Vetoed {
			by = "veto, no harness call"
		}
		// The sweep removes a second graph row, so a row that has one says so:
		// an operator applying this is deciding about that deletion too, and on
		// the veto rows it is the only deletion no model adjudicated. A sweep
		// that ERRORED says "unknown" rather than a count, because the count is
		// not knowable after a failed write and a 0 would read as "nothing else
		// was deleted" — and so does a dry-run row whose PREDICTION could not be
		// read, which is the same mistake one step earlier.
		swept := ""
		switch {
		case w.SweepFailed:
			swept = "  [causes sweep FAILED — unknown]"
		case w.PredictionUnknown:
			swept = "  [causes edge — unknown: the prediction read failed]"
		case w.CausesSwept > 0:
			swept = fmt.Sprintf("  [+%d causes edge]", w.CausesSwept)
		}
		fmt.Fprintf(&b, "  %s  %s -> %s  [%s]%s  %s\n", marker, shortID(w.NewerID), shortID(w.OlderID), by, swept, w.Reason)
	}
	// One line per unjudged edge, in the same shape as the withdrawn rows so a
	// reader can tell at a glance which edges moved and which did not. The
	// reason is the same in every row — no verdict exists — so it is the state,
	// not a per-edge finding, and the pass exits non-zero for the rerun. It
	// names both causes for the reason the summary does.
	for _, u := range res.Unjudged {
		fmt.Fprintf(&b, "  unjudged    %s -> %s  [%s, so the edge stands and the next pass re-asks it]\n",
			shortID(u.NewerID), shortID(u.OlderID), unjudgedReason(res.Consensus))
	}
	// The pairs the N passes did not all agree on, and they are printed in BOTH
	// modes for a reason the other rows above are not: nothing was written for
	// them in either, so there is no tense to derive from `apply`. The line says
	// the edge STANDS, because that is the finding — the gate refused a
	// withdrawal, and a report that only counted the refusals would read as a
	// pass that had nothing to withdraw.
	//
	// It says "did not all agree", NOT "split", because a pass whose reply could
	// not be read votes for nothing and still blocks a quorum: `2 neither, 1
	// unreadable` is not a model that changed its mind, it is one broken reply
	// among two answers, and calling it a split sends the operator after the
	// model's stability instead of the harness. The per-row tally names which it
	// was, and it is rendered through the same helper the creation pass's own
	// not-agreed rows use, in DESCENDING VOTE ORDER, so the verdict a reader
	// takes away is the one most passes gave.
	//
	// The remedy is a rerun for the same reason, and it does NOT offer dropping
	// the flag: on the creation pass that is one remedy among two, but here the
	// ungated run is the one this report has just recommended gating, so naming
	// it as the way out would have the report arguing with itself.
	if res.Consensus > 1 && len(res.Disputed) > 0 {
		fmt.Fprintf(&b, "  %d pair(s) not agreed: the %d classification passes did not all agree, so every edge of these pairs stands exactly as it was — re-run to ask again (fresh passes may agree); raising --consensus makes unanimity harder, not easier\n",
			res.NotAgreed, res.Consensus)
		for _, d := range res.Disputed {
			fmt.Fprintf(&b, "  not agreed  %s -> %s  [%s, and the edge stands]\n",
				shortID(d.NewerID), shortID(d.OlderID), supersedeTally(d))
		}
	}
	// The cycles, one block each, AFTER the withdrawn rows so a reader meets the
	// edges that moved before the pair they belong to. A block states which of
	// the two edges stands and why, because "0 withdrawn" over a pair whose both
	// edges are still live is the most misleading line this report could print —
	// and it is indistinguishable, without this block, from a pass that had
	// nothing to do with them.
	//
	// Every verb here is the ROW verb, derived from `apply` and from what the
	// writes actually did, exactly as the rows above derive theirs. A block that
	// printed the outcome's own prose would say "was withdrawn" for an edge a dry
	// run never touched, and "withdrawn" for one a concurrent pass took first —
	// the same past-tense claim the rows go to such lengths not to make.
	for _, c := range res.Cyclic {
		fmt.Fprintf(&b, "  cycle: a supersedes link is live in BOTH directions between these two memories, so each edge demotes the endpoint the other promotes.\n")
		fmt.Fprintf(&b, "    %s -> %s  [%s]\n", shortID(c.First.SourceID), shortID(c.First.TargetID),
			cycleEdgeState(c, supersede.CycleKeptFirst, apply, withdrawn))
		fmt.Fprintf(&b, "    %s -> %s  [%s]\n", shortID(c.Second.SourceID), shortID(c.Second.TargetID),
			cycleEdgeState(c, supersede.CycleKeptSecond, apply, withdrawn))
		fmt.Fprintf(&b, "    %s\n", cycleNote(c))
		// The operator's next step, and it is a DIFFERENT step per outcome: a rerun
		// for a verdict that never arrived, a decision for a pair with no knowable
		// direction, and nothing at all once the pass has answered it. A block
		// describing a demotion with no way out of it is the failure this report
		// exists to prevent.
		if c.Outcome == supersede.CycleUnoriented {
			fmt.Fprintf(&b, "    Withdraw whichever edge is wrong — both are still live, and each one demotes a memory:\n")
			for _, e := range []supersede.CyclicEdge{c.First, c.Second} {
				cmd, nameable := followup.WithdrawCommand(projectName, e.SourceID, e.TargetID)
				if nameable {
					fmt.Fprintf(&b, "      %s\n", cmd)
					continue
				}
				_, sourceWithheld := memory.TokenGuardPlaceholder("id", e.SourceID)
				_, targetWithheld := memory.TokenGuardPlaceholder("id", e.TargetID)
				if sourceWithheld || targetWithheld {
					fmt.Fprintf(&b, "      %s -> %s  [not nameable here: a token-shaped id is withheld from this report, so no --withdraw command and no tool call built from this report can carry it; the edge can still be withdrawn by supplying its full ids directly to the repair surface]\n",
						shortID(e.SourceID), shortID(e.TargetID))
					continue
				}
				// The CLI cannot name this id: parseSupersedeArgs refuses a
				// --withdraw operand that looks like a flag, and quoting does not
				// change that. Printing the command anyway would print one that
				// fails with a message naming neither the dash nor the id, so the
				// ids are named here and the surface that CAN take them is named
				// with them — the same split ResolveCommand makes for an id no
				// --only form can carry. All THREE of the tool's parameters, under
				// the tool's own names: its handler refuses the call outright when
				// any of project_id, source_id or target_id is empty, and
				// project_id is the ownership check as well as a required field, so
				// a fallback line naming two of the three just moves the dead
				// command to the tool surface.
				//
				// The project name goes through assemble.Label here, and unlike the
				// --only-file line in supersedeReassessFollowup it must NOT also go
				// through a shell quoting — this is a field a reader TYPES, not an
				// argument a shell parses, and the two want opposite things. A shell
				// argument has to be byte-equal to the value or the command does not
				// run, which is why that site quotes the raw value and escapes only
				// the display copy. Here the reader copies the name into a JSON field
				// their own client encodes, so the value wants to be exactly as
				// written and this line wants to stay one line: Label keeps ordinary
				// text — spaces, slashes, dots — verbatim and neutralises only what
				// could end the line or open a «...» block. What it cannot do is hand
				// back a name holding a backtick, a double quote or a guillemet, since
				// the escaped spelling is not the name; that is the cost of a report
				// line, and the alternative is a project name that starts a line of
				// its own.
				fmt.Fprintf(&b, "      %s -> %s  [not nameable from the CLI: an id beginning with a dash is a flag to the\n"+
					"       argument parser, so no --withdraw command can carry it. Withdraw it with the MCP tool\n"+
					"       ghost_link_withdraw, which parses no flags: project_id %s, source_id %s, target_id %s]\n",
					shortID(e.SourceID), shortID(e.TargetID), lifecycleProjectLabel(projectName),
					fullID(e.SourceID), fullID(e.TargetID))
			}
		}
	}
	if !apply && len(withdrawn) > 0 {
		b.WriteString("\nRe-run with --apply to withdraw these edges.")
	}
	return b.String()
}

// cycleNote is the line under a cycle's two edges: what the pass DECIDED, in
// words that are true in every mode. It deliberately claims no write, because
// `apply` is not enough to know one: a failed InvalidateLink leaves the denied
// edge live, and a concurrent pass may have taken it first, so the two rows above
// carry the tense and the per-edge markers ("withdrew", "already gone", "not
// reached … STILL LIVE") and this line carries the judgement. A note that took
// its tense from `apply` said "was withdrawn" directly over a row reading "this
// edge is STILL LIVE".
func cycleNote(c supersede.CyclicPair) string {
	switch c.Outcome {
	case supersede.CycleKeptFirst:
		return "the verdict named the first edge's direction, so that edge stands and its reverse is denied"
	case supersede.CycleKeptSecond:
		return "the verdict named the second edge's direction, so that edge stands and its reverse is denied"
	case supersede.CycleBothWithdrawn:
		return "the two notes are not a replacement of one another in either direction, so neither edge is supported"
	case supersede.CycleNoVerdict:
		return "no verdict: the classify call failed or its reply could not be read, so no edge of this pair moved and the next pass re-asks it"
	case supersede.CycleUnoriented:
		return "undecided: both notes carry the same updated_at AND the same created_at, so there is no direction to ask about and this pass did not ask — a re-run will not change that"
	case supersede.CycleNotAgreed:
		return "not agreed: the classification passes did not all agree, so no direction was named and NEITHER edge moved — both stand, re-run to ask again (fresh passes may agree), and withdrawing one of them on a hunch would leave a live edge nothing judged"
	}
	return ""
}

// cycleEdgeState is what the report says about ONE edge of a cyclic pair: it
// stands when the pass kept that direction, and it carries the ROW marker for the
// edge the outcome denied — "would withdraw" in a dry run, "withdrew" only when
// the write landed, "already gone" when a concurrent pass took it first. It takes
// the withdrawn list rather than the count, because under --apply a count cannot
// say WHICH edge moved, and the two rows of a block must not disagree with the
// list printed above them.
func cycleEdgeState(c supersede.CyclicPair, edge supersede.CycleOutcome, apply bool, withdrawn []supersede.WithdrawnEdge) string {
	denied := c.Outcome != edge && c.Outcome != supersede.CycleNoVerdict &&
		c.Outcome != supersede.CycleUnoriented && c.Outcome != supersede.CycleNotAgreed
	if !denied {
		switch c.Outcome {
		case supersede.CycleNoVerdict:
			return "stands: no verdict, so no edge of this pair moved"
		case supersede.CycleUnoriented:
			return "stands: no direction knowable, so no edge of this pair moved"
		case supersede.CycleNotAgreed:
			return "stands: the passes did not all agree, so no edge of this pair moved"
		}
		return "stands: this is the direction the verdict named"
	}
	reason := "the reverse of the direction the verdict named"
	if c.Outcome == supersede.CycleBothWithdrawn {
		reason = "the two notes are not a replacement of one another"
	}
	if !apply {
		return fmt.Sprintf("would withdraw: %s", reason)
	}
	e := c.First
	if edge == supersede.CycleKeptSecond {
		e = c.Second
	}
	for _, w := range withdrawn {
		if w.NewerID == e.SourceID && w.OlderID == e.TargetID {
			if w.Written {
				return fmt.Sprintf("withdrew: %s", reason)
			}
			return fmt.Sprintf("already gone: %s (a concurrent pass withdrew it first)", reason)
		}
	}
	// The write failed before this row, so the edge is still live — the marker
	// the withdrawn rows use for the same state, and the one that stops a reader
	// from reading the absence of a row as a withdrawal.
	return fmt.Sprintf("not reached: %s — this edge is STILL LIVE", reason)
}

// supersedeReport renders the pass's per-outcome report: the one-line summary
// followed by each reason the pass declined a pair. A pass that declined work it
// did not do and printed the same totals as a pass that found nothing to do reads
// as "nothing was skipped", so every refusal is on the report (#686, and #778 for
// the three orientation refusals) — and they are printed by the one call below,
// so the report and the pass cannot drift.
//
// A retried call is on the report too, and only when there was one: a pass that
// had to re-ask a failed call is not the pass the summary describes, and a
// harness that is flapping shows up here before it shows up as a failure.
//
// Each of the three orientation reasons states the DECISION and not a judgment
// the pass may never have made, because each count is taken before the filters
// that would have spent a call: OppositeLive counts refused ORIENTATIONS, so the
// line says the scan's direction lost and that the pair keeps the link's
// direction, not that the pair was re-validated; Unoriented pairs were never
// proposed; Bidirectional pairs are the cycle `ghost supersede --reassess
// --apply` withdraws, named as the next step because this pass creates links and
// does not delete graph history. The repair is quoted in its APPLIED form, since
// the flagless one is a dry run that withdraws nothing.
func supersedeReport(projectName string, res supersede.Result, verb string, apply bool, calls, retries int) string {
	// The two edge counts, and they are chosen by MODE rather than printed as
	// both (#834). Under --apply they are what the graph now holds: Created and
	// CausesWritten are WRITE counts, and a verdict whose write the store refused
	// is not one of them — the refusal has its own line below, and counting it in
	// the summary as well would be the report claiming an edge the run says it
	// did not write, one line apart. In a dry run nothing was attempted, so both
	// write counts are 0 and the summary's honest number is what the pass WOULD
	// write: the verdicts. Same tense the verb already carries, and the dry run's
	// "Re-run with --apply to write these links." hint below is keyed off those
	// same verdicts (Result.WouldWriteLinks), so the summary and the hint cannot
	// disagree about the same pass.
	supersedesCount, causesCount := res.Confirmed, res.CausesCreated
	if apply {
		supersedesCount, causesCount = res.Created, res.CausesWritten
	}
	out := fmt.Sprintf("%s: %d candidate pairs in %d classify call(s)%s, %d cached, %d supersedes, %d causes, %d reclassified, %s\n",
		lifecycleProjectLabel(projectName), res.Candidates, calls, retryNote(retries), res.Skipped, supersedesCount, causesCount, res.Reclassified, verb)
	// The gate's own line, and it is printed BEFORE the not-agreed rows because
	// it is what makes those rows readable: without the multiplier on the page, a
	// reader cannot tell an empty consensus result from a pass that found nothing
	// to gate. The pairs count is Result.ConsensusPairsAsked rather than a
	// recount of the call log, so the number is the multiplier APPLIED and not
	// the number of spawns that happened to cover it.
	if res.Consensus > 1 {
		out += fmt.Sprintf("  consensus %d: %d pair(s) asked, and only what all %d passes proposed was %s\n",
			res.Consensus, res.ConsensusPairsAsked, res.Consensus, verb)
	}
	if res.Vetoed > 0 {
		out += fmt.Sprintf("  %d pair(s) vetoed: the older note states a rule and the newer note does not name it retired — no classify call, no link, and not cached (re-decided free on a later pass)\n", res.Vetoed)
	}
	if res.Unoriented > 0 {
		out += fmt.Sprintf("  %d pair(s) not proposed: both notes carry the same updated_at AND the same created_at (a bulk import stamps a whole batch at once), so there is no chronology to order them by — no classify call, no link, and not cached (a live 'supersedes' link on such a pair is still re-judged, since it already carries a direction; a pair whose only live link is a 'causes' one is the shape that is not, because a causes edge carries no direction — the question is asked by the timestamps, and two rows that share both of them cannot answer it)\n", res.Unoriented)
	}
	if res.OppositeLive > 0 {
		// Supersedes alone, and the wording says so rather than leaving the
		// reader to work it out: a 'causes' link's direction no longer decides
		// which way round its pair is asked, so it can never be what a proposal
		// opposed. That edge still HOLDS its pair (skip-if-unchanged reads its
		// stamp) and is still never cache-skipped, which is what stops the
		// re-bill; it is reconciled by the verdict rather than by the prompt.
		out += fmt.Sprintf("  %d pair(s) proposed the reverse of a live supersedes link: the reverse orientation was refused and the pair keeps the link's direction, so one pass never carries a pair both ways round (a pair is re-judged only if an endpoint changed since the link was written)\n", res.OppositeLive)
	}
	if res.Bidirectional > 0 {
		// The real project name, through the one renderer that decides how a
		// project is spelled as a shell argument. A command printed with a
		// literal `<project>` is a command the operator has to edit before it
		// runs, and an edit is where a repair goes to the wrong project.
		out += fmt.Sprintf("  %d pair(s) refused: a supersedes link is already live in BOTH directions, which demotes both endpoints — not judged, not written, and not withdrawn here; run `%s` to settle the cycle\n",
			res.Bidirectional, followup.ReassessCommand(projectName, supersedeConsensusRecommended))
	}
	// The write-time twin of the OppositeLive line above, and the only refusal
	// on this report that happened AFTER a classify call and a verdict (#806).
	// Two `ghost supersede --apply` passes over one project can each find a pair
	// unclaimed, scan it in opposite directions — an endpoint's updated_at moved
	// between the two scans — and both reach a verdict; the store refuses the
	// second write, so the graph holds one direction rather than a cycle that
	// demotes both endpoints. The pass that lost says so here rather than
	// reporting a link it did not write, and the repair is the next ordinary
	// pass, which reads the live edge and asks about the pair in ITS direction.
	if res.ReverseLive > 0 {
		out += fmt.Sprintf("  %d pair(s) not written: the pair's opposite direction was already live when the write was attempted, so a concurrent pass got there first — this run wrote no edge for them, and the pair keeps the edge that is there; the next pass judges it in the direction the live edge asserts, and for a 'supersedes' edge `%s` settles it if the two passes disagree about which note is current (it loads live 'supersedes' edges only, so on a 'causes' pair the next ordinary pass is the whole of the repair)\n",
			res.ReverseLive, followup.ReassessCommand(projectName, supersedeConsensusRecommended))
	}
	// The population #845 created, and it is a line of its own rather than a
	// subtraction from Reclassified because the two are different findings for the
	// operator: that one says the graph CHANGED, this one says an edge is still in
	// it that the current rules no longer support, and only a command a person
	// asked for takes that edge out. Folding it into Reclassified would print "1
	// reclassified" over an --apply pass that deleted nothing, which is the same
	// false count the two edge counts above are chosen by MODE to avoid.
	//
	// It is printed in BOTH modes for the reason the verdict is a rule of the PASS
	// rather than of --apply: an --apply run declines the same withdrawal a dry run
	// declines, so a report whose line appears only without the flag would tell the
	// operator the flag is the repair. It is not. The repair is quoted in its
	// APPLIED form, for the reason the OppositeLive and ReverseLive lines above
	// quote theirs that way: the flagless command is a dry run that withdraws
	// nothing.
	//
	// The repair is quoted WITH its gate rather than bare, because #845's
	// measurement is about the VERDICT and `--reassess` acts on that same verdict:
	// `ReassessWith` spends N `ClassifyBatch` calls per chunk (reassess.go), and
	// since #862 it takes `--consensus N` so the one remaining deletion path is
	// not the ungated one. The quoted command carries the flag, because a repair
	// line that named the bare form would send the operator to the weakest version
	// of the command that exists to repair their graph.
	if res.WithdrawSuppressed > 0 {
		out += fmt.Sprintf("  %d pair(s) withheld: a live supersedes edge this pass would withdraw on a denying verdict is REPORTED and left in the graph — measured over a real store, 6 of 11 such withdrawals were wrong (a newer note retiring one claim of an older note whose other claims still held), so the edge is still live and still demoting its target; --apply does not remove it either, and the repair is `%s` — which withdraws the edge only when all %d passes agree, so run it without --apply first and read what it says it would withdraw\n",
			res.WithdrawSuppressed, followup.ReassessCommand(projectName, supersedeConsensusRecommended), supersedeConsensusRecommended)
	}
	// The two STALE populations, and they are two lines because they are two
	// different facts about where a pair was dropped. One counter for both would
	// have to word one line for both, and there is no wording that is true of each:
	// the pre-classify drop guarantees NO classify call was spent, so a line saying
	// one was would misreport the run's harness bill against the classify-call total
	// printed in the summary above; the pre-write drop spent one and wrote nothing.
	//
	// Both are printed in BOTH modes, because both leave the pair in no count on
	// this page: `Result.Candidates` is recomputed from the surviving set, so a
	// pre-classify drop is not in it, and under --apply a pre-write drop is
	// counted as a verdict that reached neither writer (#834's trade of a false
	// count for no count). A pass that declined work it did not do and printed the
	// same totals as a pass that found nothing to do reads as "nothing was
	// skipped" — which is what the Vetoed, Unoriented and OppositeLive lines
	// exist to prevent (#686), and it is why these are here.
	if res.StaleSkipped > 0 {
		out += fmt.Sprintf("  %d pair(s) not proposed: an endpoint was replaced by a concurrent pass before the classify, so no call was spent on them and they are not in the candidate count above — the next pass proposes whatever pair the new text forms\n",
			res.StaleSkipped)
	}
	if res.StaleAtWrite > 0 {
		out += fmt.Sprintf("  %d pair(s) not written: an endpoint was replaced by a concurrent pass between the classify and the write, so a verdict was reached and no edge was written for it — the next pass proposes whatever pair the new text forms\n",
			res.StaleAtWrite)
	}
	out += supersedeNotAgreedLines(res)
	return out
}

// supersedeNotAgreedLines renders the pairs the consensus gate suppressed, one
// line each, and nothing at all when the gate was off or nothing was split.
//
// It is a count AND a list because the count alone is not actionable: an
// operator deciding whether to keep a consensus gate needs to see WHICH pairs
// were suppressed and how narrowly they split, since a pair that split 2-1 is a
// different finding from one that split four ways. The wording is the same in a
// dry run and under --apply on purpose — nothing was written either way, so
// there is no tense to change and a tense that changed would imply a run's
// outcome depends on a flag that did not affect it.
func supersedeNotAgreedLines(res supersede.Result) string {
	if len(res.Disputed) == 0 {
		return ""
	}
	var b strings.Builder
	// The advice, and the SECOND half of it matters more than it looks: raising
	// N makes unanimity strictly HARDER, never easier, because a pair that split
	// 2-1 at N=3 has to satisfy one more pass at N=4. Nothing in the split path
	// converts into agreement by asking more times — only a fresh draw of answers
	// can, and only a lower N or a different harness changes what is being asked.
	// So the two remedies offered are the two that are real, and the report must
	// not contradict the dry-run hint further down, which says the same thing.
	fmt.Fprintf(&b, "  %d pair(s) not agreed: the classification passes split, so no edge was written and none was cached — re-run to ask again (fresh passes may agree), or drop --consensus to write the first pass's answer; raising it makes unanimity harder, not easier\n", res.NotAgreed)
	for _, d := range res.Disputed {
		// The tally in DESCENDING VOTE ORDER so the line reads as the finding
		// rather than as a map dump, because the verdict a reader takes away is
		// the one the MAJORITY gave. A fixed verdict order cannot do that: it
		// prints `1 supersedes, 2 neither` for a split whose majority is NEITHER,
		// leading with the minority, and this gate's whole finding is that the
		// leading verdict is what a reader keeps. Ties keep the fixed order, so a
		// 1-1-1 split is still deterministic and still reads supersedes, causes,
		// neither, reversed, unreadable.
		//
		// An unreadable pass is named as its own verdict because it is a
		// different failure from a split between two readable ones: one is the
		// model, the other is the harness or the prompt.
		fmt.Fprintf(&b, "  %s -> %s  [not agreed: %s]\n",
			shortID(d.NewerID), shortID(d.OlderID), supersedeTally(d))
	}
	return b.String()
}

// supersedeTally renders a Disputed pair's votes for a report line: descending
// vote order, so the line reads as the finding rather than as a map dump.
//
// It is one function because the gate now has TWO surfaces that print it — the
// creation pass's not-agreed rows and the repair pass's — and a per-row format
// written twice is a format that will disagree. The ordering rule is the
// creation pass's (#779's finding is the majority's answer, and a fixed verdict
// order would print `1 supersedes, 2 neither` for a split whose majority is
// NEITHER); ties keep the fixed order, so a three-way tie is still deterministic
// and still reads supersedes, causes, neither, reversed, unreadable.
func supersedeTally(d supersede.Disputed) string {
	parts := make([]string, 0, len(d.Tally))
	rels := make([]supersede.Relation, 0, len(d.Tally))
	for _, rel := range []supersede.Relation{supersede.RelationSupersedes, supersede.RelationCauses, supersede.RelationNeither, supersede.RelationReversed, ""} {
		if d.Tally[rel] > 0 {
			rels = append(rels, rel)
		}
	}
	sort.SliceStable(rels, func(i, j int) bool { return d.Tally[rels[i]] > d.Tally[rels[j]] })
	for _, rel := range rels {
		parts = append(parts, fmt.Sprintf("%d %s", d.Tally[rel], relationWord(rel)))
	}
	return strings.Join(parts, ", ")
}

// relationWord names a verdict for a tally line. The empty Relation is the
// parser's "no recognizable verdict", and it gets the word the report uses
// everywhere else rather than a blank or a zero: a pass whose reply could not be
// read is a fact about the run, and rendering it as nothing would make a
// two-verdict split look like a unanimous one that simply lost a vote.
func relationWord(rel supersede.Relation) string {
	if rel == "" {
		return "unreadable"
	}
	return string(rel)
}

// retryNote is the ", N retried call(s)" clause the call counts share: empty
// when nothing was retried, so an ordinary pass's line is unchanged.
func retryNote(retries int) string {
	if retries <= 0 {
		return ""
	}
	return fmt.Sprintf(", %d retried after a failed call", retries)
}

// supersedeEmbedBound is how many memories one `ghost supersede` pass will embed
// for itself. It is the embedding worker's own project batch today, and stays a
// separate number on purpose: a daemon's backfill and an operator's wait are
// different problems, and a pass that had to embed a whole corpus would be doing
// the first one inside a command the second is blocked on. The rows past the
// bound are the sweep's — this is a pass making the corpus it is about to read
// searchable, not a backfill.
const supersedeEmbedBound = 50

// supersedeEmbedBudget is the whole pre-scan's time budget, and it exists
// because the bound alone is not a bound on TIME. The client allows 30s per
// request, so 50 memories against an endpoint that answers its liveness probe and
// then stalls every embed is half an hour of blocking before the candidate scan
// starts, with nothing printed for any of it.
//
// A minute, which is generous on purpose: a healthy local endpoint embeds a short
// memory in tens of milliseconds, so 50 rows here are seconds, and the budget is
// only reached by an endpoint that is slow per memory or slow on one of them. A
// ceiling this low that a healthy machine could hit would be a budget that
// silently truncated ordinary work, so the arithmetic is checked against the slow
// case instead: 50 rows at just over a second each, which is several times a real
// embed.
//
// Running out is not a failure, and it is not silent either — the pass says it
// stopped early and that a re-run continues the batch (see supersedeIndexNotes).
// That is the whole reason the ceiling can be this low, and it is also why the
// cause is reported rather than left to be inferred: a pass that cut itself off is
// not a daemon that is behind, and the two have different remedies.
const supersedeEmbedBudget = time.Minute

// supersedeIndexFacts is everything the report has to say about the vector index
// behind the pass: what this run wrote, how much of the project it could not
// read, and which cause applies to the part it could not read.
//
// One struct and one formatter rather than two notes taking a growing list of
// numbers, because the facts are not independent: a budget that expires makes
// BOTH lines different, and a boolean threaded through two signatures is how they
// would drift.
type supersedeIndexFacts struct {
	// embedded is what this pass wrote itself, before the scan.
	embedded int
	// unscored is what the scan could not read at all (Result.Unscored).
	unscored int
	// embeddingOn is the config's embedding.enabled.
	embeddingOn bool
	// budgetExpired is that this pass ran out of its own pre-scan budget.
	budgetExpired bool
}

// supersedeIndexNotes renders the two lines that make the candidate totals
// readable, and prints nothing at all for a pass that found every memory scorable
// and had nothing to write — an ordinary pass's answer to the operator's question
// is that there was nothing to do, which an unconditional "0" line would bury.
//
// Both lines are scoped to the NEW candidates the vector scan proposes, and say
// so in the same words, because the two are printed one after the other and the
// reclassified count above them is NOT bounded by the scan: the reclassify half
// works from link rows and reads no vector, so a memory with no vector can still
// appear in a pair this run considered.
func supersedeIndexNotes(f supersedeIndexFacts) string {
	var b strings.Builder
	if f.embedded > 0 || f.budgetExpired {
		b.WriteString(supersedeEmbeddedNote(f))
	}
	if f.unscored > 0 {
		b.WriteString(supersedeUnscoredNote(f))
	}
	return b.String()
}

// supersedeEmbeddedNote reports the vectors this pass had to produce before it
// could read the corpus, and what it means when it did not finish: a re-run
// continues the batch, which is the remedy, and naming the worker instead would
// send the operator after a daemon that was never behind.
func supersedeEmbeddedNote(f supersedeIndexFacts) string {
	if f.budgetExpired {
		return fmt.Sprintf("  %d %s embedded for this pass, then its %s pre-scan budget ran out — re-run `ghost supersede` to continue the batch; the rest are not waiting on anything\n",
			f.embedded, plural(f.embedded, "memory", "memories"), supersedeEmbedBudget)
	}
	return fmt.Sprintf("  %d %s embedded for this pass — they had no vector yet, and a note with no vector is proposed as no new candidate by the vector scan\n",
		f.embedded, plural(f.embedded, "memory", "memories"))
}

// supersedeUnscoredNote reports the part of the project the scan could not read,
// and points at the remedy that actually applies to it. Three of them, and
// choosing wrong is worse than silence: this pass cut itself off (re-run it), the
// daemon is behind (it fills the index, and `ghost mcp status` reports coverage),
// or embedding is off (nothing is filling the index at all, and there is no worker
// to go and look at).
func supersedeUnscoredNote(f supersedeIndexFacts) string {
	subject := fmt.Sprintf("%d %s had no vector when the pass scanned, so they proposed no new candidate pairs (edges already in the graph are re-judged from the link, not the vector)",
		f.unscored, plural(f.unscored, "memory", "memories"))
	switch {
	case f.budgetExpired:
		return "  " + subject + " — this pass stopped early; re-run `ghost supersede` to continue the batch\n"
	case !f.embeddingOn:
		return "  " + subject + " — embedding is disabled, so nothing is keeping the vector index up to date\n"
	default:
		return "  " + subject + " — the index is filled by the embedding worker in `ghost mcp`, and `ghost mcp status` reports its coverage\n"
	}
}

// plural picks the noun that agrees with n, so a report line reads as English
// at 1 and at 143.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// embedSupersedeCorpus embeds the memories of projectID that have no vector yet,
// and returns how many it wrote and whether its own budget ran out first.
//
// It runs before the candidate scan, and only when embedding is enabled: with
// embedding off there is no vector index to fill.
//
// WHY a pass does this at all: `supersede` is the one lifecycle phase whose
// NEW-candidate mechanism IS the vector index — the pair is proposed by cosine —
// so a memory it has no vector for is proposed as no new candidate by that scan
// (supersede.SelectCandidates skips it, though an edge already in the graph is
// re-proposed from its link row, with no vector involved). Those vectors are
// written by the embedding worker, which lives in `ghost mcp`: another process,
// on its own schedule, running only if a server is up. A user who saves two notes
// and runs the pass in the same breath therefore gets "0 candidate pairs" — a
// clean report for a pair that was in front of them, with nothing anywhere saying
// the index had not caught up. That window is short, and it is also exactly when
// a supersession is most likely to be wanted, so the pass closes it itself instead
// of leaving the answer to a daemon's timing (#716).
//
// It is the worker's own code (embedding.Worker.EmbedPending) rather than a
// second implementation, so the two cannot drift on what "unembedded" means, on
// the identity a vector is stamped with, or on what happens when the endpoint is
// down. The worker is built with no data dir: the Ollama-down marker is the
// daemon's outage bookkeeping, and a one-shot pass has no outage to keep time.
//
// budget bounds the whole call, and it is a parameter so a test can hand this a
// few milliseconds against a stalling endpoint: the ceiling is the property, and a
// test that has to sit out the production one is a test that does not run.
//
// budgetExpired is read from the DERIVED context, and only while the caller's own
// context is still alive: a parent cancelled underneath the pass is a shutdown,
// not a budget, and the report must not offer "re-run this command" for a process
// that is being told to stop.
//
// What the pass could NOT read is counted by the scan instead
// (Result.Unscored), because that is where the fact is true: a bound reached, a
// budget that ran out, an endpoint that did not answer, and a vector written under
// another model all end up as the same honest count, where a report derived from
// the embed call could only ever be a guess.
func embedSupersedeCorpus(ctx context.Context, cfg *config.Config, store *memory.Store, projectID string, budget time.Duration, logger *slog.Logger) (int, bool) {
	if !cfg.Embedding.Enabled {
		return 0, false
	}
	bounded, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	client := embedding.NewClient(cfg.Embedding.OllamaURL, cfg.Embedding.Model, cfg.Embedding.Dimensions)
	// The endpoint's last answer is not what this caller reports: the pass
	// already carries the honest count of what it could not read in
	// Result.Unscored, and the scan is where that fact is true (see the comment
	// above). Only the count is wanted here.
	embedded, _ := embedding.NewWorker(client, store, logger, 0, "").EmbedPending(bounded, projectID, supersedeEmbedBound)
	expired := bounded.Err() != nil && ctx.Err() == nil
	return embedded, expired
}

// runSupersede implements `ghost supersede <project> [--apply]` — the creation
// half of staleness-aware ranking. It proposes newer→older 'supersedes' links
// over the project's live memories (cosine-similar candidates, a deterministic
// imperative veto, then CLI-harness confirmation) and, with --apply, writes
// them. Dry-run by default. Re-runnable: it self-heals after `ghost reflect`
// cascade-deletes links. Consumed by search only when SupersedeDemote is set. A
// reversed verdict is reported and refused, never written (#641); a pair whose
// older note states a rule the newer note never retires is vetoed for free
// (#686). See docs/benchmarks.md Phase 3.
//
// --withdraw and --reassess are the two repair modes, and they are dispatched
// before anything else because --withdraw makes NO harness call: it is the
// operator's own judgement, so a machine with no detectable calling harness can
// still repair an edge, and nothing about it is billed. Both are dry-run by
// default; the --withdraw report also names the `ghost resolve --reassess --apply`
// step that clears a resolution a withdrawn edge caused, which is the half of
// this repair the graph cannot do on its own.
//
// Which leaves the creation path, and the one thing it does before any of that is
// embed the project's memories that have no vector yet (embedSupersedeCorpus).
// It has to: candidates are proposed by cosine, and those vectors are written by
// the embedding worker in another process, so a pass started seconds after a save
// would otherwise report an empty result for a corpus the operator can see (#716).
// The other two modes read no vectors, which is why the pre-scan sits after them.
func runSupersede() {
	projectName, source, apply, reassess, threshold, consensus, withdrawPairs, relation, parseErr := parseSupersedeArgs(os.Args[2:])
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", parseErr)
		os.Exit(1)
	}
	if projectName == "" {
		fmt.Fprint(os.Stderr, supersedeUsage)
		os.Exit(1)
	}

	cfg, logger, store := bootstrap(os.Stderr, cliLogLevel(), failOnConfig)
	defer store.Close() //nolint:errcheck
	ctx, stopSignals := maintenanceContext()
	defer stopSignals()

	projectID := resolveProjectOrExit(ctx, store, projectName)

	if len(withdrawPairs) > 0 {
		runSupersedeWithdraw(ctx, store, logger, projectName, projectID, withdrawPairs, relation, apply)
		return
	}

	source, err := detectPhaseSource(source)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	applyPhaseModel(cfg.CLI.ModelSupersede, source)
	provider, err := buildClassifyProviderForSource(cfg, source)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: ghost supersede %v\n", err)
		os.Exit(1)
	}
	cls := supersede.NewRelationClassifier(provider)
	cls.SetLogger(logger)

	if reassess {
		res, withdrawn, err := supersede.ReassessWith(ctx, store, cls, projectID, supersede.ReassessOptions{
			Apply:     apply,
			Consensus: consensus,
		}, logger)
		// The report is printed before the error is raised, and the non-zero
		// exit stays: each invalidation is its own transaction, so a failure on
		// the Nth edge leaves N-1 already withdrawn and unreachable by a later
		// pass. A repair that partly happened has to be visible as such.
		fmt.Print(supersedeReassessReport(projectName, res, apply, withdrawn, cls.Calls(), cls.Retries()))
		// The recommendation, and only here: an ungated `--reassess --apply` is
		// the one command in the product that deletes a live supersedes edge, and
		// it does so on ONE verdict from the classifier #845 measured at 6 wrong
		// withdrawals in 11. A note is the whole of the recommendation because
		// changing the default is not available — an existing script that asks
		// for `--reassess --apply` means one verdict per edge, and tripling its
		// classify calls behind the same flag would change what the command they
		// already run does.
		//
		// Printed when --apply actually WITHDREW something the CLASSIFIER decided,
		// not on every ungated run: the line is advice about a deletion this run
		// made on a model's answer, a run that withdrew nothing has no deletion to
		// gate, and a run that withdrew only VETOED edges never asked a model at
		// all — a note about "one verdict per edge" would be claiming a verdict
		// nobody read. It goes BEFORE the follow-up, because the follow-up is the
		// repair for the edges that went and the note is the reader's last chance
		// to learn that the next run can be made harder to get wrong.
		fmt.Print(reassessConsensusNote(projectName, apply, consensus, verdictWithdrawn(withdrawn)))
		// The follow-up too, for the same reason and before the exit: the edges
		// that did land orphaned resolutions that only a scoped resolve repair
		// can clear, and an operator who does not learn that from this run
		// learns it from a memory that stayed out of every session.
		if apply {
			// Per project, because the target's own project is what a resolve
			// repair can reach — a target promoted to `_global` is not in
			// `ResolvedCandidates(<project>)`, so a block scoped to the pass's
			// project would name a command that resolves the selector and then
			// finds nothing to clear.
			for _, group := range withdrawnTargets(withdrawn) {
				fmt.Print(printReassessFollowup(group.ProjectID, group.Targets, "ghost supersede --reassess --apply"))
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// The corpus the scan is about to read, made readable first: the vectors it
	// needs are normally written by the embedding worker inside `ghost mcp`, and
	// this pass cannot wait on another process to notice a save (see
	// embedSupersedeCorpus). It is the only phase here that has to do this, and
	// it happens after the two repair modes have returned, because neither of them
	// reads the vector index at all.
	embedded, budgetExpired := embedSupersedeCorpus(ctx, cfg, store, projectID, supersedeEmbedBudget, logger)

	res, classified, err := supersede.RunWith(ctx, store, cls, projectID, supersede.Options{
		Threshold: threshold,
		Apply:     apply,
		Consensus: consensus,
	}, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	verb := "would link"
	if apply {
		verb = "linked"
	}
	fmt.Print(supersedeReport(projectName, res, verb, apply, cls.Calls(), cls.Retries()))
	fmt.Print(supersedeIndexNotes(supersedeIndexFacts{
		embedded: embedded, unscored: res.Unscored,
		embeddingOn: cfg.Embedding.Enabled, budgetExpired: budgetExpired,
	}))
	if res.Unclassified > 0 {
		fmt.Printf("  %d pair(s) skipped: unclassifiable verdict (logged; the pass still completed)\n", res.Unclassified)
	}
	if res.Reversed > 0 {
		// Only what holds for every counted pair: a supersedes link is never
		// written for one, in either mode, and the verdict never reaches the
		// NEITHER cache. Whether the pair comes back as a candidate, and
		// whether --apply moved an existing row, are per-pair.
		// The 'causes' sweep is stated as what --apply does to the pair, not as
		// what a run will have done: the apply path skips it for a pair a
		// concurrent pass already invalidated, and the log carries the per-pair
		// truth. The sentence used to cover 'supersedes' too, and that clause is
		// the one #845 removed — a backwards live supersedes edge (#641's shape)
		// is now REPORTED by this pass and withdrawn by --reassess, so a line
		// promising this flag drops it sends an operator to a re-run that changes
		// nothing. The withheld line above, and the rows below, are where that
		// finding lives now.
		fmt.Printf("  %d pair(s) refused: reversed verdict — the older note is the current one, so no supersedes link is written and the verdict is not cached (re-asked on a later pass); under --apply the pair's live causes link is dropped, while a backwards supersedes link is only reported (this pass withdraws no supersedes edge)\n", res.Reversed)
	}
	fmt.Print(supersedePairLines(apply, classified))
	fmt.Print(supersedeTraceLines(res, classified))
	// The second half of the repair, over the same rows the block above names:
	// every withdrawal orphans a `resolved_at` the edge's piggyback stamped on
	// its target, and nothing in the graph clears it. Only an --apply run has
	// withdrawn anything, so only one has a follow-up — the same block, the same
	// renderer and the same id file `--reassess` and `--withdraw` print, because
	// three surfaces printing three versions of one command is how a repair ends
	// up run against the wrong list (#785).
	withdrawn := reclassifiedWithdrawals(classified)
	if apply {
		// One scoped repair per project the targets live in, which is one project
		// in every ordinary case — and the difference is not cosmetic, because a
		// resolve repair's pool is filtered by project, so a block scoped to a
		// project that does not hold the memory promises a clear it cannot
		// perform. Only an --apply run has anything to follow up on.
		for _, group := range withdrawnTargets(withdrawn) {
			fmt.Print(printReassessFollowup(group.ProjectID, group.Targets, "ghost supersede --apply"))
		}
	}
	if !apply {
		if res.WouldWriteLinks() {
			fmt.Println("\nRe-run with --apply to write these links.")
		}
		if len(withdrawn) > 0 {
			fmt.Println("\nRe-run with --apply to withdraw these edges.")
		}
	}
	// A gated DRY RUN that would have written nothing BECAUSE THE GATE REFUSED is
	// the case the re-run hint above cannot serve: there is no --apply worth
	// running, because the gate would refuse the same pairs again. Saying so is
	// the difference between an operator who re-runs with --apply and gets an
	// empty result, and one who knows the model is unstable on this corpus.
	fmt.Print(supersedeConsensusDryRunHint(apply, res))
}

// supersedeConsensusDryRunHint is the one extra block a gated DRY RUN prints, and
// it is a named function rather than a conditional Print inside runSupersede
// because the whole reason it exists is a wording and a CONDITION, and
// runSupersede ends in os.Exit — so a condition nobody can call cannot be tested
// at all, which is how the first version came to assert a cause the run may not
// have had.
//
// `apply` is a parameter rather than read from the enclosing function because
// the block is about a run that has NOT happened yet, and an --apply run whose
// unanimous verdicts were all `neither` or `reversed` satisfies every other
// condition here: it wrote no links, it had splits, and it is gated. Printing
// "so --apply would write nothing for them" after the summary already said
// `linked` is a prediction about a run that has already run, and advice to
// re-apply a flag for an apply that already happened. A dry run is the only mode
// where the sentence is true.
//
// The rest is gated on `res.NotAgreed > 0` and not on the absence of writes, and
// that is the load-bearing line. A gated run writes nothing for three unrelated
// reasons, and only one of them is this block's business:
//
//   - every candidate vetoed. The veto line is already on the page and the
//     remedy is to read it. Nothing was asked, so nothing could disagree.
//   - every pass unreadable. The unclassifiable line is already on the page, and
//     the remedy is a prompt or a harness, not a quorum.
//   - the passes split. THIS one, and only this one, is a re-run's problem.
//
// Telling an operator the model "is not deterministic" because nothing could be
// parsed is the exact conflation the pass's three-outcome split exists to avoid,
// so the block stays silent unless a split is what actually happened.
func supersedeConsensusDryRunHint(apply bool, res supersede.Result) string {
	if apply || res.Consensus <= 1 || res.NotAgreed == 0 || res.WouldWriteLinks() {
		return ""
	}
	return fmt.Sprintf("\nThe %d consensus pass(es) split on %d pair(s), so --apply would write nothing for them. Re-run to ask again — the model is not deterministic, and a fresh sample may agree — or drop --consensus to write the first pass's answer. Raising it makes unanimity harder, not easier.\n",
		res.Consensus, res.NotAgreed)
}

// reclassifiedWithdrawals projects the pairs whose live 'supersedes' edge this
// pass withdrew, in the shape the follow-up reads. It is
// []supersede.WithdrawnEdge and not a bespoke struct because that is the type the
// repair's own rows use, and a second type here would be a second answer to
// which memories a repair can still clear.
//
// Only a pair that CARRIED a live 'supersedes' edge and came back denied counts.
// A fresh NEITHER is a pair the pass declined to link, so no edge ever justified
// a resolution on it and there is nothing to repair; a reclassify that came back
// SUPERSEDES keeps its edge, so nothing was withdrawn either. Every verdict that
// does withdraw counts, INCLUDING a reversal — the pass drops the same supersedes
// edge on all three, so the target is left holding the same orphaned resolution.
//
// A WITHHELD withdrawal is excluded, and that exclusion is the whole of #845's
// effect here: the edge is still live, so the piggyback that stamped the
// `resolved_at` is still holding that target down and there is no orphaned
// resolution to clear. Listing it would print a repair for a memory nothing needs
// re-hiding, and in a dry run it would also print "Re-run with --apply to
// withdraw these edges." — a promise of a flag that does not withdraw it, which
// is how a report talks an operator into a second run that cannot help. The row
// is still REPORTED by supersedePairLines, and counted by Result.WithdrawSuppressed
// above; this function is the follow-up list and never was the report's.
//
// The RELATION is the filter, and it is there because the live edge is no longer
// only ever a 'supersedes' one (#823). The follow-up is a `ghost resolve
// --reassess`, and resolve's supersedes piggyback — the thing that stamped
// resolved_at, and the only thing that can clear it — acts on 'supersedes'/'llm'
// edges ALONE. A withdrawn 'causes' edge orphaned no resolution, so naming its
// target here would send a repair after a memory nothing is holding down. That
// row is still REPORTED, by supersedePairLines, which reads `classified`
// directly: this function is the follow-up list and never was the report's.
//
// A row this run did not write counts too, and withdrawnTargets says why: a
// concurrent pass that took the edge first left the identical state behind. That
// is NOT the withheld case, and the two are told apart by WithdrawSuppressed
// rather than by `Withdrawn`: this run declining to remove a live edge leaves the
// edge there, while a concurrent pass leaving the identical state behind left it
// NOT there.
func reclassifiedWithdrawals(classified []supersede.Classified) []supersede.WithdrawnEdge {
	var out []supersede.WithdrawnEdge
	for _, c := range classified {
		if !c.Reclassified || c.ReclassifiedFrom != supersede.RelationSupersedes {
			continue
		}
		if c.WithdrawSuppressed {
			// The edge is still in the graph, so nothing it justified is orphaned.
			// Not a withdrawal by any of the three spellings below.
			continue
		}
		switch c.Relation {
		case supersede.RelationNeither, supersede.RelationCauses, supersede.RelationReversed:
		default:
			// An unparseable verdict: nothing was decided and nothing moved, so
			// there is no edge this run withdrew.
			continue
		}
		out = append(out, supersede.WithdrawnEdge{
			NewerID:         c.NewerID,
			OlderID:         c.OlderID,
			Reason:          supersedeReclassifyReason(c.Relation),
			Written:         c.Withdrawn,
			TargetProjectID: c.TargetProjectID,
		})
	}
	return out
}

// supersedeReclassifyReason is the finding behind a reclassified row, in the same
// words Reassess uses for the same three verdicts. They are one classifier
// answering one question about one edge, so a reader who has seen one report
// reads the other without a glossary — and the reason is the part that tells a
// wrong edge from a genuinely obsolete one.
//
// SUPERSEDES is here for the row that is not a withdrawal: a live 'causes' edge
// re-judged into a supersession (#823) leaves a real graph change, and a line
// whose bracketed finding was empty would say the run did something without
// saying what.
func supersedeReclassifyReason(relation supersede.Relation) string {
	switch relation {
	case supersede.RelationSupersedes:
		return "supersedes: the newer note replaces the older one"
	case supersede.RelationNeither:
		return "neither: both notes are still true"
	case supersede.RelationCauses:
		return "causes: the older note is still independently true"
	case supersede.RelationReversed:
		return "reversed: the older note is the current one"
	}
	return ""
}

// supersedePairLines renders one line per judged pair, which is where the report
// says what the pass did with each of them.
//
// The lines are a named function rather than a loop inside runSupersede because
// the block is the report, and a report nobody can read without running the
// command is a report that goes unchecked when the wording matters.
//
// The withdrawal rows are the ones #785 is about. A live 'supersedes' edge the
// pass re-judges and that comes back denied is a real graph mutation, made
// through the same InvalidateLink path and leaving the same orphaned
// `resolved_at` as the two repair modes — so it is reported in the same shape
// they report theirs: the edge by both ids, the verdict that withdrew it, and a
// marker that claims a write only where one landed. It is the same three
// markers `--reassess` uses, and the same reasons, for the same reason: "0
// reclassified" over an edge the pass withdrew is the line a report must not
// leave standing.
//
// A row whose marker is `already gone` under --apply is one of two states — a
// concurrent pass withdrew the edge, or a concurrent pass replaced an endpoint
// and the edge cascaded away with it — and this block says neither, because the
// pass cannot tell them from where it stands and both mean the same thing to
// whoever reads it: the edge is not live, and this run did not move it.
func supersedePairLines(apply bool, classified []supersede.Classified) string {
	var b strings.Builder
	for _, c := range classified {
		// A pair this run judged and did NOT write, because the pair's opposite
		// direction was already live when the write was attempted (#806), or an
		// endpoint was replaced by a concurrent pass between the classify and the
		// write. The row is still here — a verdict was reached, and the operator
		// is owed the finding — and the marker says on the row itself that no
		// edge came of it, because a line reading as a link the pass created is
		// the one false claim this report may not make. The summary line above
		// carries the count and the repair.
		notWritten := ""
		switch {
		case c.OpposedLive:
			notWritten = "  [not written: the pair's reverse direction is already live — a concurrent pass wrote it first]"
		case c.StaleAtWrite:
			notWritten = "  [not written: an endpoint was replaced by a concurrent pass before the write]"
		}
		// The pair's live claim moved: the verdict came back as something OTHER
		// than the relation the edge carried, OR it came back as that relation
		// and the run still removed a row — which is what a 'causes' CYCLE
		// answered CAUSES does, keeping the direction it was asked about and
		// dropping the edge asserting the other one.
		//
		// Both of those are this block, and the MARKER is what tells them apart,
		// because they are two different things that happened to one pair. The
		// block's last marker used to be `already gone` — a claim about the edge
		// a concurrent pass took first — and it is also what a row fell through
		// to when the run had removed NOTHING: a live 'supersedes' edge
		// re-affirmed beside a 'causes' cycle has its own edge still in the
		// graph, so `already gone` described an edge that never left. Hence the
		// `kept` case, which is a statement and not a euphemism.
		//
		// The drop is read as the run OBSERVED it under --apply and as what it
		// READ where nothing was applied, so a dry run's row is reached at all
		// for a verdict that would only sweep — a 'causes' cycle answered CAUSES
		// is the case that fell through every row shape here and was reported as
		// a plain verdict, which said nothing about the half of the cycle it
		// would have deleted.
		if c.Reclassified && (c.Relation != c.ReclassifiedFrom || c.CausesDropped > 0 || c.CausesDroppable > 0) {
			// The markers, spelled as supersedeReassessReport spells them and padded
			// as it pads them, so a reader moving between the two reports reads one
			// vocabulary rather than two. A refused or skipped write is its own
			// marker rather than a withdrawal this run did not make, and it is
			// tested first so a row that wrote nothing is never dressed as a
			// withdrawal.
			marker := "would withdraw"
			switch {
			case c.OpposedLive, c.StaleAtWrite:
				marker = "not written"
			case c.WithdrawSuppressed:
				// The marker's own value, unchanged, and that is the point: what
				// the pass did not do is the same claim in a dry run and under
				// --apply, because --apply does not do it either (#845). The row
				// is reached at all under --apply because `Withdrawn` is false
				// and the relation differs, so it would otherwise have fallen to
				// `already gone` below — a claim that a concurrent pass removed an
				// edge that is in the graph, and one no re-run of this command can
				// fix. The clause added below is what names the true state; the
				// marker alone cannot, since `would withdraw` is also what an
				// ordinary --apply row whose edge a concurrent pass took first
				// must NOT print.
			case !apply:
				// Nothing has happened yet, so nothing is claimed — including
				// the second graph row, which the dropped-rows clause below
				// also holds back.
			case c.Withdrawn:
				marker = "withdrew   "
			case c.Relation == c.ReclassifiedFrom:
				// The edge this row is about SURVIVED — the verdict affirmed the
				// very relation it carried — and the run took rows of the OTHER
				// relation instead, which the [ +N ] clause below names. Both of
				// the markers above are false here: nothing is left to withdraw
				// and a concurrent pass removed nothing, while the edge this
				// line is about is still in the graph.
				marker = "kept        "
			default:
				// The edge IS gone and this run did not remove it: a concurrent
				// pass's invalidation won, and the row says so rather than
				// claiming the write.
				marker = "already gone"
			}
			// TWO clauses, and they are independent rather than alternatives,
			// because a single verdict can do both: a 'causes' CYCLE answered
			// CAUSES re-affirms the direction the pair was asked about AND drops
			// the edge asserting the other, so a switch that took one branch or
			// the other printed a re-link over a run that also deleted a row.
			//
			// The first names the edge the pair is NOW linked by, when the
			// verdict affirmed a relation other than the one it was judged
			// around; the second names rows the run REMOVED, in the same marker
			// supersedeReassessReport puts on its own rows for the same reason.
			extra := ""
			switch {
			case c.OpposedLive, c.StaleAtWrite:
				// No re-link clause, and saying so is the point: it would claim a
				// graph row this run declined or did not get to write, which is the
				// same false claim the marker above it exists to prevent. Only an
				// affirmative verdict carries the opposed flag (see the pass), and a
				// row that somehow does is held to the same rule rather than to
				// whatever it happens to hold. The DROPPED clause below is
				// unaffected: it is about the other relation, not about the refused
				// write.
			case c.Relation == supersede.RelationCauses, c.Relation == supersede.RelationSupersedes:
				// What the pass WROTE, and the verb distinguishes the THREE
				// things writing it can be. A relation CHANGE is a re-link, and
				// the SUPERSEDES arm here was missing entirely, so a live 'causes'
				// edge replaced by a supersession went unmentioned while the
				// summary said "1 reclassified". A relation UNCHANGED with
				// nothing dropped is a re-affirmation: the upsert re-stamped the
				// edge the row is about and kept it, and calling that a re-link
				// announced a change that had not happened. A relation UNCHANGED
				// WITH a row dropped is neither of those, and the relation test
				// alone would have called it a re-affirmation: a 'causes' edge
				// running against the timestamps is dropped and replaced by one
				// running with them, so the edge the verdict wrote is a DIFFERENT
				// edge from the one the row is about.
				verb := "re-affirmed"
				if c.Relation != c.ReclassifiedFrom || c.CausesDroppable > 0 {
					verb = "re-linked"
					if !apply {
						verb = verb + " by --apply"
					}
				}
				if c.Relation == supersede.RelationCauses {
					extra = fmt.Sprintf(", and %s as %s %s -> %s", verb,
						shortID(c.OlderID), "causes", shortID(c.NewerID))
				} else {
					extra = fmt.Sprintf(", and %s as %s %s -> %s", verb,
						shortID(c.NewerID), "supersedes", shortID(c.OlderID))
				}
			}
			// A WITHHELD withdrawal is a THIRD clause, and it is independent of the
			// two above rather than an alternative to them: a CAUSES verdict on a
			// live 'supersedes' edge leaves BOTH relations live (#845 — the
			// withdrawal is withheld and the 'causes' write is not), so that row
			// names a re-link AND says the edge it is about is still there. Only
			// the withdrawal half is withheld, which is why the clause says so
			// rather than standing in for the whole row.
			//
			// It is what makes the row a claim about the GRAPH rather than about
			// this run's intent, and it is the sentence an operator scanning rows
			// needs: `already gone` would say the edge is absent, `withdrew` that
			// this run removed it, and `kept` that the verdict affirmed it — three
			// false statements about an edge that is in the graph and should not be.
			if c.WithdrawSuppressed {
				extra += ", and the edge it would have withdrawn is STILL LIVE — this pass reports a supersedes withdrawal and never makes one; `ghost supersede --reassess --consensus 3 --apply` withdraws it only when all 3 passes agree, so read its dry run first, and `--withdraw <source> <target> --apply` removes the edge you name without asking a model at all"
			}
			// The rows the run REMOVED: counted from what it moved under
			// --apply, and counted from what it READ where nothing was applied.
			// The dry-run half is exact about the pair rather than vague, because
			// Run forecasts it off the same snapshot its own sweeps are gated on
			// and never queries for it — so the preview names the deletion instead
			// of showing a re-link that will also remove an edge.
			if apply && c.CausesDropped > 0 {
				extra += fmt.Sprintf("  [+%d causes edge dropped]", c.CausesDropped)
			} else if !apply && c.CausesDroppable > 0 {
				extra += fmt.Sprintf("  [+%d causes edge would be dropped]", c.CausesDroppable)
			}
			fmt.Fprintf(&b, "  %s  %s -> %s  [%s%s]\n",
				marker, shortID(c.NewerID), shortID(c.OlderID), supersedeReclassifyReason(c.Relation), extra)
			continue
		}
		switch c.Relation {
		case supersede.RelationSupersedes:
			fmt.Fprintf(&b, "  %s  supersedes  %s%s\n", shortID(c.NewerID), shortID(c.OlderID), notWritten)
		case supersede.RelationCauses:
			fmt.Fprintf(&b, "  %s  causes  %s%s\n", shortID(c.OlderID), shortID(c.NewerID), notWritten)
		case supersede.RelationReversed:
			fmt.Fprintf(&b, "  %s  reversed, not written: %s supersedes it\n", shortID(c.NewerID), shortID(c.OlderID))
		}
	}
	return b.String()
}

// supersedeTraceLines is the per-pair diagnosis of a pass, printed only when a
// caller asks for it. A report that shows only the edges a pass wrote cannot
// answer why an annotated pair has no edge: the pair may never have been proposed
// (candidate generation) or it may have been proposed and rejected (classifier).
// Both halves are printed so a tracker of a truth-change arc can tell which stage
// to fix from the run's own output. The knob is not a command flag: it changes no
// decision the pass makes, only what it prints, and the eval runner is its one
// caller.
func supersedeTraceLines(res supersede.Result, classified []supersede.Classified) string {
	if os.Getenv("GHOST_SUPERSEDE_TRACE") == "" {
		return ""
	}
	var b strings.Builder
	for _, p := range res.NotProposed {
		fmt.Fprintf(&b, "  TRACE %s -> %s not proposed: %s\n", shortID(p.NewerID), shortID(p.OlderID), p.Reason)
	}
	for _, c := range classified {
		fmt.Fprintf(&b, "  TRACE %s -> %s proposed: classifier verdict %s\n",
			shortID(c.NewerID), shortID(c.OlderID), string(c.Relation))
	}
	return b.String()
}

// resolveArgs is `ghost resolve`'s parsed command line, as one value rather
// than seven positional returns: --only and --only-file arrived with the repair
// scope (#698) and a call site that had to remember which string was which would
// be one transposition away from judging the wrong memories.
type resolveArgs struct {
	project  string
	source   string
	apply    bool
	reassess bool
	// only holds the --only selectors together with the --only-file lines, in
	// that order. Both flags may be given and the list is the union: the
	// supersede repair prints both forms for one set of ids, and an operator
	// who pastes both meant those ids, not a mistake worth refusing over.
	only []string
	// onlyFile is the path as typed, kept for the report line that names the
	// file the selectors came from.
	onlyFile string
	// mark and markFile name the memories to stamp resolved_at (#714), in the
	// same forms --only/--only-file take: a comma-separated list, or one id or
	// prefix per line in a file. They are separate fields rather than a mode
	// enum over one list because the two halves of a repair are both about
	// memories and an operator who gave both has asked for a command this
	// parser refuses outright — a state worth a field each and an explicit
	// check, not a mode whose value nobody can read.
	mark     []string
	markFile string
	// staleReport selects the deterministic, no-LLM stale-status candidate
	// report. It writes nothing to the store; --out writes ids for --mark-file.
	staleReport bool
	// olderThan is the age cutoff for --stale-report (default 14d).
	olderThan string
	// out is the path --stale-report writes one id per line to.
	out string
}

// hasMark reports whether the command line asked for a targeted mark. It is a
// method rather than a repeated len() test so the dispatch, the parser's
// refusal and the report cannot each spell the condition differently.
func (a resolveArgs) hasMark() bool { return len(a.mark) > 0 || a.markFile != "" }

func (a resolveArgs) hasStaleReport() bool { return a.staleReport }

// runSupersedeWithdraw implements `ghost supersede <project> --withdraw <source>
// <target> [--apply]`: the operator's own withdrawal of the named edges.
//
// It is a named function because runSupersede ends in os.Exit, and this path is
// worth driving on its own: the report is printed before the error is raised and
// the non-zero exit stays, so a request of several pairs where one write failed
// reports the edges that did land (each invalidation is its own transaction and
// a later pass will not see them again) rather than reporting nothing about a
// repair that partly happened. A refusal — an ambiguous ref, a pair with no live
// edge — writes nothing at all, so there is no partial withdrawal to report.
func runSupersedeWithdraw(ctx context.Context, store *memory.Store, logger *slog.Logger, projectName, projectID string, pairs []supersedePair, relation string, apply bool) {
	res, err := supersede.Withdraw(ctx, store, projectID, toWithdrawPairs(pairs, relation), apply, logger)
	fmt.Print(supersedeWithdrawReport(projectName, res, apply))
	// The follow-up through the SAME helpers --reassess uses, and for the same
	// reason: the resolution this edge justified is cleared by a SCOPED resolve
	// repair, and an unscoped one re-judges every resolved memory in the project
	// (#698 measured that proposing to un-hide 143 rows, about 35% of them stale).
	// One formatter and one file writer means the two repairs cannot drift into
	// printing different commands for the same situation. It is printed before
	// the error below, for the reason that error exists at all: a partial
	// withdrawal still orphaned the targets it did reach.
	if apply {
		// Scoped to the project that OWNS each target, not to the project the
		// command was named with: they are the same project for a project's own
		// edge, and different exactly for a `ghost supersede _global --withdraw`
		// whose target stayed in a project — where `ghost resolve _global
		// --reassess` resolves the selector and then finds nothing, because
		// ResolvedCandidates filters `project_id = ?` (#786).
		for _, group := range supersede.RepairableTargets(res.Links) {
			fmt.Print(printReassessFollowup(group.ProjectID, group.Targets, "ghost supersede --withdraw --apply"))
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// toWithdrawPairs maps the parsed command line onto the core's request, so the
// argv shape and the domain shape stay separate types. The relation comes from
// the FLAG rather than from each pair, because --relation applies to every
// --withdraw on the command line: a command that withdrew a 'supersedes' pair
// and a 'causes' pair under one flag has to say which is which twice, and a
// per-pair form this parser cannot express is a worse surface than one flag with
// one honest meaning.
func toWithdrawPairs(pairs []supersedePair, relation string) []supersede.WithdrawPair {
	out := make([]supersede.WithdrawPair, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, supersede.WithdrawPair{Source: p.source, Target: p.target, Relation: relation})
	}
	return out
}

// shortID is the report form of a memory id: its first eight CHARACTERS, which
// is the form every Ghost report prints and therefore the form an operator has
// on screen when they paste one into --withdraw. Ids are longer than 8 only
// because they are random, so the truncation is presentation and never a
// lookup key — the one path that resolves an id prefix does its own matching.
//
// By characters, not bytes, and that is what makes it pasteable at all. An id is
// not necessarily hex — `ghost import` writes an artifact's ids verbatim — so
// `id[:8]` on a CJK id is invalid UTF-8 on the report line and a selector the
// prefix query can never match. internal/supersede.short measures the same eight
// the same way, because the premise of the feature is that the printed id is the
// one you can hand back.
//
// The token guard reads the WHOLE id before the cut: an older store, a restored
// snapshot or a hand edit can hold a token-shaped memory id, and its first eight
// characters are a prefix of that value rather than a safe selector. Such an id
// is withheld behind the guard placeholder, as the resolve and supersede report
// lines do for token-shaped stored ids.
//
// It CUTS FIRST AND QUOTES SECOND, and both halves are load-bearing in that
// order. Quoting first would answer a different question — assemble.ShortID does
// exactly that, returning an id Token had to quote in FULL rather than truncated —
// and its answer is wrong here for the reason its own comment gives: these lines
// go to a terminal for a human to paste back, so a report column that stops
// being a selector is a regression, not a safety win. Cutting first keeps the
// column an eight-character prefix whatever the id holds, and Token then makes
// what is left of it safe to print: a hostile id (`ghost import` writes an
// artifact's ids verbatim) comes out as one quoted line rather than a line of its
// own that a reader takes for a Ghost row (#802). That is the one shape this
// renderer and assemble.ShortID deliberately disagree on, and it is why they are
// two functions and not one.
func shortID(id string) string {
	// An empty id stays empty rather than becoming the quoted empty string
	// assemble.Token renders it as: a preview column showing `""` for a row with
	// no id is noise, and an id that is empty cannot forge a line.
	if id == "" {
		return ""
	}
	if placeholder, withheld := memory.TokenGuardPlaceholder("id", id); withheld {
		return placeholder
	}
	if utf8.RuneCountInString(id) > 8 {
		id = string([]rune(id)[:8])
	}
	return assemble.Token(id)
}

// fullID is the report form of a memory id printed whole, as an operand rather
// than a reference: the guard placeholder when the whole id is token-shaped,
// otherwise assemble.Token.
func fullID(id string) string {
	if placeholder, withheld := memory.TokenGuardPlaceholder("id", id); withheld {
		return placeholder
	}
	return assemble.Token(id)
}

// parseResolveArgs parses `ghost resolve`'s arguments (everything after the
// subcommand word). Hand-rolled, matching the historical loop exactly: exactly
// one project — positionally (unchanged back-compat) or from --project, which
// takes the NEXT argument verbatim so a dash-leading name such as -x or --odd
// is a name, not a flag (a second project in any mixture keeps the historical
// "expected exactly one project" error); value flags in both "--flag value"
// and "--flag=value" forms; any other flag an unknown-flag error — which the
// caller prints and exits on. A valueless --project is an error. --reassess
// selects the repair pass over already-resolved memories (issue #640); it
// combines with --apply exactly like it does on the ordinary pass.
//
// --only/--only-file scope the repair pass to the memories it is about (#698)
// and are refused without --reassess. The ordinary pass has no resolved pool to
// narrow, so accepting them there would be two flags that parse, say nothing in
// the report and change no decision. A scope flag that yields NO selector is also
// an error rather than an absent scope: `--only "$IDS"` with IDS unset is a
// routine shell mistake, and an unscoped `--apply` is the one repair outcome
// that must never happen by accident.
//
// --mark/--mark-file name the memories to stamp resolved_at, and are refused
// with --reassess for the reason --withdraw is (#714): the two are the two
// directions of the same stamp, and a command asking for both would have two
// dry-run answers. They take the same comma-separated list and the same
// one-per-line file as --only/--only-file, and the reader is told which of the
// two repairs they asked for twice. Extracted from runResolve so the argv
// contract is unit-testable without os.Exit.
func parseResolveArgs(args []string) (resolveArgs, error) {
	var out resolveArgs
	// addRefs records the comma-separated selectors one flag value carries, and
	// refuses a value that yields none — so the check is the same whether the
	// value arrived as "--only x" or "--only=x", and neither can leave the list
	// silently empty. It is one function for both flags because the only
	// difference between them is which field the refs land in, and a second copy
	// would be a second place for the empty-value refusal to be forgotten.
	addRefs := func(flag string, dst *[]string, value string) error {
		added := 0
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				*dst = append(*dst, part)
				added++
			}
		}
		if added == 0 {
			return fmt.Errorf("%s requires at least one memory id or prefix", flag)
		}
		return nil
	}
	// projectSeen counts OCCURRENCES of a project rather than testing the value for
	// emptiness. A `project != ""` test cannot see `--project= --project ghost`: it
	// reads the empty first value as no project given, so the second one silently
	// became the scope of a run whose command line named the scope twice — and a
	// resolve pass judges and can stamp every memory in the project it settled for.
	//
	// All three spellings that name the scope — `--project X`, `--project=X` and the
	// positional — ask the same two questions through this one bool, so a project is
	// counted whether it arrived as a flag or as a word. The duplicate is asked
	// FIRST, as it is in every other parser that takes a scope: a named value
	// followed by any second value is named as the duplicate it is, and two empty
	// values stop at the first one, because with no first value there is no scope in
	// the command line to be a duplicate of.
	projectSeen := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--apply":
			out.apply = true
		case args[i] == "--reassess":
			out.reassess = true
		case args[i] == "--stale-report":
			out.staleReport = true
		case args[i] == "--older-than" && i+1 < len(args):
			if strings.TrimSpace(args[i+1]) == "" {
				return resolveArgs{}, errors.New("--older-than requires a duration like 14d")
			}
			out.olderThan = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--older-than="):
			v := strings.TrimPrefix(args[i], "--older-than=")
			if strings.TrimSpace(v) == "" {
				return resolveArgs{}, errors.New("--older-than requires a duration like 14d")
			}
			out.olderThan = v
		case args[i] == "--older-than":
			return resolveArgs{}, errors.New("--older-than requires a duration like 14d")
		case args[i] == "--out" && i+1 < len(args):
			if strings.TrimSpace(args[i+1]) == "" {
				return resolveArgs{}, errors.New("--out requires a path")
			}
			out.out = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--out="):
			v := strings.TrimPrefix(args[i], "--out=")
			if strings.TrimSpace(v) == "" {
				return resolveArgs{}, errors.New("--out requires a path")
			}
			out.out = v
		case args[i] == "--out":
			return resolveArgs{}, errors.New("--out requires a path")
		case args[i] == "--mark" && i+1 < len(args):
			if err := addRefs("--mark", &out.mark, args[i+1]); err != nil {
				return resolveArgs{}, err
			}
			i++
		case strings.HasPrefix(args[i], "--mark="):
			if err := addRefs("--mark", &out.mark, strings.TrimPrefix(args[i], "--mark=")); err != nil {
				return resolveArgs{}, err
			}
		case args[i] == "--mark":
			return resolveArgs{}, errors.New("--mark requires at least one memory id or prefix")
		case args[i] == "--mark-file" && i+1 < len(args):
			// The raw value is stored, the trimmed one is what is checked: a
			// path may legitimately contain a space, and an empty or blank one
			// is the unset-variable mistake that must not become a request that
			// names every memory in the project.
			if strings.TrimSpace(args[i+1]) == "" {
				return resolveArgs{}, errors.New("--mark-file requires a path")
			}
			out.markFile = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--mark-file="):
			v := strings.TrimPrefix(args[i], "--mark-file=")
			if strings.TrimSpace(v) == "" {
				return resolveArgs{}, errors.New("--mark-file requires a path")
			}
			out.markFile = v
		case args[i] == "--mark-file":
			return resolveArgs{}, errors.New("--mark-file requires a path")
		case args[i] == "--project":
			if i+1 >= len(args) {
				return resolveArgs{}, errors.New("--project requires a value")
			}
			if projectSeen {
				return resolveArgs{}, errors.New("expected exactly one project")
			}
			// The separate spelling refused only a missing argument, so `--project ""`
			// was the one spelling of the unset variable this parser accepted. It
			// decided nothing here (runResolve prints the usage block for an empty
			// project), but it is the same mistake and one flag is refused once.
			if args[i+1] == "" {
				return resolveArgs{}, errors.New("--project requires a value")
			}
			out.project = args[i+1]
			projectSeen = true
			i++
		case strings.HasPrefix(args[i], "--project="):
			if projectSeen {
				return resolveArgs{}, errors.New("expected exactly one project")
			}
			v := strings.TrimPrefix(args[i], "--project=")
			if v == "" {
				return resolveArgs{}, errors.New("--project requires a value")
			}
			out.project = v
			projectSeen = true
		case args[i] == "--source" && i+1 < len(args):
			out.source = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--source="):
			out.source = strings.TrimPrefix(args[i], "--source=")
		case args[i] == "--only" && i+1 < len(args):
			if err := addRefs("--only", &out.only, args[i+1]); err != nil {
				return resolveArgs{}, err
			}
			i++
		case strings.HasPrefix(args[i], "--only="):
			if err := addRefs("--only", &out.only, strings.TrimPrefix(args[i], "--only=")); err != nil {
				return resolveArgs{}, err
			}
		case args[i] == "--only":
			return resolveArgs{}, errors.New("--only requires at least one memory id or prefix")
		case args[i] == "--only-file" && i+1 < len(args):
			// The raw value is stored, the trimmed one is what is checked: a
			// path may legitimately contain a space, and an empty or blank one
			// is the unset-variable mistake that must not become an unscoped
			// repair.
			if strings.TrimSpace(args[i+1]) == "" {
				return resolveArgs{}, errors.New("--only-file requires a path")
			}
			out.onlyFile = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--only-file="):
			v := strings.TrimPrefix(args[i], "--only-file=")
			if strings.TrimSpace(v) == "" {
				return resolveArgs{}, errors.New("--only-file requires a path")
			}
			out.onlyFile = v
		case args[i] == "--only-file":
			return resolveArgs{}, errors.New("--only-file requires a path")
		case !strings.HasPrefix(args[i], "-"):
			// The positional is counted, not assigned untracked: a guard only the
			// flag arms consult cannot see it, so `ghost resolve "" b` would
			// otherwise answer for b in a command line that named the scope twice.
			if projectSeen {
				return resolveArgs{}, errors.New("expected exactly one project")
			}
			out.project = args[i]
			projectSeen = true
		default:
			return resolveArgs{}, fmt.Errorf("unknown flag %s", memory.RefusalArg("argument", args[i]))
		}
	}
	// An empty POSITIONAL is the same missing operand in the third spelling, and
	// the one that decides nothing when it is alone: runResolve prints the usage
	// block for an empty project, so `ghost resolve ""` read as a refusal while
	// having parsed as a scoped run. It is asked after the loop rather than in
	// the operand's own clause so that a command line which ALSO named a second
	// scope is still reported as the duplicate it is.
	if projectSeen && out.project == "" {
		return resolveArgs{}, errors.New("--project requires a value")
	}
	if out.staleReport {
		if out.reassess || len(out.mark) > 0 || out.markFile != "" || len(out.only) > 0 || out.onlyFile != "" {
			return resolveArgs{}, errors.New("--stale-report is a read-only candidate report; run it separately from --mark, --reassess, and --only")
		}
		if out.apply {
			return resolveArgs{}, errors.New("--stale-report writes nothing to the store; use --out to write ids for --mark-file, then run --mark --apply")
		}
	} else if out.olderThan != "" || out.out != "" {
		return resolveArgs{}, errors.New("--older-than and --out require --stale-report")
	}
	if len(out.mark) > 0 || out.markFile != "" {
		if out.reassess {
			return resolveArgs{}, errors.New("--mark stamps the memories you name and --reassess re-judges the ones ALREADY resolved; run them as two commands")
		}
		if len(out.only) > 0 || out.onlyFile != "" {
			// Unreachable in practice — --only is refused without --reassess, and
			// --mark is refused with it — but a parser that can produce a state
			// it cannot explain is a parser whose next flag will produce one it
			// can, and the message costs a line.
			return resolveArgs{}, errors.New("--mark stamps the memories you name and --only/--only-file scope the repair pass; run them as two commands")
		}
	}
	if len(out.only) > 0 || out.onlyFile != "" {
		if !out.reassess {
			return resolveArgs{}, errors.New("--only/--only-file scope the repair pass: use them with --reassess")
		}
	}
	return out, nil
}

// maxRefSelectorFileBytes bounds a --only-file / --mark-file selector file.
// Each selector is one memory id or prefix per line, so a file past this is
// not a selector list, and reading it would hand an unbounded file the whole
// of the process's memory on the resolve path.
const maxRefSelectorFileBytes = 1 << 20

// readRefSelectors reads a --only-file or a --mark-file: one memory id or 8+
// character prefix per line, '#' starting a comment, blank lines ignored. A
// comment is a WHOLE line starting with '#' (after optional leading space), which
// is what an annotated file looks like, and the id is taken verbatim from the rest
// of the line.
//
// flag is the spelling as typed, and it is the only thing that differs between the
// two callers: the format, the comment rule and every refusal are the same, and a
// second reader would be a second place for the two to disagree about which ids a
// file can name. It appears in the error messages because an operator who passed
// --mark-file and was told "read --only-file" would be sent to debug a flag they
// did not type.
//
// It used to strip from the first '#' anywhere, including mid-line, on the
// premise that a selector can never contain one — an id is hex, and so is a
// prefix of one. That stopped being true when `ghost import` made a stored id
// whatever its artifact said, and this file is the only surface that can carry
// some of those ids, so truncating one at a '#' turned it into a selector naming
// no row and the repair reported a miss for a memory it had just called
// repairable. A trailing comment therefore has to be a line of its own; the cost
// is one annotation style, and it buys an id that is still nameable.
//
// A file that yields no selectors is an error rather than an unscoped run. The
// operator pointed the pass at a file, and judging the whole project because
// the file turned out to be empty is the one outcome that must never happen by
// accident — and for --mark the same emptiness would otherwise be a mark of
// nothing, which reads as a completed no-op rather than as the refusal it is.
func readRefSelectors(flag, path string) ([]string, error) {
	// The path may be a pipe (--only-file <(cmd), /dev/stdin), which reports no
	// size, so only the read itself can be bounded. The open stays blocking: a
	// non-blocking open of a FIFO with no writer yet reads as an empty file.
	f, err := os.Open(path) // #nosec G304 -- the selector file the operator named
	if err != nil {
		return nil, fmt.Errorf("read %s %s: %w", flag, path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxRefSelectorFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s %s: %w", flag, path, err)
	}
	if len(data) > maxRefSelectorFileBytes {
		return nil, fmt.Errorf("read %s %s: selector file exceeds the size ceiling of %d bytes", flag, path, maxRefSelectorFileBytes)
	}
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		// A '#' starts a comment when it begins the line or follows whitespace, and
		// is part of the id otherwise. The rule used to be "the first '#' anywhere",
		// on the stated premise that a selector can never contain one — an id is
		// hex. `ghost import` made that false, and this file is the only surface
		// that can carry some of those ids.
		//
		// "Follows whitespace" is what keeps the old behaviour. The first attempt at
		// this rule was "a '#' only at the first non-space character", which is
		// narrower than it reads: `<id>   # the changelog note` became ONE selector,
		// prefixKey refused it as non-hex, and the repair aborted having judged
		// nothing — a file that worked now failing wholesale over its own
		// annotation. So a comment is a '#' that starts a word, and the one shape
		// that costs is an id containing " #", which no comment rule can have both
		// ways.
		if idx := strings.IndexByte(line, '#'); idx > 0 && (line[idx-1] == ' ' || line[idx-1] == '\t') {
			line = line[:idx]
		}
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s %s names no memory ids or prefixes", flag, path)
	}
	return out, nil
}

// resolveUsage is the help for `ghost resolve`: stderr when the project comes
// out empty (a usage error, exit 1), stdout for -h/--help (see handleHelp).
// One text for both, so the two can never drift.
const resolveUsage = `Usage: ghost resolve <project> [flags]

Flags:
  --apply         Stamp resolved_at on confirmed memories (default is dry-run/preview)
  --reassess      Re-judge memories that are ALREADY resolved and, with --apply,
                  clear resolved_at on the ones that now come back KEEP. This is
                  how a wrong resolution is repaired.
  --stale-report  Print a deterministic, no-LLM report of stale status-note
                  candidates (no store writes). Buckets rows by heuristic:
                  release/PR/merge/rollout activity near a date, "as of <date>",
                  "not pushed", "awaiting", and "in progress". Only unpinned,
                  non-persistent, non-preference/convention, unresolved rows with
                  no valid_until, older than --older-than, are listed. Prints id, date, and a
                  one-line preview; --out writes one id per line for --mark-file.
                  For _global, where --mark refuses, ids print in full: set
                  valid_until on selected ones with ghost_memory_update.
  --older-than d  With --stale-report: age cutoff (default 14d). Accepts Nd
                  (days) or a Go duration like 336h.
  --out p         With --stale-report: write one memory id per line to p.
  --mark ids      Stamp resolved_at on THESE memories, on your say-so: a
                  comma-separated list of memory ids, or of 8+ character
                  prefixes. Nothing is classified, so no harness is called and
                  nothing is billed. A full id is taken as given whatever its
                  shape (an imported one can hold a space, a dash or a '#'); an
                  ambiguous prefix is refused with the matches listed, and a
                  memory already resolved is reported as a no-op. --source is
                  not used. Cannot be combined with --reassess (they are the two
                  directions of the same stamp; run them as two commands).
  --mark-file p   With --mark: the same list, read from a file, one id or prefix
                  per line. For a list too long to type on one line.
  --only ids      With --reassess: judge only these memories — a comma-separated
                  list of memory ids, or of 8+ character hex prefixes of them.
                  A full id is taken as given whatever its shape (an imported
                  one can hold a space, a dash or a '#'); the hex rule is about
                  a prefix. An id holding a comma cannot be named here, because
                  this list is comma-separated — --only-file can, and an id
                  holding a newline is reachable through neither.
  --only-file p   With --reassess: the same, read from a file: one id or prefix
                  per line. A '#' starts a comment when it begins the line or
                  follows whitespace, so "<id>   # note" annotates and
                  "<id>#note" is one id. For a list too long to type on one line.
  --source string CLI harness to classify through: claude-code, opencode,
                  codex, goose, or antigravity (which runs through claude).
                  Defaults to the calling harness (detected
                  from the environment and process ancestry); an undetectable
                  caller is an error.
  --project string Project name; an alternative to the positional form that
                  takes the next argument verbatim, so dash-prefixed names work.

Marks resolved-evidence memories so they drop from session-start injection
(still searchable). Runs through the configured CLI harness of the calling
session (--source overrides; otherwise detected from the environment and process
ancestry — an undetectable caller is an error, never a fallback to a different
harness). The harness owns its authentication and billing.

Scope a repair with --only or --only-file rather than running a bare
--reassess: an unscoped repair re-judges EVERY resolved memory in the project,
and on a real store that proposed un-hiding memories which had been resolved
for good reasons. "ghost supersede <project> --reassess --consensus 3 --apply"
prints the exact --only command that repairs what its withdrawal left resolved. Scoping
narrows which memories are judged and nothing else — a live 'supersedes' edge, a
correction pairing and the KEEP cache all still hold a judged row back.

--mark is the other repair, and the one for a memory no pass will propose: an
operator who has read a newer note in the same project saying the older one's fix
landed knows the older one is finished, and nothing in the pass can see that — the
note may hold no resolution keyword at all. --mark names the memories instead of
asking a model about them, which is also why it needs no harness and no --source.
It writes the same resolved_at the pass writes, through the same store path, so
it also writes the 'resolve' history row every writer appends — with YOU as the
performer, which is the only resolve row in the database that can say a person
decided it rather than a classifier. It also drops the row's KEEP cache entry, so
the pass does not report the row as cached-KEEP and bring it straight back after
any edit. The inverse is --reassess --only, and every --mark --apply report prints
the exact command for the memories it just stamped. A dry run prints none: it
stamped nothing, so a repair command would name memories the run never touched.
`

// runResolveMark implements `ghost resolve <project> --mark <ids> [--apply]`:
// the operator's own mark of the memories they name (#714).
//
// It is a named function because runResolve calls os.Exit on every error path,
// and this one is worth driving on its own: it asks no model anything, so the
// report's whole content is what the operator named and what became of it.
//
// The report is printed BEFORE the error is raised and the non-zero exit stays,
// and the two are not in tension here: the write is one transaction over the
// whole request, so an error is a rollback and the report is saying "none of
// these moved" rather than describing a partial mark. A refusal — an ambiguous
// ref, a memory another project owns — writes nothing at all, so there is no
// partial mark to report there either.
func runResolveMark(parsed resolveArgs, apply bool) {
	projectName := parsed.project
	// The list is read here rather than in the parser because it is file IO:
	// parseResolveArgs stays a pure function of argv, and a missing or unreadable
	// file is a usage error an operator can act on. The union is built into a
	// fresh slice so the file's lines cannot land in the parsed args' backing
	// array.
	refs := append([]string{}, parsed.mark...)
	if parsed.markFile != "" {
		fromFile, ferr := readRefSelectors("--mark-file", parsed.markFile)
		if ferr != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", ferr)
			os.Exit(1)
		}
		refs = append(refs, fromFile...)
	}

	_, logger, store := bootstrap(os.Stderr, cliLogLevel(), failOnConfig)
	defer store.Close() //nolint:errcheck
	ctx := context.Background()
	projectID := resolveProjectOrExit(ctx, store, projectName)

	// The performer on the 'resolve' history row. Not a harness name: nothing was
	// classified here, and recording the calling harness would make the one row
	// that can say a person decided this look like a model's verdict — which is
	// the whole reason this write is a supported command rather than SQL.
	res, err := resolve.Mark(ctx, store, resolve.MarkRequest{
		ProjectID:  projectID,
		Refs:       refs,
		Provenance: memory.Provenance{Agent: markPerformer},
		Apply:      apply,
	}, logger)
	fmt.Print(resolveMarkReport(projectName, res, apply))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// markPerformer is the `agent` value on the history row an operator's mark
// writes. It names the KIND of performer, not a person: the column's vocabulary
// elsewhere is harness source tokens, and inventing a per-user identity here
// would put an unverified claim in a column whose whole purpose is being
// trustworthy. "operator" says what a reader of the history actually needs to
// know — this stamp was a person's decision, and no classifier was asked.
const markPerformer = "operator"

// resolveMarkReport renders the --mark result: the one-line summary, one row per
// named memory carrying its own text, and the command that undoes the whole
// request.
//
// The per-memory row is the point of the pass. An operator burying a memory has
// to be able to confirm from the output that it was the one they meant, which is
// the same reason the withdrawal report prints the memory its edge was burying —
// and a memory buried by mistake is invisible afterwards, so the check has to
// happen here or not at all.
//
// Every row carries a marker rather than being left to the absence of one, for
// the same reason the withdrawal report has four: a row this call did not stamp
// is one of four different things, and a report that grouped them as "not marked"
// would claim a state the reader cannot act on. "already resolved" is the issue's
// no-op, "pinned" and "standing category" are the store's guard, and "FAILED" is
// this run's own broken write.
func resolveMarkReport(projectName string, res resolve.MarkResult, apply bool) string {
	// A request that named nothing says nothing. It always came with an error — a
	// refused ref is the only way to get here, and a refusal writes nothing at
	// all — so a header reading "0 named, marked resolved 0" above that error is
	// a report about a corpus nobody asked about, printed as though it were the
	// answer. The same rule supersedeWithdrawReport follows, for the same reason.
	if res.Resolved == 0 {
		return ""
	}
	verb := "would mark resolved"
	count := 0
	for _, m := range res.Memories {
		if m.AlreadyResolved || m.Pinned || m.ExemptCategory || m.PersistentTier {
			continue
		}
		count++
	}
	if apply {
		verb = "marked resolved"
		count = res.Marked
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d named, %s %d, %d already resolved, %d pinned, %d in a standing category, %d persistent tier, %d declined\n",
		lifecycleProjectLabel(projectName), res.Resolved, verb, count, res.AlreadyResolved, res.Pinned, res.ExemptCategory, res.PersistentTier, res.Declined)
	for _, m := range res.Memories {
		// The default is the CLAIM, not the absence of one, and that ordering is
		// deliberate: a state this switch does not know about must fall through
		// to a marker that says nothing was stamped, never to the success. The
		// store re-checks its eligibility guard at write time, so a row pinned or
		// recategorized between the read and the write is declined SILENTLY, and a
		// memory buried by mistake is invisible afterwards — an operator told
		// "marked" will not look for it again.
		marker := "would mark"
		if apply {
			marker = "not marked"
		}
		switch {
		case m.Marked:
			marker = "marked"
		case m.MarkFailed:
			marker = "FAILED"
		case m.AlreadyResolved:
			// The issue's no-op, and it is not a success: nothing was written on
			// this row's account, including no history row, because a history row
			// records a write and no write happened.
			marker = "already resolved"
		case m.Pinned:
			marker = "pinned"
		case m.ExemptCategory:
			marker = "standing category"
		case m.PersistentTier:
			marker = "persistent tier"
		case m.Declined:
			marker = "not marked (no longer eligible: pinned, recategorized, or moved since this call read it)"
		}
		fmt.Fprintf(&b, "  %s  %s  [%s]  %s\n", marker, shortID(m.ID), m.Category, displayStored(m.Content, m.Category, 70))
	}
	if !apply && count > 0 {
		b.WriteString("\nRe-run with --apply to stamp these resolved.\n")
	}
	// The inverse, and only under --apply: a dry run stamped nothing, so naming
	// a repair for it would be a command for a change that has not happened.
	//
	// It is rendered by internal/followup, the same renderer the supersede
	// repairs use, so the two halves of a repair cannot print different commands
	// for the same situation — and that renderer quotes a project name holding a
	// space or a metacharacter, which is what makes the command run at all.
	if apply {
		if stamped := markStampedIDs(res.Memories); len(stamped) > 0 {
			cmd, viaFileOnly, unnameable := followup.ResolveCommand(projectName, stamped)
			// Both buckets through internal/followup's own renderer, which is the
			// one the two MCP surfaces print them with — so a stored id is spelled
			// the same way by every surface that has to print one, and the rule is
			// decided beside the command that refused to carry the id.
			viaFileText, unnameableText := followup.RenderUncarriedIDs(viaFileOnly, unnameable)
			if cmd != "" {
				fmt.Fprintf(&b, "\nTo put any of these back into session injection, clear the stamp on exactly them:\n  %s\n", cmd)
				if _, withheld := memory.TokenGuardPlaceholder("project", projectName); withheld {
					b.WriteString("  (name the project in place of '<project-withheld>'; the stored project id was withheld)\n")
				}
			}
			if len(viaFileOnly) > 0 {
				// Named rather than dropped, for internal/followup's reason: `--only`
				// splits on commas, so an id holding one is not nameable by that flag
				// however it is quoted, and an operator told nothing would run the
				// command above, clear fewer memories than this run stamped, and
				// report a repair that did not happen.
				fmt.Fprintf(&b, "  (%d id(s) hold a comma, which --only cannot carry, so they are named here; put each on\n"+
					"   its own line in a file and use --only-file)\n", len(viaFileOnly))
				b.WriteString(viaFileText)
			}
			if len(unnameable) > 0 {
				fmt.Fprintf(&b, "  (%s)\n", followup.UnnameableExplanation(unnameable))
				b.WriteString(unnameableText)
			}
		}
	}
	return b.String()
}

// markStampedIDs is the ids THIS call stamped, in the order they were reported.
// Only stamped rows: the follow-up is for memories this run buried, and a row
// that was already resolved before it ran is not something the command would
// change — naming it would send the operator to clear a stamp an earlier pass
// owns.
func markStampedIDs(rows []resolve.MarkedMemory) []string {
	out := make([]string, 0, len(rows))
	for _, m := range rows {
		if m.Marked {
			out = append(out, m.ID)
		}
	}
	return out
}

// resolveSummaryLine renders the one-line resolve result, including the
// deterministic KEEP vetoes and the UNKNOWN verdicts that remain eligible for a
// later pass. The stale count is appended only when it is non-zero, so a pass
// that stamped everything it confirmed reads exactly as it did before #1052.
func resolveSummaryLine(projectName string, res resolve.Result, apply bool, confirmed int, calls int) string {
	verb := "would resolve"
	count := confirmed
	if apply {
		verb = "resolved"
		count = res.Resolved
	}
	line := fmt.Sprintf("%s: %d loaded, %d after prefilter, %d confirmed evidence, %d KEEP vetoed, %d KEEP cached, %d UNKNOWN, %s %d (%d classify call(s))",
		lifecycleProjectLabel(projectName), res.Loaded, res.Candidates, res.Confirmed+res.Superseded+res.Corrected,
		res.Vetoed, res.Skipped, res.Unknown, verb, count, calls)
	// A confirmed row another writer rewrote while it was being classified is not
	// stamped (#1052). It is named here rather than silently missing from the
	// resolved count, because "resolved 0" with no reason reads as a pass that
	// found nothing rather than one that found something whose text had moved.
	if res.Stale > 0 {
		line += fmt.Sprintf(", %d skipped as stale", res.Stale)
	}
	return line + "\n"
}

// reassessSummaryLine renders the one-line --reassess result. The counts are
// per outcome, "still asserted" being the rows Run would re-stamp for free (a
// live supersedes edge or a correction pairing) and therefore refuses to clear.
// The verb reports what --apply would clear, or what it cleared — reKept counts
// the rows judged, Cleared the rows actually written — so a repair is never
// reported as larger than it was.
//
// A scoped run says how much of the project it looked at. "40 already resolved"
// would be a lie the moment --only narrowed the pool: the operator needs to see
// that 3 of 143 rows were judged, because the 140 they did not judge are the
// ones the flag exists to leave resolved (#698).
func reassessSummaryLine(projectName string, res resolve.ReassessResult, apply bool, reKept int, calls int) string {
	verb := "would clear resolved_at for"
	count := reKept
	if apply {
		verb = "cleared resolved_at for"
		count = res.Cleared
	}
	scoped := ""
	if res.Pool > res.Loaded {
		scoped = fmt.Sprintf("%d of %d already resolved judged", res.Loaded, res.Pool)
	} else {
		scoped = fmt.Sprintf("%d already resolved", res.Loaded)
	}
	return fmt.Sprintf("%s: %s, %d KEEP vetoed, %d KEEP cached, %d still RESOLVED, %d still asserted by a link or correction, %d UNKNOWN, %s %d (%d classify call(s))\n",
		lifecycleProjectLabel(projectName), scoped, res.Vetoed, res.Cached, res.StillResolved, res.Demoted, res.Unknown, verb, count, calls)
}

// reassessMissLines renders one line per selector that named no memory the
// repair could judge, so a mistyped id is visible in the run that ignored it
// rather than discovered later as a resolution that was never repaired. Empty
// for an unscoped pass, and for a scoped run in which every selector matched.
func reassessMissLines(res resolve.ReassessResult) string {
	if len(res.Misses) == 0 {
		return ""
	}
	var b strings.Builder
	for _, m := range res.Misses {
		fmt.Fprintf(&b, "  %s  not judged: %s\n", memory.GuardedToken("id", m.Spec), m.Reason)
	}
	return b.String()
}

// reassessHeldLines renders one line per already-resolved row the repair leaves
// resolved, naming what holds it. The summary counts those rows; this is what an
// operator acts on, and the two reasons a row stays resolved need different
// remedies — a live 'supersedes' edge is undone by `ghost supersede --withdraw`,
// a correction pairing is undone by nothing and can only be READ, which is why
// the report has to name the correction rather than say "a correction".
//
// The ids print WHOLE, unlike every other id on a Ghost report, and unlike
// shortID beside them on this one. These are operands rather than references:
// the supersedes source is what --withdraw takes, the held row's own id is what a
// scoped repair names, and the correction's id is a note somebody has to go and
// read. An eight-character abbreviation of any of them turns a repair that was
// already in hand into a second lookup.
//
// The row's own text is rendered through displayStored, like every other stored
// line here, so a held row holding a credential has it withheld whole: the
// report is text an operator pastes into a shell, and the write-boundary guard
// is not retroactive.
func reassessHeldLines(held []resolve.HeldMemory) string {
	var b strings.Builder
	for _, h := range held {
		reason := h.Reason()
		if reason == "" {
			// Unreachable from Reassess, which only lists rows it has a hold
			// for. Defaulted rather than skipped, so a future caller that
			// reaches it prints the row and an operator can see it, instead of a
			// count with a silently shorter list under it.
			reason = "held by an unnamed assertion"
		}
		// The id goes through fullID rather than printing whole, which is what
		// this line did: a well-formed id is Token's bare case and prints
		// byte-identical, so the operand is still pasteable, an id holding a
		// newline is quoted instead of starting a line of its own, and a
		// token-shaped id is withheld behind the guard placeholder.
		fmt.Fprintf(&b, "  %s  [%s]  %s  %s\n", fullID(h.Memory.ID), h.Memory.Category, reason,
			displayStored(h.Memory.Content, h.Memory.Category, 70))
	}
	return b.String()
}

// reassessRoundsLine reports the hold-back re-check's own cost, and only when it
// cost something: a run whose first re-check settled everything has no fixed
// point to announce, and a line an operator learns to skip is a line that stops
// being read when it matters. A run that iterated says so, because a repair
// settled over three rounds is not the answer a single re-check would have given
// and an operator reading the list is entitled to know that.
//
// A bound reached with a row still changing is a different sentence, and not a
// variant of the first: the repair is short of its fixed point, so a further pass
// may clear more, and saying only "N rounds" would read as a completed re-check.
func reassessRoundsLine(res resolve.ReassessResult) string {
	switch {
	case res.BoundHit:
		return fmt.Sprintf("  hold-back re-checked %d round(s) and stopped at its bound: a further pass may clear more\n", res.Rounds)
	case res.Rounds > 1:
		return fmt.Sprintf("  hold-back re-checked %d round(s) to reach its fixed point\n", res.Rounds)
	}
	return ""
}

// runResolve is the CLI entry for `ghost resolve`. It marks resolved-evidence
// memories (concluded work: findings, changelog notes, PR locators) so they
// drop out of session-start injection while staying searchable. Cheap local
// keyword prefilter proposes candidates; a deterministic KEEP veto settles the
// ones that state a standing rule or an open problem for free; the hosting CLI
// harness adjudicates the rest in batches with a fresh-session question biased
// to KEEP, and a RESOLVED must name what closed the note. Explicit KEEP
// verdicts are cached by content hash so a converged project makes no calls;
// UNKNOWN replies remain eligible for a later pass. Dry-run by default; --apply
// writes resolved_at and the cache.
// Re-runnable and reversible: any later Upsert/UpdateMemory of a memory clears
// its resolved_at, and `ghost resolve --reassess` re-judges the rows this pass
// already stamped. The stop hook spawns `ghost lifecycle` detached
// (internal/mcpinit/stophook.go); its resolve phase runs this with --apply.
func runResolve() {
	parsed, parseErr := parseResolveArgs(os.Args[2:])
	if parseErr != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", parseErr)
		os.Exit(1)
	}
	projectName, apply, reassess := parsed.project, parsed.apply, parsed.reassess
	if projectName == "" {
		fmt.Fprint(os.Stderr, resolveUsage)
		os.Exit(1)
	}

	// --mark and --stale-report are dispatched BEFORE the harness is detected or
	// spawned: neither judges with an LLM, so neither can spawn a harness, bill a
	// call, or need --source.
	if parsed.hasMark() {
		runResolveMark(parsed, apply)
		return
	}
	if parsed.hasStaleReport() {
		runResolveStaleReport(parsed)
		return
	}

	source, err := detectPhaseSource(parsed.source)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	cfg, logger, store := bootstrap(os.Stderr, cliLogLevel(), failOnConfig)
	defer store.Close() //nolint:errcheck
	ctx, stopSignals := maintenanceContext()
	defer stopSignals()

	projectID := resolveProjectOrExit(ctx, store, projectName)
	applyPhaseModel(cfg.CLI.ModelResolve, source)
	provider, err := buildClassifyProviderForSource(cfg, source)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: ghost resolve %v\n", err)
		os.Exit(1)
	}
	cls := resolve.NewResolutionClassifier(provider)
	cls.SetLogger(logger)

	if reassess {
		// The scope is read here rather than in the parser because it is file
		// IO: parseResolveArgs stays a pure function of argv, and a missing or
		// unreadable file is a usage error an operator can act on. The union is
		// built into a fresh slice so the file's lines cannot land in the parsed
		// args' backing array.
		only := append([]string{}, parsed.only...)
		if parsed.onlyFile != "" {
			fromFile, ferr := readRefSelectors("--only-file", parsed.onlyFile)
			if ferr != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", ferr)
				os.Exit(1)
			}
			only = append(only, fromFile...)
		}
		res, reKept, err := resolve.Reassess(ctx, store, cls, projectID, apply, resolve.Scope{Only: only}, logger)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		fmt.Print(reassessSummaryLine(projectName, res, apply, len(reKept), cls.Calls()))
		fmt.Print(reassessRoundsLine(res))
		fmt.Print(reassessMissLines(res))
		fmt.Print(reassessHeldLines(res.Held))
		fmt.Print(memoryLines(reKept))
		if !apply && len(reKept) > 0 {
			fmt.Println("\nRe-run with --apply to return these to session injection.")
		}
		return
	}

	res, confirmed, err := resolve.Run(ctx, store, cls, projectID, apply, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(resolveSummaryLine(projectName, res, apply, len(confirmed), cls.Calls()))
	if res.Superseded > 0 || res.Corrected > 0 {
		fmt.Printf("  (%d via supersedes links, %d via correction pairing, %d via LLM)\n",
			res.Superseded, res.Corrected, res.Confirmed)
	}
	fmt.Print(memoryLines(confirmed))
	if !apply && res.Confirmed+res.Superseded+res.Corrected > 0 {
		fmt.Println("\nRe-run with --apply to mark these resolved.")
	}
}

// runResolveStaleReport implements `ghost resolve <project> --stale-report`:
// it prints the report, writes the ids to --out, and writes nothing to the store.
func runResolveStaleReport(parsed resolveArgs) {
	projectName := parsed.project
	older := parsed.olderThan
	if older == "" {
		older = "14d"
	}
	olderThan, err := resolve.ParseOlderThan(older)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	_, _, store := bootstrap(os.Stderr, cliLogLevel(), failOnConfig)
	defer store.Close() //nolint:errcheck
	ctx := context.Background()
	projectID := resolveProjectOrExit(ctx, store, projectName)

	res, err := resolve.RunStaleReport(ctx, store, projectID, olderThan, time.Now().UTC())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(resolveStaleReportText(projectName, projectID, res))
	if parsed.out != "" {
		if err := os.WriteFile(parsed.out, []byte(res.IDLines()), 0600); err != nil {
			fmt.Fprintf(os.Stderr, "error: write --out: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "wrote %d id(s) to %s\n", len(res.Candidates)-res.Unwritable(), parsed.out)
	}
}

// staleReportID is a stored id as the stale report prints it: whole or the
// short form, and the guard's placeholder for a token-shaped one. The guard reads
// the whole id first, because a prefix cut from a token no longer matches it.
func staleReportID(id string, whole bool) string {
	if whole {
		return fullID(id)
	}
	return shortID(id)
}

// resolveStaleReportText renders the report. _global rows print whole ids,
// because ghost_memory_update looks an id up exactly.
func resolveStaleReportText(projectName, projectID string, res resolve.StaleReport) string {
	var b strings.Builder
	label := lifecycleProjectLabel(projectName)
	fmt.Fprintf(&b, "%s: stale-status candidates older than %s (cutoff %s): %d\n",
		label, res.OlderThan, res.Cutoff.UTC().Format("2006-01-02"), len(res.Candidates))
	if projectID == memory.GlobalProjectID {
		b.WriteString("  _global: --mark refuses this project; set valid_until on selected ids with ghost_memory_update.\n")
	}
	if len(res.Candidates) == 0 {
		return b.String()
	}
	if n := res.Unwritable(); n > 0 {
		fmt.Fprintf(&b, "  %d id(s) are token-shaped or cannot be written one per line; --out leaves them out.\n", n)
	}
	byBucket := map[string][]resolve.StaleCandidate{}
	for _, c := range res.Candidates {
		byBucket[c.Heuristic] = append(byBucket[c.Heuristic], c)
	}
	for _, h := range resolve.Heuristics {
		rows := byBucket[h]
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n[%s] %d\n", h, len(rows))
		for _, c := range rows {
			hint := ""
			if c.NewerID != "" {
				hint = fmt.Sprintf("  hint: newer row %s mentions %s", staleReportID(c.NewerID, false), c.NewerVersion)
			}
			id := staleReportID(c.Memory.ID, projectID == memory.GlobalProjectID)
			fmt.Fprintf(&b, "  %s  %s  %s%s\n",
				id,
				resolve.FormatCreatedDate(c.Memory.CreatedAt),
				displayStored(c.Memory.Content, c.Memory.Category, 72),
				hint)
		}
	}
	if projectID != memory.GlobalProjectID && len(res.Candidates) > 0 {
		b.WriteString("\nReview the list, then mark selected ids: ghost resolve <project> --mark-file <file> --apply\n")
	}
	return b.String()
}

// memoryLines renders the per-memory listing the two resolve listings share: one
// line per memory, its short id, its category, and its own first line at the
// listing's 70 characters — withheld whole if the row holds a credential, since
// the input is the stored corpus and the write-boundary guard is not retroactive.
//
// It is a function because both call sites were inline loops in runResolve, and
// runResolve cannot be called from a test: it opens a store, builds a harness
// provider and calls os.Exit. The property these lines are responsible for — what
// a caller is shown about each memory it decided on — was therefore untestable, and
// the two commands print the same line for the same reason, so one renderer is the
// whole of both sites rather than a place for them to drift apart.
func memoryLines(memories []memory.Memory) string {
	var b strings.Builder
	for _, m := range memories {
		fmt.Fprintf(&b, "  %s  [%s]  %s\n", shortID(m.ID), m.Category, displayStored(m.Content, m.Category, 70))
	}
	return b.String()
}

// refusalReasons counts how many of the store's refusal kinds a reflect round
// hit, each argument being that kind's drop count. The "Applied: nothing"
// summary prints its mixed line whenever this is two or more.
func refusalReasons(counts ...int) int {
	n := 0
	for _, c := range counts {
		if c > 0 {
			n++
		}
	}
	return n
}

// reflectRefusals is what a round's refusals add up to, by reason: the four
// kinds the store reports and the report names. It is a type rather than four
// loose counts because the reasons are counted together and read apart — a
// proposal held back because its memory was written in the same second the
// window opened is not a change that happened while the harness was answering,
// and folding the two into one number is what produced that false report
// (#1745).
type reflectRefusals struct {
	// scopeRefused is the merges whose sources' scopes disagree (#1492).
	scopeRefused int
	// changed is the proposals whose claimed row changed or was deleted while
	// the harness was answering (#1051).
	changed int
	// sameSecond is the proposals whose claimed row was written in the same
	// second the consolidation window opened (#1745).
	sameSecond int
	// overflowed is the merges that folded more decision links than one
	// source_ref can carry (#1228).
	overflowed int
	// overflowLinks is how many decision links those overflowing merges stood
	// for.
	overflowLinks int
	// credDropped is the proposals dropped because they held a token-shaped
	// value (#1565).
	credDropped int
	// refusalKept is the number of preserved rows kept only because a
	// scope/overflow refusal named them. They are preserved per contract but
	// are not a reason to suppress the skip fingerprint.
	refusalKept int
}

// dropped is every refused emission, whatever the reason: the ones whose
// claimed row moved and the ones held back by the window's fail-safe.
func (r reflectRefusals) dropped() int { return r.changed + r.sameSecond }

func reflectPreservedNote(actionablePreserved int, refusals reflectRefusals) string {
	if actionablePreserved > 0 && refusals.dropped() > 0 {
		return fmt.Sprintf("%d memory(ies) were kept untouched (edited, saved, or claimed by a dropped emission), and %s were dropped; not recording the skip fingerprint so the next run re-merges them", actionablePreserved, refusals.droppedPhrase())
	}
	if actionablePreserved > 0 {
		return fmt.Sprintf("%d memory(ies) were kept untouched (edited, saved, or claimed by a dropped emission); not recording the skip fingerprint so the next run re-merges them", actionablePreserved)
	}
	if refusals.dropped() > 0 {
		return fmt.Sprintf("%s and were dropped; not recording the skip fingerprint so the next run can consolidate the project again", refusals.claimedPhrase())
	}
	return ""
}

// droppedPhrase names the refused emissions for the note that counts them
// beside the rows that were kept untouched.
func (r reflectRefusals) droppedPhrase() string {
	switch {
	case r.changed > 0 && r.sameSecond > 0:
		return fmt.Sprintf("%d emission(s) claiming a row that changed or was deleted and %d held back because their memory was written in the same second this pass started", r.changed, r.sameSecond)
	case r.sameSecond > 0:
		return fmt.Sprintf("%d emission(s) held back because their memory was written in the same second this pass started", r.sameSecond)
	default:
		return fmt.Sprintf("%d emission(s) claiming a row that changed or was deleted", r.changed)
	}
}

// claimedPhrase names the refused emissions for the note that stands alone,
// when no row was kept untouched to put them beside.
func (r reflectRefusals) claimedPhrase() string {
	switch {
	case r.changed > 0 && r.sameSecond > 0:
		return fmt.Sprintf("%d emission(s) claimed a memory that changed or was deleted while consolidation ran and %d were held back because their memory was written in the same second this pass started", r.changed, r.sameSecond)
	case r.sameSecond > 0:
		return fmt.Sprintf("%d emission(s) were held back because their memory was written in the same second this pass started", r.sameSecond)
	default:
		return fmt.Sprintf("%d emission(s) claimed a memory that changed or was deleted while consolidation ran", r.changed)
	}
}

// reportAppliedNothing prints why a round that wrote nothing wrote nothing.
//
// The reasons are named apart, because each asks the next run for something
// different. A claim on a row that changed or was deleted asks the next run to
// re-merge it. A merge whose sources' scopes disagree is permanent, and so is
// a merge that overflowed one source_ref. A proposal held back because its
// memory was written in the SAME SECOND the window opened is neither: nothing
// changed, the refusal is the window's fail-safe comparison and not an edit,
// and the next pass — a second later — can apply it (#1745). Reporting that
// one as a concurrent change told the operator a memory moved when nothing
// did.
//
// Each single-reason line prints only when its reason is the round's SOLE one,
// and a round with more than one prints the mixed line carrying every count.
func reportAppliedNothing(w io.Writer, r reflectRefusals) {
	switch {
	case r.overflowed > 0 && r.changed == 0 && r.sameSecond == 0 && r.scopeRefused == 0 && r.credDropped == 0:
		_, _ = fmt.Fprintf(w, "Applied: nothing — every consolidation proposal folded more decision links than one source_ref can hold (%d link(s), %d-byte bound) and was dropped\n", r.overflowLinks, memory.MaxSourceRefLen)
		_, _ = fmt.Fprintln(w, "  the decisions it merged are left live, each still linked to its own decision; split the merge, or record the memory by hand")
	case r.scopeRefused > 0 && r.changed == 0 && r.sameSecond == 0 && r.overflowed == 0 && r.credDropped == 0:
		_, _ = fmt.Fprintln(w, "Applied: nothing — every consolidation proposal merged memories whose scopes disagree, and was refused")
		_, _ = fmt.Fprintln(w, "  every source is left exactly as it is, under its own scope; merge them by hand under one scope if they really are one fact")
	case refusalReasons(r.scopeRefused, r.changed, r.sameSecond, r.overflowed, r.credDropped) >= 2: // Mixed reasons: each is counted, so neither a scope refusal nor an
		// overflow is folded into the concurrent-edit line below, and a
		// concurrent edit is not hidden. Any two of them make a mix; an
		// overflow beside a concurrent edit is one too, scope refusal or not.
		// The same-second count is added only when there is one, so a round
		// without it reads exactly as it always did.
		line := fmt.Sprintf("Applied: nothing — every consolidation proposal was refused: %d merged memories whose scopes disagree, %d claimed a memory that changed or was deleted while consolidation ran, %d folded more decision links than one source_ref can hold", r.scopeRefused, r.changed, r.overflowed)
		if r.sameSecond > 0 {
			line += fmt.Sprintf(", %d were held back because their memories were written in the same second this pass started", r.sameSecond)
		}
		if r.credDropped > 0 {
			line += fmt.Sprintf(", %d held a credential value", r.credDropped)
		}
		_, _ = fmt.Fprintln(w, line)
		_, _ = fmt.Fprintln(w, "  every memory those proposals named is left exactly as it is")
		if r.credDropped > 0 {
			_, _ = fmt.Fprintln(w, "  the project is unchanged, so a stored memory holding that value is still there: remove or correct it by hand")
		}
	case r.sameSecond > 0 && r.changed == 0 && r.credDropped == 0:
		_, _ = fmt.Fprintf(w, "Applied: nothing — %d consolidation proposal(s) were held back because their memories were written in the same second this pass started, so none could be written\n", r.sameSecond)
		_, _ = fmt.Fprintln(w, "  nothing changed: run the pass again to apply them, and those memories are older by then")
	case r.changed == 0:
		_, _ = fmt.Fprintln(w, "Applied: nothing — every consolidation proposal this round held a credential value and was dropped")
		_, _ = fmt.Fprintln(w, "  the project is unchanged, so a stored memory holding that value is still there: remove or correct it by hand")
	default:
		_, _ = fmt.Fprintln(w, "Applied: nothing — every consolidation proposal claimed a memory that changed or was deleted while consolidation ran, so none could be written")
		_, _ = fmt.Fprintln(w, "  those memories are left exactly as they are; a dropped claim overwrites nothing and resurrects nothing")
	}
}
