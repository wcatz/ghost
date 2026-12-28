package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/embedding"
	"github.com/wcatz/ghost/internal/linking"
	"github.com/wcatz/ghost/internal/mcpinit"
	"github.com/wcatz/ghost/internal/mcpserver"
	"github.com/wcatz/ghost/internal/memory"
)

// mcpUsage is the help for the bare `ghost mcp` server command: stdout for
// -h/--help (see handleHelp), so a help request never opens the store the
// server would bootstrap.
const mcpUsage = `Usage: ghost mcp

Starts the MCP server on stdio. MCP clients (Claude Code, opencode, codex,
goose, Antigravity) spawn this themselves; it is not meant to be run by hand. Configure a
client with ghost mcp init.
`

// runMCP starts ghost as an MCP server on stdio.
func runMCP() {
	if isTerminal() {
		fmt.Fprintln(os.Stderr, "Starting MCP server on stdio (meant to be called by Claude Code).")
		fmt.Fprintln(os.Stderr, "To set up the integration, run: ghost mcp init")
		fmt.Fprintln(os.Stderr, "")
	}
	logWriter, logLevel, closeLog := mcpLogConfig(isTerminalFile(os.Stderr))
	if closeLog != nil {
		defer closeLog()
	}
	// Config warnings go where this process's logs go, not to raw stderr: stderr
	// belongs to the client protocol here, which is exactly what GHOST_LOG_FILE
	// exists to keep clean. No deferred restore — the process is exiting, so
	// there is nothing to restore, and restoring at return would touch the sink
	// while the embed/link workers and any in-flight tool handler are still
	// inside a warnf (every harness spawn loads the config).
	config.SetWarningWriter(logWriter)
	cfg, logger, store := bootstrap(logWriter, logLevel, warnOnConfig)
	defer store.Close() //nolint:errcheck

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	srv := mcpserver.New(store, logger, version)
	// Hand the loaded CLI config to ghost_resolve: configured binaries win
	// over PATH, and cli.model_resolve is applied constructor-level per spawn
	// (the server is long-lived, so no env mutation).
	srv.SetResolveCLI(cfg.CLI)
	// The assembler's relevance configuration, so a context.abstain_cosine the
	// user set reaches ghost_memory_search's floor. Its zero value is the
	// shipped default (arm B off), so this is a no-op until somebody sets one.
	srv.SetContextConfig(cfg.Context)
	// Real search queries are recorded for the retrieval replay gate unless
	// search.record_queries turns them off.
	srv.SetSearchRecording(cfg.Search.RecordQueries)

	if cfg.Embedding.Enabled {
		embedClient := embedding.NewClient(cfg.Embedding.OllamaURL, cfg.Embedding.Model, cfg.Embedding.Dimensions)
		// A second config.DataDir() call here is deliberate and cheap (an
		// idempotent MkdirAll, same precedent as internal/mcpinit/hook.go): it
		// gives the embedding worker the data directory to write its
		// Ollama-down marker into without threading dataDir through
		// bootstrap()'s return values. If it fails, dataDir stays "" and the
		// worker just skips that bookkeeping (see embedding.NewWorker) — worth
		// warning about but never fatal, since bootstrap() already succeeded
		// with its own DataDir() call.
		dataDir, err := config.DataDir()
		if err != nil {
			logger.Warn("mcp: cannot resolve data dir, Ollama-down marker disabled", "error", err)
		}
		embedWorker := embedding.NewWorker(embedClient, store, logger, 2*time.Minute, dataDir)
		projectCh := make(chan string, 16)
		go embedWorker.Run(ctx, projectCh)
		srv.SetEmbedder(embedClient, projectCh)
		logger.Info("mcp: embedding enabled", "model", cfg.Embedding.Model)

		if cfg.Linking.Enabled {
			linkWorker := linking.NewWorker(store, logger, 2*time.Minute, float32(cfg.Linking.Threshold))
			go linkWorker.Run(ctx)
			logger.Info("mcp: memory linking enabled", "threshold", cfg.Linking.Threshold)
		}
	}

	if err := srv.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// parseMCPClient parses the --client flag value (either "--client NAME" or
// "--client=NAME") from args, returning the name or an error when the flag is
// present with no value. The caller supplies the default for an absent flag.
func parseMCPClient(args []string) (string, error) {
	var client string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--client":
			if i+1 >= len(args) {
				return "", fmt.Errorf("--client requires a value (claude, opencode, codex, goose, antigravity, or all)")
			}
			client = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--client="):
			client = strings.TrimPrefix(args[i], "--client=")
			if client == "" {
				return "", fmt.Errorf("--client requires a value (claude, opencode, codex, goose, antigravity, or all)")
			}
		default:
			return "", fmt.Errorf("unknown argument %s", memory.RefusalArg("argument", args[i]))
		}
	}
	return client, nil
}

// clientTarget pairs a display name with its `mcp init` installer.
type clientTarget struct {
	name   string
	binary string // binary name to detect (see mcpinit.FindClientBinary)
	run    func(w io.Writer, dryRun bool) error
}

// mcpInitTargets lists every installable client in run order.
func mcpInitTargets() []clientTarget {
	return []clientTarget{
		{"claude", "claude", mcpinit.Run},
		{"opencode", "opencode", mcpinit.RunOpencode},
		{"codex", "codex", mcpinit.RunCodex},
		{"goose", "goose", mcpinit.RunGoose},
		{"antigravity", "agy", mcpinit.RunAntigravity},
	}
}

// detectClients returns the names of clients whose binaries are found by
// mcpinit.FindClientBinary: PATH, then the home bin dirs that --client also
// searches. It deliberately skips the fixed system dirs, so a client installed
// system-wide is configured only by naming it with --client.
func detectClients() []string {
	var found []string
	for _, t := range mcpInitTargets() {
		if mcpinit.FindClientBinary(t.binary) != "" {
			found = append(found, t.name)
		}
	}
	return found
}

// runAllClients installs ghost into every target sequentially, continuing past
// individual failures so one broken client never blocks the rest. Each target's
// installer output goes to stdout under a banner; failures go to stderr. Returns
// the names of failed targets (empty when all succeeded).
func runAllClients(stdout, stderr io.Writer, dryRun bool, targets []clientTarget) []string {
	var failed []string
	for _, t := range targets {
		_, _ = fmt.Fprintf(stdout, "\n=== %s ===\n", t.name)
		if err := t.run(stdout, dryRun); err != nil {
			_, _ = fmt.Fprintf(stderr, "error (%s): %v\n", t.name, err)
			failed = append(failed, t.name)
		}
	}
	return failed
}

// mcpInitUsage is the help for `ghost mcp init`: stdout for -h/--help (see
// handleHelp), so a help request never runs an installer — the bug #630
// reported was exactly this command installing for every detected client
// instead of printing help.
const mcpInitUsage = `Usage: ghost mcp init [--client claude|opencode|codex|goose|antigravity|all] [--dry-run]

Configures supported MCP clients to use Ghost as their memory system.
Without --client, every supported client found on PATH or in the home bin
directories is configured;
--client all configures every supported client unconditionally. --dry-run
prints the changes without writing them. Idempotent and safe to re-run.
`

// runMCPInit configures an MCP client to use Ghost as its memory system.
// When --client is omitted, detects which clients are on PATH and installs
// for all of them (or just the one found). --client all installs into every
// supported client unconditionally.
func runMCPInit() {
	// --dry-run is a boolean flag handled here rather than by parseMCPClient,
	// which only knows --client. Filter it out of the args before parsing so a
	// misspelled form (--dry-run=true, --dryrun, ...) is not silently dropped
	// and instead reaches parseMCPClient as an unknown argument.
	dryRun := false
	var filtered []string
	for _, a := range os.Args[3:] {
		if a == "--dry-run" {
			dryRun = true
		} else {
			filtered = append(filtered, a)
		}
	}

	client, err := parseMCPClient(filtered)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	// Auto-detect when --client is omitted.
	if client == "" {
		detected := detectClients()
		switch len(detected) {
		case 0:
			fmt.Fprintf(os.Stderr, "error: no supported MCP client found\n"+
				"  Install one of: Claude Code, opencode, codex, goose, Antigravity\n"+
				"  Or specify explicitly: ghost mcp init --client <name>\n")
			os.Exit(1)
		case 1:
			client = detected[0]
		default:
			fmt.Fprintf(os.Stderr, "Detected clients: %s\n"+
				"  Installing for all detected clients.\n"+
				"  Use --client to target a specific one.\n\n",
				strings.Join(detected, ", "))
			failed := runAllClients(os.Stdout, os.Stderr, dryRun, mcpInitTargetsFor(detected))
			if len(failed) > 0 {
				fmt.Fprintf(os.Stderr, "\ncompleted with failures: %s\n", strings.Join(failed, ", "))
				os.Exit(1)
			}
			return
		}
	}

	if client == "all" {
		failed := runAllClients(os.Stdout, os.Stderr, dryRun, mcpInitTargets())
		if len(failed) > 0 {
			fmt.Fprintf(os.Stderr, "\ncompleted with failures: %s\n", strings.Join(failed, ", "))
			os.Exit(1)
		}
		return
	}

	// Look up the installer from the target registry — no hardcoded switch
	// needed; adding a new client to mcpInitTargets() is sufficient.
	target, ok := mcpInitTargetByName(client)
	if !ok {
		var names []string
		for _, t := range mcpInitTargets() {
			names = append(names, t.name)
		}
		fmt.Fprintf(os.Stderr, "error: unknown client %q (expected %s, or all)\n",
			client, strings.Join(names, ", "))
		os.Exit(1)
	}
	if err := target.run(os.Stdout, dryRun); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

// mcpInitTargetsFor returns clientTargets filtered to the given names.
func mcpInitTargetsFor(names []string) []clientTarget {
	nameSet := make(map[string]bool, len(names))
	for _, n := range names {
		nameSet[n] = true
	}
	var targets []clientTarget
	for _, t := range mcpInitTargets() {
		if nameSet[t.name] {
			targets = append(targets, t)
		}
	}
	return targets
}

// mcpInitTargetByName returns the clientTarget with the given name, or false
// if no such target exists. This keeps the name→installer mapping in one
// place (mcpInitTargets) so adding a new client never requires touching the
// switch statement.
func mcpInitTargetByName(name string) (clientTarget, bool) {
	for _, t := range mcpInitTargets() {
		if t.name == name {
			return t, true
		}
	}
	return clientTarget{}, false
}

// mcpStatusUsage is the help for `ghost mcp status`: stdout for -h/--help
// (see handleHelp), so a help request never runs a status check.
const mcpStatusUsage = `Usage: ghost mcp status [--client claude|opencode|codex|goose|antigravity]

Checks one client's Ghost integration: client registration, lifecycle wiring,
the database, Ollama reachability, and embedding/link coverage where
applicable. Without --client it targets Claude Code. The database is only
read: a status run never creates the store it reports on.

It also lists any running 'ghost mcp' process that is not running this binary —
a server whose executable a later 'ghost upgrade' replaced keeps serving from
the old code, and its writes are refused once the store moves past it. Read-only
and best-effort: it never signals a process, and on a platform that cannot
answer it prints nothing rather than claiming none are stale.
`

// mcpWiringUsage is the help for `ghost mcp wiring`: stdout for -h/--help
// (see handleHelp), so a help request never runs the check.
const mcpWiringUsage = `Usage: ghost mcp wiring

Checks every MCP client's wiring against the sources embedded in THIS binary:
the Claude Code hook contract, the opencode lifecycle plugin, codex's hooks
and MCP entry, and the goose plugin package. Read-only — no store, no
network, nothing written — and silent when everything is current. Each
finding names the ghost mcp init command that repairs it.

ghost upgrade runs this check itself right after it installs a release, and
runs it in the NEW binary: the embedded-source comparisons can only judge
drift against the image that runs them, so a check run by the binary that was
just replaced could never see what the new release changed.
`

// runMCPWiring checks every MCP client's wiring against this binary's
// embedded sources.
//
// This is what `ghost upgrade` execs in the binary it has just installed
// (#1215). Two of the report's checks — the opencode lifecycle plugin and the
// goose plugin package — byte-compare the installed wiring against the
// sources embedded in the image that runs them, so the check is only as good
// as the image running it: run from the process that performed the upgrade it
// would compare against what the OLD release rendered and never see drift
// the new one introduced. Running it here, in the new image, is what makes
// the comparison the new release's own — and a hook event a new release adds
// is one this image knows to check.
//
// Best-effort and read-only: findings are advice, so the command reports what
// it found and exits 0 whatever it found.
func runMCPWiring() {
	mcpinit.ReportStaleIntegrations(os.Stdout)
}

// runMCPStatus checks the health of the Ghost ↔ MCP client integration.
// Defaults to Claude Code; --client opencode reports opencode-specific checks.
func runMCPStatus() {
	client, err := parseMCPClient(os.Args[3:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if client == "" {
		client = "claude"
	}

	var healthy bool
	switch client {
	case "opencode":
		healthy, err = mcpinit.StatusOpencode(os.Stdout)
	case "codex":
		healthy, err = mcpinit.StatusCodex(os.Stdout)
	case "goose":
		healthy, err = mcpinit.StatusGoose(os.Stdout)
	case "antigravity":
		healthy, err = mcpinit.StatusAntigravity(os.Stdout)
	case "claude":
		healthy, err = mcpinit.Status(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "error: unknown client %q (expected claude, opencode, codex, goose, or antigravity)\n", client)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	// Printed before the unhealthy exit, and on a store this command opened
	// read-only: a project with no usable path and no repository remote is not
	// a health failure — every check above can pass while sessions in that
	// checkout silently get no context — so it is advice, and advice must
	// survive a non-zero exit. It also must not be a bootstrap() call, because
	// bootstrap creates the database, stamps its schema version and seeds the
	// builtin rows: a status check that made those writes would turn the next
	// run's "no Ghost database (run ghost first)" into a healthy line, so the
	// diagnostic would invalidate its own result. A failure to read the
	// projects is warned about rather than fatal for the same reason the
	// notice is printed before the exit: the checks above already reported.
	if store := openDiagnosticStore(); store != nil {
		if err := writeUnboundProjectNotice(context.Background(), os.Stdout, store); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v\n", err)
		}
		store.Close() //nolint:errcheck
	}
	// Running servers on a replaced binary (#746). Reported after the client's
	// own checks and before the exit, for the same reason as the notice above:
	// it is advice, and advice must survive a non-zero exit — a client whose
	// wiring is broken is exactly the client whose server may also be stale.
	//
	// The --client flag deliberately does not narrow this. A stale server is
	// stale regardless of which client started it, and the one the operator
	// did not ask about is the one they will forget.
	reportStaleMCPServers(os.Stdout)
	if !healthy {
		os.Exit(1)
	}
}

// reportStaleMCPServers prints the running `ghost mcp` processes that are not
// this binary, and says nothing when there are none or when the platform cannot
// answer. It is best-effort by design: the process's own executable path is the
// only thing it can compare, and a failure to read it is not a reason to fail a
// status check that has already reported everything else.
func reportStaleMCPServers(w io.Writer) {
	exe, err := os.Executable()
	if err != nil {
		// Without a path to compare against, every server would look
		// different from this binary. Saying nothing is the honest outcome;
		// reporting the whole fleet as stale would not be.
		return
	}
	mcpinit.ReportStaleServers(w, exe)
}
