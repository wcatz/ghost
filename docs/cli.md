# Ghost CLI reference

The `ghost` binary is both the MCP server and the maintenance CLI. Run `ghost help` for the built-in top-level summary, or `ghost help <command>` (including a two-word path such as `ghost help project bind`) for that one command's own usage on stdout — `ghost -h <command>` does the same. A name that matches no command is reported on stderr and the summary is shown instead — a help token in place of the name is a second help request rather than a typo, so it is answered with the summary and nothing else, and `ghost help -h <command>` names the command as `ghost -h <command>` does.

Every subcommand accepts `-h` or `--help`: it prints that command's usage on stdout and exits `0`, before anything with a side effect runs — no configuration load, no database open, no file written, no harness spawned. The top-level summary (`ghost help`, `ghost --help`) is unchanged by this and still prints to stderr.

Two spellings decide whether a flag is a request. The token after a flag that *this* command takes a value for is a value, never a help request — `ghost reflect --project -h` runs reflect for a project named `-h` — and a flag belonging to a different command is not a value at all, so `ghost upgrade --cwd -h` prints the upgrade usage instead of upgrading with the help flag swallowed as `--cwd`'s value. And a bare `--` ends the options for that scan: a token after it is an operand, never a help request, so `ghost reflect -- --help` passes `--help` to reflect instead of the help layer answering it. What the command then does with that operand is its own parser's business — none of them implements `--` (several report it as an unknown flag), and reflect skips both tokens, finds no project and prints its own usage with exit `1` — so a project whose name looks like a flag is still addressed with the verbatim `--project <name>` form.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | The command ran, or the reader asked a question (`-h`/`--help`, `ghost help`). |
| `2` | **Usage error.** The CLI cannot act on the command line: a command that does not exist, a subcommand that is not one of its command's, a command group invoked with no subcommand, or no command at all. |
| `1` | The command was found and ran, and failed: a database that would not open, a refused operation, a harness that could not be reached, an argument its own parser rejects. |

A usage error prints one diagnostic line naming the word that matched nothing, then the usage of the level it was typed at — both on stderr — and nothing on stdout, so a caller reading a command's output sees an empty stream rather than a command list where results should have been:

```console
$ ghost project frobnicate
ghost project: unknown command: "frobnicate"

Usage: ghost project delete <name-or-id> [--apply]
       ghost project merge <old-name-or-id> <new-name-or-id>
       ghost project bind <project-id> <checkout-directory>
$ echo $?
2
```

The same shape applies at every level: `ghost mcp nope` and `ghost project` (no subcommand) exit `2` the same way, `ghost frobnicate` names the top level and shows the command list, and bare `ghost` reports that no command was given. Two command groups have a default action — bare `ghost mcp` starts the server and bare `ghost backup` takes the snapshot — because both bare forms are invocations a user is told to type.

A word after a command that takes an *operand* is not a subcommand and is never reported as an unknown one: `ghost history <memory-id>`, `ghost reflect <project>` and `ghost import <file>` all take the word as the thing they were asked about, and their own parsers report an operand they cannot use — a missing memory id (`ghost history`), a second project (`ghost reflect` and `ghost resolve`, each refused with `expected exactly one project`), a file that is not there (`ghost import`), an unknown flag. An unknown **flag** is not a routing error either, and never exits `2` — the command was found, so what answers the flag is that command's own parser: `ghost bench --wat` and `ghost upgrade --wat` reject the flag — an unknown flag and an unknown argument respectively — and exit `1`, while `ghost reflect --wat` ignores an unknown flag, as it always has.

Stored values are rendered, not echoed: an id goes through `assemble.Token`, a project name or path and a stored timestamp through `assemble.Label`, and stored free text inside `«…»` data delimiters — so a newline — or any other character that ends a line for a reader, including the U+2028 and U+2029 separators `unicode.IsControl` does not cover — inside a stored id, project name or memory cannot start a line the reader takes for Ghost's own output, and text between `«` and `»` is data. A stored PROJECT id is the one value that needs a second property as well: record ids are token-guarded on import (`memory.CheckImportedID` refuses a token-shaped one), but a project id is not token-guarded (`ghost import` writes an artifact's project id verbatim), and an older store, a restored snapshot or a hand edit can still hold a token-shaped record id, so a stored token-shaped value must be withheld rather than printed in full: a sentence naming one renders it through `memory.RefusalArg` (an ordinary id reads quoted there), while an import or export report line naming one renders it through `memory.GuardedToken`, which withholds it behind the same placeholder only when the guard recognises it (an ordinary id reads bare there). The resolve and supersede phase reports guard stored MEMORY ids on the whole value before any abbreviation: `shortID` asks the token guard before cutting to eight characters, `reassessHeldLines` and the `HeldMemory` hold reason render whole ids through the guarded renderer, and a token-shaped memory id is withheld behind the guard placeholder on the row line and never placed in a follow-up command or an `--only-file` list (it is reported as uncarried, with the placeholder on its own line instead), so it cannot reach these resolve and supersede report lines. A stored project name the token guard recognises is withheld behind the guard's placeholder on the session-start block's heading, while its `Use project_id:` line never carries the placeholder: it names a handle that a read resolves to the project (the stored id, or, when the id is withheld too or cannot print as its own bytes, the directory the session runs in, made absolute and with its symlinks resolved, unless that directory is home or the filesystem root, is itself recognised by the token guard, or would require escaping to print or is not valid UTF-8; either handle is bare when it is a safe token and between quotes otherwise, and neither is ever printed in an escaped spelling), or says plainly that no usable project_id can be printed. A save can miss that directory: from a checkout with a git remote, into a project with no repository remote recorded, it is compared with the stored path as a literal string, so it reaches the project only when that path is the resolved spelling (and, from a subdirectory, is not too short for the path-prefix match), and otherwise opens a second project. The invisible characters are made visible rather than printed raw: a control character and every invisible FORMAT character (Unicode category Cf — the bidirectional controls, which reorder a line, and the zero-width ones such as U+200B ZERO WIDTH SPACE, U+2060 WORD JOINER and U+FEFF ZERO WIDTH NO-BREAK SPACE, which hide a spelling inside one) are printed as a visible escape, so a tag of `gh` + U+200B + `ost` reads as `gh\u200bost` and not as `ghost`. The names a `ghost project merge` or `ghost project bind` refusal offers as known projects are stored text and go through the same label renderer, so an imported name holding a FORMAT character prints as its escape rather than reordering the line. A single-line preview printed bare in a CLI listing or report (the first line of a stored memory rendered by `assemble.PreviewLine`) escapes control and FORMAT characters and the `«` and `»` data delimiters as `\u00ab`/`\u00bb`, so stored text cannot supply the delimiters a reader takes as Ghost's own framing.

## MCP server

### `ghost mcp`

Starts the MCP server over stdio:

```bash
ghost mcp
```

MCP clients normally spawn this command themselves. Do not run it as a long-lived daemon unless your client is configured to manage the process.

A call whose arguments do not match the tool's advertised input schema is refused by the protocol library before Ghost sees the call, and the caller's own text in that refusal is withheld behind the same token guard every other refusal uses — the tool-call contract is in [MCP surface](mcp.md).

### `ghost mcp init`

Configures supported MCP clients:

```bash
ghost mcp init
ghost mcp init --client claude
ghost mcp init --client opencode
ghost mcp init --client codex
ghost mcp init --client goose
ghost mcp init --client antigravity
ghost mcp init --client all
```

| Flag | Meaning |
|---|---|
| `--client <name>` | Target `claude`, `opencode`, `codex`, `goose`, `antigravity`, or `all`. Without it, detect clients on `PATH` and in the home bin directories (not the system-wide dirs). |
| `--dry-run` | Print the changes without writing them. |

A stored project name the token guard recognises (a row from an older build) is withheld from the Claude import and redirect progress lines, which print the guard's placeholder naming the format, and the `MEMORY.md` heading it would have named reads `unknown`.

`--dry-run` writes nothing, including to the store. It resolves the data directory without creating it and opens the database read-only, so it neither creates a missing store nor migrates an older one: a store behind this build's schema is reported and its import preview skipped, because a read-only handle cannot run the migration the preview would need. The data-directory guard still applies. Every step reports a change it would make in the `~ would …` form — `~ would add …` for a permission or a hook — and never the `+ ` marker a written change carries, so the preview cannot read as though it added wiring it never touched.

The operation is idempotent. If multiple supported clients are detected, Ghost configures all of them unless a target is specified. Plugin-managed Claude Code integrations are detected and left under plugin control.

Ghost keeps a one-time `.bak` of two of the config files it merges into — Claude Code's `settings.json` and codex's `config.toml` — holding each file's content from before Ghost touched it. The backup is written the first time a merge finds user content to keep and is never rolled forward, so it stays your pre-ghost file; a file holding nothing but what Ghost itself writes — the `settings.json` or `config.toml` an earlier run created on a fresh install — gets no `.bak`, which keeps the slot free for the first genuine user edit. `hooks.json` and the other written files get no backup, so a merge that goes wrong there has to be undone by hand.

For codex, the hooks merge owns ghost's own hook action rather than the rule it sits in: it recognises its own earlier output by the binary path init bakes for ghost — whatever name that binary carries — or by a `ghost` basename under any quoting, wherever the binary sits in the action in COMMAND position — a bare ghost token that is only another program's argument, like `echo /opt/bin/ghost hook stop …`, is another tool's, the same rule the Claude Code path applies. A hand-edited wrapper that runs ghost (`env X=1 …`, `cd d && …`, `sh -c "…"`) therefore counts as wired and is left byte-identical — only a leading-token ghost action is rewritten in place — while a rule you wrote that runs ghost beside your own command is repaired in place: your other actions, the rule's matcher and any per-action fields survive. A rule running some other binary, or a ghost name only inside another tool's quoted argument, stays the user's and untouched; and `ghost mcp status --client codex` reads the same ownership rule with the same exact `--source` test, so a wrapper running `--source codex` never reports as missing, while one running another host's source (or none) is reported missing and receives the canonical codex rule beside it. Ghost keeps exactly one hook action per event, so it is added only where it is missing, and re-running init over the output it wrote changes no byte. What you wrote in these files is what stays there: the merge renders the keys in the order your file had them, and it does not re-escape the text you wrote — a hook command holding `&&`, `<` or `>` comes back exactly as you typed it, and a key holding one comes back the same way. The same holds for Claude Code's `settings.json`: your top-level keys keep their order, your permissions keep their own bytes (an entry written as `Bash(a & b)` is not rewritten), and the hooks you wrote keep their fields and their order. Only the parts Ghost itself owns — its own hook actions, its own permission entries, its own flags — are rendered afresh, so a second `ghost mcp init` over the output the first one wrote changes no byte. A `hooks.json` whose `hooks` value is the JSON literal `null` is refused with an error naming the file rather than merged into, and the same applies one level down to a managed event's own value — a `SessionStart`, `Stop` or `SessionEnd` set to `null` is refused naming the file and the event rather than filled in with ghost's rule — the same way the Claude Code settings path refuses those values, because an explicit null is structurally-invalid-but-present data and not an empty object or list to fill in. The document itself is held to the same rule: a `hooks.json` whose whole content is the JSON literal `null` is refused as `hooks.json is null` rather than overwritten with the canonical document, the way the Claude Code settings path refuses a null `settings.json`. The Claude Code settings path applies that rule to the whole document and to `permissions` as well: a `settings.json` whose document is the literal `null`, or an explicit `"permissions": null`, is refused as `settings.json is null` or `settings.json: permissions is null` rather than panicking on a nil map part-way through init, which would otherwise leave the MCP registration in place with no hooks, no tool permissions and `autoMemoryEnabled` untouched. A `hooks.json` that is 0 bytes or only whitespace carries nothing to merge, so it is treated as absent and written as the canonical document in one run, exactly as a 0-byte `config.toml` is appended to; and one that is present but structurally invalid is refused before init registers the MCP server, with the file named and the edit that clears it — repair it or delete it — rather than the generic re-run hint, because a re-run cannot satisfy that hint while the file stays invalid, and a refused file is left exactly as written with nothing registered. A `config.toml` or `hooks.json` that is not a regular file is refused the same way: the file is named, it is left exactly as it was, and the edit that clears it is `Replace it with a regular file, or delete it, then re-run ghost mcp init`. Opening a FIFO for reading blocks until a writer appears, so the read is what would stop the command with no output at all, and a device would be read without end. `ghost mcp status --client codex` reports such a file rather than reading it, and it does not report it as a missing one: a file that cannot be read is not a file that is absent, and the repair is not an init. The same refusal applies to opencode's config files (`opencode.json`, `opencode.jsonc`, `$OPENCODE_CONFIG`), goose's plugin package files, the MEMORY.md redirect, and the Claude plugins registry (`installed_plugins.json`).

For Claude Code the registration init finds is judged by the same rule `ghost mcp status` judges it by: the command must run this build's ghost binary and the arguments must be the `mcp` argument the contract's stdio invocation uses. A registration that is anything else — a foreign command, a command whose path merely begins with the ghost's, the wrong arguments, no arguments at all — is drift init repairs: the entry is removed, added again, and reported as updated rather than as already registered. A registration that is already this build's is left exactly as it is, and the run says so.

For Claude Code the registration is replaced in place: the existing entry is removed before the new one is added, so a registration step that fails after that removal puts the previous entry back from what `claude mcp get ghost` reported. The error then says what became of it — the previous registration was restored, or it was re-added without the parts that rendering could not carry (its environment, its URL, its headers or its arguments), or it was removed and could not be restored — because a failed repair that said nothing about it left every later Claude Code session with no ghost tools, and a partial re-add that reads as clean sends the user off to re-run nothing. A restore is only called restored when everything the get output carried came back with it. A remove that itself failed is not rolled back (the entry is most likely still in place, and the error names the failed remove instead), and with no previous registration at all the error is the plain failed-`add-json` one. The re-run hint applies to either.

For Claude Code, `settings.json` hooks are reconciled by the executable and not by a substring. A hook counts as ghost's own when one of its tokens is the binary init is writing — under whatever name it carries — or a `ghost` basename under any path and any quoting, in COMMAND position and immediately followed by the event's `hook …` tail; so a hand-edited wrapper that runs ghost (`env X=1 /path/ghost hook session-start`, `cd d && ghost hook stop`) is left byte-identical and no second entry is added beside it, which is what keeps the session-start context from firing twice. A ghost binary that is only an argument of another command (`echo /opt/bin/ghost hook stop …` runs echo) is foreign at the top level too, the same command-position rule applied inside a quoted command list. The same is true of a wrapper that hands the whole invocation over inside a quoted argument (`sh -c "ghost hook stop …"`, `bash -lc "…"`): its interior is read, behind the gate that the word before it is a shell's own command-list flag — a single-dash flag ending in `c`, directly after a shell name, so another tool's `-c` or `--sync` never opens its argument — or a shell name taking the script positionally, and only where the ghost binary is in command position there — a first token, or after a connective, an `X=1` assignment, or a word that runs what follows unchanged (`sudo`, `env -i`, `nice`, `command`, `exec`, `nohup`, `time`, `doas`, `stdbuf`, `ionice`, `chrt`, `taskset`, `timeout 5`) — so an argument that merely MENTIONS ghost (`othertool --note "ghost hook stop …"`) is still another tool's — and of a command whose last token's quoting never closes, whose earlier tokens are still read. The same walk accepts the other ways a wrapper hands ghost its command position: a newline separates commands exactly as `;` does (`cd /d` then a newline then `ghost hook stop …`), a `;` or `&&` glued to a word still ends the list that word is in (`(cd /d; ghost …)`) because an UNQUOTED operator in a token is cut into a token of its own, and `(` or `{` opens a command list whose first word is in command position (`{ ghost hook stop …; }`). A `;`, `&` or `|` that survives inside a token therefore came from a QUOTED argument (`othertool --note "a;b"`, a grep pattern `'x|y'`, a URL with `&`) and is the user's text, not a command boundary — the ghost binary after it is that command's argument and ghost's own hook is added beside it. A prefix command that takes a plain word of its own — a duration or a CPU mask — leaves the command after it in command position (`timeout 5 ghost …`, `taskset 0x3 ghost …`), as does one whose option carries a separate operand (`timeout -k 5 10 ghost …`, `doas -u user ghost …`). Anything that does not run ghost is yours, including another tool's command that merely ends in `hook session-start` or `hook stop`: it is never rewritten and never counted as ghost's, so ghost's is added beside it as a separate entry and the step reports `+ added …`, rather than reporting the event as already configured over an install that wrote nothing. Only a command whose leading token is ghost's binary is ever rewritten — the legacy-quoting and stale-path repairs. A later run finds the hook it added wherever that entry sits in the list, so a foreign hook that sorts first cannot make every re-run append a second copy.

Before any of that, init loads and validates the user's Claude Code `settings.json` — the document, `permissions` and `permissions.allow`, and `hooks` together with the events init reads (`SessionStart`, `Stop`, `UserPromptSubmit`, `PostToolUse`, `PreCompact`, `PreToolUse`) — and refuses a structurally invalid file by name before it registers anything: a document that is not a JSON object, a whole-document `null`, an explicit null `permissions`, `hooks` or read event, or a wrong-typed value such as an array where `permissions` or `hooks` belongs, or a non-list where `allow` belongs (a null `allow` is empty and is filled in, as it always was), each report the file and the field (`settings.json: permissions must be an object`) rather than a raw parser error or a crash part-way through the remaining steps. A `settings.json` that is 0 bytes or only whitespace is not refused: it carries nothing to merge, so init populates it as if it were absent, the way a blank codex `hooks.json` is written, and it is not captured as the one-time `.bak`. Only the events init reads are checked: every other event is carried through exactly as written, so an unusual shape there does not stop an install. The preflight calls the same readers steps 5-8 call, so the two print one message. The file init cannot wire is left exactly as written, and no ghost server is registered with no hooks and no tool permissions. The refusal names the field and the edit that clears it (`Fix the named field in ~/.claude/settings.json, then re-run ghost mcp init`) rather than the generic re-run hint, which a re-run cannot satisfy: the file stays invalid until the user repairs it. A `settings.json` that is not a regular file — a FIFO or a device at that path — is refused the same way, with the file named and the edit that clears it (`Replace it with a regular file, or delete it, then re-run ghost mcp init`), because opening a FIFO for reading blocks until a writer appears: the read is what would stop the command, with no output at all, and a device would be read without end. The file is left exactly as it was, and nothing is registered. The same refusal applies to opencode's config files (`opencode.json`, `opencode.jsonc`, `$OPENCODE_CONFIG`), goose's plugin package files, the MEMORY.md redirect, and the Claude plugins registry (`installed_plugins.json`).

### `ghost mcp status`

Checks one client integration:

```bash
ghost mcp status --client claude
ghost mcp status --client opencode
ghost mcp status --client codex
ghost mcp status --client goose
ghost mcp status --client antigravity
```

Without `--client`, status targets Claude Code. The checks include client registration, lifecycle wiring, the database, Ollama reachability, embedding/link coverage where applicable, and per-project consolidation exclusion. The embedding-coverage and link lines are reported as a `!` line when the read fails, not as a failed check: the store opened cleanly and its schema matched, so a read that then fails is not something `ghost mcp init` repairs, and failing the run would point at the wrong repair — the same rule the history-growth and consolidation-exclusion reports follow. The line is still printed, naming the store's own error, because an absent coverage line would read as a healthy store. A generic MCP client has no Ghost-specific status integration. The Ollama line is the liveness probe's own verdict, kept three-valued: a conclusive unreachable endpoint is named as such and, when the embedding worker's down marker is present, followed by how long it has been down, while a probe that merely missed its deadline is reported as an undetermined endpoint — never as an outage with a start time, because a missed deadline establishes nothing and a busy-but-up endpoint can leave the marker stamped for hours. The model-presence line beside it resolves the configured name the way Ollama does — a leading `registry.ollama.ai/` and then a leading `library/` dropped, every other qualifier kept so namespaces name distinct models, and an untagged (or trailing-colon) spelling filled in as `:latest` — and resolves each installed name the same way, so a fully qualified configuration is not reported missing while embedding works.

Registration means what each client reads: `claude mcp get ghost` for Claude Code — whose command and arguments are read and held to the ghost binary this build resolved and to the `mcp` argument the contract's stdio invocation uses, so a registration left pointing at a moved, deleted or unrelated program is reported as drift rather than as a working registration, and the failed line names what the registration runs and the one command that repairs it — `ghost mcp init --client claude`, which judges the registration it finds by the same rule and therefore repairs what the line names — and the command and the arguments it names are RENDERED rather than echoed: each one quoted, so a value carrying a line break cannot end the report line and put a line of Ghost's own on the next one, and a token-shaped value withheld behind a placeholder naming the format, because an argument is where a key really is passed — the `[mcp_servers.ghost]` table in `~/.codex/config.toml` for codex (merged line-wise, with one leading UTF-8 byte-order mark stripped before it is read and put back on write, so a BOM-prefixed header is repaired rather than duplicated), the packaged `mcp.json` for goose, the `mcpServers.ghost` entry in `~/.gemini/config/mcp_config.json` for Antigravity (judged by the file its command resolves to, so a bare `ghost` on `PATH` or a symlink onto the binary counts, with the arguments held to `mcp`), and the `mcp.ghost` entry in opencode's config file for opencode. For Antigravity, status also says which `hooks.json` runs ghost for `SessionStart` and `Stop`: `~/.gemini/config/hooks.json`, an enabled plugin's root `hooks.json`, or the workspace's `.agents/hooks.json`, looked for from the directory the command runs in up to the repository root. A missing hook is a note, not a failure, because the MCP server works without it. For opencode, status judges your user-level layers — opencode's config directory (`$OPENCODE_CONFIG_DIR` when set, else `$XDG_CONFIG_HOME/opencode`) with **both** of its config spellings read as separate layers, `opencode.json` then `opencode.jsonc` (opencode loads both, and the later one wins a conflict), then `$OPENCODE_CONFIG` (a file path), then `$OPENCODE_CONFIG_CONTENT` (inline JSON), later sources overriding earlier ones key by key — and checks the entry is present, enabled, and resolving to the ghost binary on PATH; a per-checkout `opencode.json` and the `.opencode` directory are deliberately not judged, because either would make the verdict depend on the directory the command was typed in. The entry is the fallback: opencode's lifecycle plugin registers `mcp.ghost` at startup, so a broken entry is an informational warning while the plugin is current and an error only when the plugin is missing as well. A config layer status cannot read or parse is an error under either gate — opencode drops such a layer, so the entry in it is unknown rather than covered. When the entry itself is the error, the failing line names the file to edit and the edit that repairs it — the whole `mcp.ghost` block to paste when the entry is absent — because `ghost mcp init --client opencode` installs the lifecycle adapter and never writes opencode's config; when a layer could not be read or parsed, the line names that file instead.

Status also lists any project that records no usable checkout and no repository remote, with the `ghost project bind` command that repairs it. Those projects are not a health failure — every check above can pass while sessions in such a checkout silently get no injected context — and the section is omitted entirely when there is nothing to fix. The listing reads the database without opening it for writing, and the database check above does the same: a status run resolves the data directory without creating it and opens the store read-only, so it never creates the store it reports on and never migrates one. A store behind this build's schema is reported as such and its coverage lines are left out until an ordinary open upgrades it; a store from a newer Ghost fails the database check and names the upgrade. The section also names the follow-up step for the standalone, init-managed Claude integration: after binding, `ghost mcp init` writes the per-checkout memory redirect that a newly absolute path makes the redirect check expect — unless that checkout has a `MEMORY.md` of its own, which init only overwrites when the content looks like a stale Ghost redirect.

Status also reports maintenance that is overdue: projects that hold consolidatable memories and have not had a `ghost lifecycle` run within `lifecycle.min_interval` (default 30m) or have never had one, printed as `! maintenance overdue: …` with the `ghost lifecycle --project <name>` retry, the count and the age of the last run (`never` when none); a project whose lifecycle is currently running or that has no consolidatable memories is never listed. The list is shown only when the reflect or resolve phase is enabled (`reflection.auto_reflect` or `reflection.auto_resolve`), because those are the phases that remove rows from the consolidatable count — reflect rewrites the set and resolve stamps `resolved_at`; enabling only supersede leaves it empty, since supersede only links rows. When only resolve is enabled, a project whose consolidatable rows are all standing categories (`convention` and `preference`), carry no resolution keyword, are settled KEEP deterministically by resolve's veto (an imperative, open marker or commit-anchored fix), or already carry a cached KEEP stamp that still matches their content and flag evidence is not listed, unless one is the older endpoint of a live `supersedes`/`llm` link with scope-compatible endpoints or the older target of a correction pairing with a newer correction-marked memory sharing at least three rare subject terms: `ResolveCandidates` never offers standing categories, resolve's keyword prefilter drops rows without a keyword, the deterministic veto settles a vetoed candidate KEEP with no classifier call, resolve skips a row whose cached KEEP stamp still matches, resolve confirms the superseded endpoint over all loaded rows before the prefilter and veto, and resolve pairs correction targets only among its prefiltered candidates and confirms them before the veto loop. The listing count and the over-bound check still use the project's total consolidatable count, matching the Reflect over-bound diagnostic, so a project above the consolidation input limit is never listed as overdue. A project whose id is not a safe filename component is instead printed as `! cannot be maintained unattended: …` with its count and the reason: lifecycle bookkeeping cannot be keyed on that id, so the retry cannot help it and it is not offered. A project above the consolidation input limit is not listed as overdue, it is listed under the Reflect over-bound line with its remediation: `ghost resolve <project> --apply` or `ghost prune --project <project> --apply` for ordinary rows, or the standing-category wording naming `convention`/`preference` and manual delete or pin when more than 2000 of its consolidatable rows are standing-category rows that are not session-retained. The listing uses the same read as `ghost_health`'s `**Maintenance overdue:**` and `**Cannot be maintained unattended:**` blocks, so the two diagnostics cannot disagree. A token-shaped project name or id is withheld behind the guard placeholder; an ordinary one prints unchanged. A read that cannot be made is reported as `! maintenance overdue: could not be read: …` on the status path (and `**Maintenance overdue:** could not be read: …` in health), not a failed check.

Status also reports how fast `memory_history` is filling, and how much of that is noise:

```text
  - history: 8 version rows in 24h, 6 restatements (75%), deepest memory 7/50 versions, store 8/20000 rows
  ! 75% of the 8 version rows written in the last 24h restate the version before them (warning threshold 20%) — they take up room without recording anything, and the retention caps are what evict them: `ghost history compact` reclaims pre-#727 restatements and deliberately leaves what this build wrote, plus the newest version of any memory
  ! memory "1F2E3D4C5B6A7988" is closest to the per-memory cap: it holds 7 of its 50 versions and wrote 7 in the last 24h, so the cap is 6.1 days away at that rate (warning threshold 14 days)
```

The restatement finding is careful about what it tells you to run, and the care is
the point. The share counts **every** version row that recorded exactly what the row
before it held, while the compaction removes only a subset: a memory's newest
version, a row naming another memory, any phase but `reflect`, anything recorded
after the repair's own `--before` bound, and every row of a memory that has since
been deleted. The report therefore measures the **pressure** a store is under rather
than what a command could reclaim, and the sentence says so — the caps are what
evict a restatement this build wrote, because the repair will not touch it.

That last guard is why this matters more now than it did. A `delete` tombstones a
memory and its history is **frozen**: no repair and no compaction will ever remove
those rows, and since [retention tiers](#ghost-memory-save) give `expires_at` a day
to arrive, a store now retires memories nobody asked it to. A store that churns
through session-tier memories fills its table with rows only the store cap can
reclaim, oldest-first — which is exactly what the store-cap finding below is for.

The line is store-wide, because both retention caps are (see
[`ghost history compact`](#ghost-history-compact)): how many version rows were
written in the **last 24 hours**, how many of them restated the version before them
of the same memory, the most versions any one memory holds against its cap of 50,
and the table's rows against the store cap of 20 000. A store with no history yet
prints `no version rows recorded yet` rather than a line of zeroes, and a store
with nothing written in the last 24 hours has no rate, no share and nothing to
project, so it prints the numbers and no finding.

`deepest memory` is the **store's widest history** — an aggregate for a line of
totals. It is usually *not* the memory a cap finding is about, and the finding
names its own. The per-memory cap is reached per memory, so its finding is about
one memory by id, quoting **that memory's** two counts: how many versions it holds
and how many it wrote in the window, which is the arithmetic the countdown closes
against. A memory sitting at its cap is trimmed by pruning while it is still being
written, so "at the cap" is the ordinary steady state of an active store rather than
an edge case, and it is a separate sentence from a countdown:

```text
  ! memory "1F2E3D4C5B6A7988" is at the per-memory cap: it holds 50 of its 50 versions and wrote 12 in the last 24h, so its oldest versions are what the trim takes now (warning threshold 14 days)
  ! the store holds 20000 of its 20000 history rows and wrote 310 in the last 24h, so it is at the store cap and the oldest rows in the table are what it trims — not the noisiest ones
```

The id is printed **whole** rather than abbreviated, because here it is an operand:
`ghost history 1F2E3D4C5B6A7988` is what you do with it. It is rendered through the
shared `memory.RefusalArg` renderer — the same one every other stored id a refusal
names uses — which returns exactly the quoted value for an ordinary id, so the
operand is intact, and withholds a token-shaped or over-256-byte one behind a
placeholder naming the field and the format the guard found. A stored id can still hold a
token: `ghost import` now refuses a token-shaped record id through
`memory.CheckImportedID`, but an older store, a restored snapshot or a hand edit
can hold one, so a `ghp_`-shaped 40-byte id can still be a stored id, and both
this surface and `ghost_health` print this same sentence.

Each finding gets its own `!` line, naming both the number that tripped it and the
threshold it tripped against:

| Finding | Fires when |
|---|---|
| restatement share | **more than 20%** of the last 24 hours' version rows restated their predecessor. 20% exactly is silent: a small amount of restatement is the ordinary shape of a working store, and a threshold that fires on it teaches an operator to ignore the line. Measures pressure, not what `ghost history compact` would reclaim — see above. |
| per-memory cap | some memory reaches its 50-version cap **within 14 days** at its own 24-hour rate — the soonest memory, measured against what *it* wrote rather than the store-wide rate. Reaching the cap starts trimming that memory's oldest versions, which may be the only record of what it said first. |
| store cap | the table reaches 20 000 rows **within 14 days** at the store's 24-hour rate. The store cap trims the **oldest rows in the table**, not the noisiest ones, so what disappears when the table fills is the oldest real change — and on a store that has been retiring memories, it is a deleted memory's frozen history, which no repair can reach. |

Reflect over-bound projects are reported as one `! reflect:` line per kind when any project is above the 2000 consolidatable-memory limit for a single consolidation and not consolidated automatically. For a project with at most 2000 consolidatable standing-category (`convention`/`preference`) rows that are not session-retained, the line names the bound, the count per project, and the manual `ghost reflect <project> --apply` after shrinking with `ghost resolve <project> --apply` or `ghost prune --project <project> --apply` (pinned, manual and persistent memories do not count). When more than 2000 of a project's consolidatable rows are standing-category rows (`convention`/`preference`) that are not session-retained, `ghost resolve` loads no standing candidates and `ghost prune` never removes a project-tier row, so neither shrink command can remove enough rows to change the count: its line names the standing categories and says to delete or pin memories manually to bring the project to at most 2000, then run `ghost reflect <project> --apply`. A failed count is reported as `consolidatable count could not be read`. The same figures and remediation are reported by `ghost_health`; the line format differs (`ghost mcp status` prints `  ! reflect: ...`, `ghost_health` prints `**Reflect:** ...`). A token-shaped project name or id is withheld behind the guard placeholder; an ordinary one prints unchanged. It never changes the exit code, the same rule history findings follow.

**A finding is a `!` line, not a failed check.** It never changes the exit code and
never brings back the `Run \`ghost mcp init\` to fix issues.` footer, because the
verdict above is about **wiring** — whether the memory features are reachable at
all — and `ghost mcp init` repairs wiring, not a history table. The repair a history
finding names is `ghost history compact`.

A store that opened cleanly and then could not be read is the one case that prints
an error instead of a finding — the report says so rather than printing nothing,
because a check that cannot run must not look like a check that passed:

```text
  ! history growth: count history versions in the window: no such table: memory_history
```

The read is read-only, takes no write lock, and costs one pass over the window plus
one covering-index pass over the table — measured at 1.7 ms typical and 183 ms worst
case on a full 20 000-row table. It adds no index, deliberately: a standalone
`recorded_at` index would cost a fifth of the cost of *writing* a history row, on
every save, to save those milliseconds on a status line. The same read, and the same
warning sentences, appear in the `ghost_health` MCP tool, so a terminal and an agent
looking at one store are told the same thing about it. The MCP tool reads them through
the store's read-only handle, so `ghost_health` answers while a write in that server's
process is still in flight; this command is a process of its own, so it never queues
behind the server's store lock.

`ghost mcp status` also reports how many `_global` rows are reflection-written and consolidatable and how
many near-duplicate clusters they form, with the command that folds them. `_global`
has no checkout path so no unattended `ghost lifecycle` run ever reaches it, yet
its rows are injected into every session. The count is reflection-written only because `ghost maintenance consolidate-global` folds only reflection-written, consolidatable rows; other consolidatable `_global` rows (for example `ghost_save_global` rows) are listed under **Near duplicates:** and consolidated by `ghost reflect _global --apply`. The line prints ` - _global: %d memories, 0 reflection-written consolidatable` when there are no reflection-written consolidatable rows; ` - _global: %d memories, %d reflection-written consolidatable — nothing to fold` when there are reflection-written consolidatable rows but no clusters; otherwise ` - _global: %d memories, %d reflection-written consolidatable, %d near-duplicate cluster(s) covering %d rows` and, when at
least one cluster exists, a `!` line names `ghost maintenance
consolidate-global --apply` as the repair. A read that fails prints `! _global:
could not be read: …` rather than nothing. When live near-duplicate pairs
exist among any consolidatable `_global` rows, a follow-up `! Near duplicates:
%d live near-duplicate pair(s) in _global: … — run `ghost reflect _global
--apply` to consolidate` line lists up to five sampled pairs by id and names
that command as the repair; the scan selects only consolidatable rows (frozen
rows do not count against the bound) and stops after 2001 rows fetched — the
bound plus one to detect truncation — so rows past it are never returned to
the scanner or decoded; a scan
that reached the row bound adds a `!` line naming the bound, and a failed pair
read prints `! Near duplicates: _global could not be read: …` rather than
nothing. No `! Near duplicates:` pair line prints when no live pair is found
in the scanned prefix, but a capped scan still prints its `!` bound warning —
the pair may sit past the bound. The same line and the same warning appear in `ghost_health`, so
a terminal and an agent reading one store are told the same thing about it. Both diagnostics read through `Store.GlobalConsolidationDiagnostics`: the total
and reflection-written consolidatable counts are aggregate queries and the
planner's rows are fetched with `LIMIT 2000` in SQL, so rows past the bound are
never returned to the scanner or decoded, and the read says so when the full
count shows that bound cut the input; `ghost maintenance consolidate-global`
plans every row.

Status also reports, per project, the share of live rows reflect cannot consolidate and why:

```text
  - myproject (a1b2c3d4): 10 memories — 8 frozen (80% excluded from consolidation: pinned 2, persistent 1, manual 3, builtin 0, resolved 2; 2 consolidatable)
```

Pinned, persistent, manual, builtin and resolved rows are never consolidated (`memory.IsConsolidatable` / `replaceableRowSQL`). A project whose rows are mostly frozen looks maintained while nothing can shrink it, so the report discloses the frozen share per project with the reason breakdown; a failed read prints `consolidation exclusion could not be read: …` rather than nothing. The same per-project lines appear in `ghost_health`. A token-shaped project name or id on the line is withheld behind the guard placeholder; an ordinary one prints unchanged.

### `ghost mcp wiring`

Checks every MCP client's wiring against the sources embedded in **this** binary, in one pass:

```bash
ghost mcp wiring
```

It is read-only — no store, no network, nothing written — and **silent** when every client it finds is current, so a report means something to read. Each finding names the `ghost mcp init` command that repairs it. The checks are the same ones the end of `ghost mcp status` prints, but here they are all four clients at once and against this binary's own embedded plugin sources rather than one client's full health report.

The distinction matters because two of the checks — the opencode lifecycle plugin and the goose plugin package — byte-compare the installed files against the sources embedded in **the image running the check**. Run from a binary other than the one that installed the wiring, and the comparison is against the wrong sources: this is why [`ghost upgrade`](#ghost-upgrade) runs the check in the release it just installed rather than in the process that performed the upgrade.

## Hooks

```bash
ghost hook <event> --source <host>
```

Events currently used by the host adapters include:

- `session-start`
- `stop`
- `session-end`
- `message-submit` and `edit` (Claude Code only): the working-moment events, wired to Claude Code's `UserPromptSubmit` and `PostToolUse` (matcher `Edit|Write|MultiEdit`) by `ghost mcp init` and by the plugin manifests. Each runs a keyword-only search of the project's own memories (the message text; for an edit, the file's name and the identifiers in what changed) and, only when a row clears the keyword floor, prints `{"hookSpecificOutput":{"hookEventName":…,"additionalContext":…}}` with at most 1,500 characters. Most turns print nothing. A row already shown in the session (including by the session-start block) is never repeated, and the session-start block and every delivery share one 10,000-byte allowance. A message that states a standing rule (a directive with never/don't/always/stop/must, a "we use / we don't" statement, or a correction opening with "no," or "that's not") also draws a one-line nudge asking the agent to save it with `ghost_memory_save` (category preference or convention) before acting and to check for a contradicting memory. When a memory delivery is shown in the same turn, the nudge is included in that block within the same 1,500-character limit. The nudge is printed only once the session, data directory and project resolve, so a directive with no session id, a refused data directory or an unknown project stays silent; a nudge that goes out alone, with no memory row, is not counted against the allowance. The ledger of what a session has been shown and spent lives in a file named from a digest of the session id, so two sessions never share one. No embedding or model call is made; a delivery under a held write lock still prints, but its retrieval record is dropped with a WARN on stderr, so that row is missing; and every error, refused data directory, missing session id or subagent payload is a silent exit `0`. Every other source gets a silent no-op for these two events. Re-running `ghost mcp init` adds neither hook twice and leaves other hooks in the same events alone; `ghost mcp status` reports them as optional.
- `pre-compact` (Claude Code only): wired to Claude Code's `PreCompact`. It saves durable facts the same way a stop does, then records a short handoff — the current task, open questions, the files in play and a pointer (session id plus transcript position) back to the raw history — as a session-retention row that expires with the conversation. The handoff carries a bounded number of open questions, deduplicated by wording, minus any a later assistant turn answers (matched by a word-prefix check that every distinctive term of the question appears; a question with fewer than two distinctive terms, meaning four or more letters and not a stopword, is never closed). Token-shaped file paths are withheld from the files-in-play list, and a token-shaped session id or transcript path is withheld from the pointer; the stored transcript path carries the placeholder and the stored session id is a fixed marker plus a SHA-256 digest of the id so two such sessions keep distinct rows without retaining the raw value, and a stored handoff line that still holds one is withheld on compact replay. `ghost mcp init` adds the hook once and leaves it alone on a re-run; other sources get a silent no-op. The next `session-start` with `source=compact` puts the newline-terminated handoff ahead of the ranked block, both inside the session-start byte cap, clamping an oversized project name or printed `project_id` handle; without a handoff it keeps the short notice that points at `ghost_project_context`.

The standing-rule nudge is measured by a local program under `eval/standingrules`, not by a Ghost subcommand. Given a directory of recorded session logs and a store path, it reports how many user messages the detector would flag (the share to judge for false positives) and how many repeated corrections named a rule that was not yet in the store at the moment of the repeat, listing each such repeat with its earlier rule; a repeat reads unknown, outside both figures, only when the rule is absent from the recorded rows and an unrecorded row exists. It calls the same detector the hook calls, opens the store read-only, and reads only those two paths. `-list` prints every flagged message so the sample can be judged; `-project <id>` narrows presence to one project and `_global`, and the report names the scope — unfiltered, an unrelated memory in another project sharing two words with a rule can read as present. The generic development words come from the same single list the working-moment floor uses.

Supported source tokens include `claude-code`, `opencode`, `codex`, `goose`, and `antigravity`. A missing or unknown source fails open with one diagnostic line and exit status `0`; it does not silently route through another host. Re-run `ghost mcp init` to repair legacy wiring.

`--source antigravity` reads Antigravity's camelCase payload: `hookEventName` (`SessionStart`, `Stop`; `PreInvocation` is read as `message-submit`), `conversationId` as the session id, `transcriptPath`, and `cwd`, falling back to the first non-empty entry of `workspacePaths`. A payload that names no event takes the event from the command line. When `cwd` is home, root, or no project, the first workspace path that resolves to a project is used instead, before the `routing.default_project` fallback. A payload whose `rootConversationId` differs from its `conversationId` is a subagent and does nothing, and a `stop` with `continuationActive` true follows a Stop hook that kept the turn going, so the turn's first stop has already run the lifecycle and this one starts none. `fullyIdle` is not read: it is false while any background task runs, and Antigravity has no session-end hook, so waiting on it would leave a session with a long-running task without a lifecycle run; the lifecycle's own pid and cooldown checks absorb a stop on every turn. The workspace lookup opens the store only for a session start and a stop that starts a lifecycle run, never for the per-model-call and per-tool events. Antigravity parses a hook's stdout as protobuf JSON, so every Antigravity hook prints exactly one JSON object: a session start with context prints `{"injectSteps":[{"systemMessage":{"systemMessage":"<ghost_session_context>…</ghost_session_context>"}}]}`, and every other case, a fail-open included, prints `{}`. `ghost mcp init --client antigravity` registers the MCP server in `~/.gemini/config/mcp_config.json`, setting only the `ghost` entry's `command` and `args` and keeping every other key in the file; the hooks themselves are wired by an Antigravity plugin's `hooks.json`.

A stop or session-end payload names its transcript by path, and Ghost opens that path only after confirming it is a regular file: a FIFO, device, socket or directory is logged with one fail-open line and skipped unopened. Opening a FIFO for reading blocks until a writer appears, which would hang a hook that is documented to fail open.

The same rule covers the per-project lifecycle claim — the file that says a maintenance run already holds this project — which the stop hook reads before it spawns one and the session-end hook reads too. The claim is opened without blocking and refused unless the open file is a regular one, so a FIFO, device, directory or symlink planted there reads as **no claim** and the hook spawns the chain it was about to spawn instead of waiting on a claim that was never going to answer. The data directory is created 0700, so only your own processes can put one there.

The claim itself is published the same way round: a staging file is written beside it and renamed onto the claim path, so a reader never sees a half-written claim. The staging file carries a name nothing else can predict, and it is removed if the publish fails — a claim that cannot be published (a directory sitting where the claim belongs is enough) leaves the data directory exactly as it found it rather than a stray file beside it, and a symlink planted at the old fixed staging name is never written through.

The same payload path is what names the one entry the hook will sweep in a host's temp directory. The opencode plugin materializes the session's `messages.jsonl` under a `ghost-` plus six-character mkdtemp directory there, and after the run the hook removes exactly that layout — that file alone in a real directory of that name, owned by the current user, directly inside a temp base the host could have used — as two plain removals, the file and then the directory, never a recursive one, so an entry appearing between the check and the removal keeps the directory. Every other `ghost-…` entry of the temp directory is left in place: another session's directory, a harness scratch directory and a bench directory all fail the name, layout or ownership check. A codex payload never sweeps anything at all, because codex hands over its own rollout file under its own home rather than a directory materialized in the temp directory. Every failure leaves the entry in place; the sweep is best-effort.

`ghost hook` is normally called by an MCP client or lifecycle adapter, not by hand.

## Memory maintenance

All maintenance commands are dry-run by default. Preview the result before passing `--apply`.

### `ghost reflect <project>`

Consolidates memories for a project:

```bash
ghost reflect myproject
ghost reflect myproject --apply
```

| Flag | Meaning |
|---|---|
| `--tier auto\|cli\|opencode\|sqlite` | Select the consolidation backend. `auto` is the default and routes to the calling harness when available. Any other value (case matters, so `AUTO` is one) is refused with exit 1 naming `auto`, `cli`, `opencode` and `sqlite`, before the store is opened. |
| `--apply` | Save the consolidated result. |
| `--restore` | Restore the most recent consolidation snapshot. Only the rows the project still holds are reverted: a memory promoted to `_global` after the snapshot is left alone, because the project no longer owns it. A promoted merge keeps what it took from the rows the replace consumed — their carried evidence and decision links — so after a restore the restored sources and the `_global` row both carry the decision, and a supersede reports the two as ambiguous until the `_global` row is removed by hand. A row whose content the restore reverts is re-queued for re-embedding and re-linking in the same write, because its vector described the text that was reverted away; a row whose content the restore leaves alone keeps its vector. The retention tier the snapshot recorded is put back too, even over a tier a later save or fold raised, since the snapshot is the undo history — matching how a restore already reverts content and scope. The updated_at stamp the snapshot recorded is put back too, so a restored memory keeps the write clock it had rather than the replace's or its created_at. A snapshot taken before that column (schema v29) recorded no stamp, so the restore leaves the stamp as it is. The expiry is re-derived through `sessionExpiry` only when the tier actually comes back as `session` on a row that carries none, so an untouched row keeps its own; a snapshot taken before the tier column (schema v26) recorded no tier, so the restore leaves the live tier alone and prints a note saying how many covered rows it could not restore one for. |
| `--require-llm` | Fail instead of falling back to the offline SQLite/Jaccard tier. |
| `--allow-drops` | Apply even when memories would be removed without a merge. Every category is under the drop guard, so without this flag an input memory no surviving memory explains is re-added verbatim instead of deleted. **Nothing is exempt**: an explicit `obsolete` drop, a rewrite, and a `superseded by <id>` drop are all audited the same way, and a row the model disposed of comes back unless a single output memory carries at least 45% of its tokens. A merge source is audited against the text of its OWN merge, not the whole result. Both are compared after the content cap is applied, so an over-8000-byte merge is audited as the truncated text that will be stored and a source cut out of that stored text is retained. A memory the harness simply never named is carried through unchanged, so a rewrite is not a free change of wording — its replacement has to carry the memory's substance, or the old row survives beside it until a later `ghost resolve` or `ghost supersede` demotes it. The cost of that is a possible duplicate; the alternative is a silent deletion with nobody watching. |
| `--promote-globals` | Promote cross-project candidates into `_global`; without this flag they remain project-scoped. A promoted merge inherits from the project rows the replace consumes exactly what the project-scoped merge would — their retention tier, validity and verification stamps, decision links, evidence and a history successor on each source's delete row — and from a source the replace keeps live only its decision links; with no project half (a global-only apply) it inherits nothing and consumes nothing; a failed promotion or an unensured `_global` project is written back as that same successor only when the project replace runs, while a global-only fallback leaves its source rows live. On that project-replace return, a candidate with no explicit scope and with claimed source rows (replaced or restated) is not refused by a same-text row under another scope: that row stays live and untouched while the candidate takes the row it restates or a compatible same-text row, or else is inserted beside it under its inherited scope; a global-only fallback does not take this path. A promoted merge whose sources' decision links do not fit in one source_ref is refused with its sources kept, as in the project; so is one whose links only overflow beside those the `_global` row it folds into already carries, which is found at the write and reported as the same overflow drop, never as a candidate kept in the project. A merge that consumes a decision companion, and whose text a manual or pinned `_global` row already holds, folds into a replaceable `_global` row holding that text, such as the one an earlier round promoted, or else is promoted as a fresh `_global` row beside it, as the project path inserts one beside a manual row, so the decision link and evidence it inherits sit on a row a later supersede can retire, and the manual or pinned row is left untouched. Any other merge with such text still folds into that row and strengthens it, and the evidence of the rows it consumed is deleted, not carried. |
| `--skip-unchanged` | Skip the LLM call when the consolidatable set is unchanged since the last applied pass. With `--apply` it also turns the input bound below into a reported skip (exit 0) instead of a refusal. |
| `--full` | Print the full text of every memory the run reports, instead of the 120-byte preview. Display only — the result and the write are identical either way. |
| `--source <host>` | Explicit harness: `claude-code`, `opencode`, `codex`, `goose`, or `antigravity` (which runs through the claude CLI, since Antigravity has no one-shot mode Ghost can drive). Any other value is refused with exit 1 naming those five, before the store is opened; a known source whose binary is missing is not refused (see below). |
| `--project <name>` | Project name instead of the positional form. Takes the next argument verbatim, so dash-prefixed names work. |

The `auto` tier uses the explicit source when provided, otherwise detects the calling harness. It does not silently switch to a different harness or billing path. When a source is known but its CLI binary is unavailable, auto can fall back to SQLite; the offline tier is also available for an explicit local run.

One run consolidates at most 2000 memories, counted over the consolidatable set (pinned, manual, builtin, persistent and resolved rows do not count). Every tier rewrites its whole input at once: a harness tier is sent all of it, and the SQLite floor compares every pair, which took 1.8s at 2000 rows and 43s at 10,000. Above the bound nothing is written. A manual run exits 1 with `error: project <p> has <n> consolidatable memories, above the 2000 limit for a single consolidation — nothing written; to consolidate it, bring it to at most 2000: ...`, naming `ghost resolve <project> --apply` and `ghost prune --project <project> --apply` as the ways to shrink the set. When more than 2000 of a project's consolidatable rows are standing-category rows (`convention`/`preference`) that are not session-retained, `ghost resolve` never retires them and `ghost prune` never removes them, so neither shrink command can reach the bound: both the refusal and the skip instead name the standing categories and say to delete or pin memories manually to reduce the project to at most 2000, then run `ghost reflect <project> --apply`. Under `--skip-unchanged --apply`, the lifecycle's form, the same condition prints `reflect: skipping — project <p> has <n> consolidatable memories, above the 2000 limit for a single consolidation; nothing written, and not a failure. ...` on stdout and exits 0, so the phase records no failure and stores no signature. The bound is checked from the count before backend selection, as the empty-input no-op is, so an undetectable caller or an unavailable CLI does not turn the skip or the refusal into a backend error. A token-shaped project operand (the positional or `--project` value, whether or not it names a stored id) is withheld behind the guard placeholder in the `Project:` header, the `--restore` completion line, the no-consolidatable-memories no-op line and both over-bound sentences, the same rendering the coordinator's own `lifecycle:` lines use.

A project with no consolidatable memories — every live row is pinned, persistent, manual, builtin or resolved — is a successful no-op: `ghost reflect` prints `No consolidatable memories for project <p>; skipping consolidation (no LLM call).` and exits 0 without spawning a harness or writing a skip fingerprint. The input is checked before backend selection, so an unavailable selected CLI does not turn the no-op into a failure; with consolidatable input the unavailable-backend refusal is unchanged. Unconditional selection refusals — the removed `haiku` tier and `--tier sqlite` with `--require-llm` — still apply before the no-op. The unattended lifecycle reflect phase therefore records no failure and raises no paused-maintenance alert. The same is true when no CLI binary is available at all: the run does not record the no-backend reflect failure and writes no lifecycle failure marker, and the stop hook's no-backend skip path leaves no failure marker for the project; a project with consolidatable input within the bound keeps the no-backend failure record and marker. A project above the consolidation input limit is likewise not a no-backend failure: the unattended reflect phase is a clean skip (exit 0, no marker) and the stop hook's no-backend path writes no marker for it either.

A harness-backed consolidation is asked for operations on the memory ids it is shown — `keep <id>`, `merge <id>,<id> -> <text>`, `rewrite <id> -> <text>`, `drop <id> reason: obsolete | superseded by <id>` — rather than for a rewritten list of memories. A memory leaves the corpus only through one of those operations: named as a merge source, named for a rewrite, or named in a drop with a reason — and only where a surviving memory accounts for it, or `--allow-drops` accepts the deletion. Naming an id is not by itself enough: a `rewrite` whose replacement does not carry the old row's substance leaves that row in the corpus verbatim, so a rewrite is not a free change of wording on an unattended run. A `superseded by <id>` drop also names the row that replaces the dropped one, and the apply acts on that: the named row claims the dropped row, so the dropped row is deleted into it rather than left as a row nothing accounted for, its delete history names it, and the decision links the dropped row carried — the ones a later `ghost supersede` finds a decision's companion by — reach the row that states the decision now. That claim follows the named successor: a keep restates it, and a merge or rewrite that consumes it inherits the dropped row's ids and decision link on the row it writes, while another emission that merely produces the same text takes only its own replacement id, so the drop's synthetic replacement record is joined by the successor's id and never by its text, and the dropped row's decision link cannot land on a second live claimant. Anything the response does not name is carried through unchanged, byte for byte, so it keeps its id, its embedding, its links and its age. A merge or rewrite that introduces a path, hash, version, hostname or number found in none of the memories it names is rejected and those memories are kept as they are, which is why a `rewrite` fixes a claim and never a specific. The learned-context paragraph the response carries beside its operations passes the same checks before it is stored: a commit SHA no input memory or recent commit holds, a known other project the input never mentions, or a path, hash, version, hostname or number none of the input memories, commits or the project's own name and language carry drops the whole paragraph, and the previous learned context is kept. The stored paragraph never grounds the next one, or a memory: it is an earlier answer, not evidence. The drop is logged at WARN by the check that tripped and the tokens it found, without the paragraph's text, and the consolidation beside it is applied as usual. An operation Ghost cannot read, an id it did not supply, or a response carrying no operations fails that tier's result, and consolidation falls through to the next tier. One such rejection does not end the pass by itself: the same prompt is sent once more with the reader's complaint attached, the second answer is read under the same rules (no fuzzy ids, no partial application), and a run that needed that turn reports `repair: 1` on its `Result:` line. A second rejection fails the result as described above.

The report ends with an accounting of every input id, printed the same way for a dry run and for `--apply` and before the write, so a dry run previews it exactly, with one exception: a merge whose text is byte-identical to a stored memory with a different scope than its sources share is refused at the write and listed as a merge in the preview:

```text
Inputs (7) accounted for; every count below is ids, so they add up to it:
Merges (3):
  new <- A1B2…02, A1B2…03, A1B2…04   (48 B from 141 B)
Refused by the grounding check (0):
Refused because the merge folds more decision links than one source_ref can hold (0):
Refused because the sources' scopes disagree (0):
Rewrites (1):
  A1B2…05 -> the ledger ingests through the bastion on port 2222, never 22
Dropped (1, each audited by the drop guard):
  A1B2…06 reason: obsolete — nothing in the result carries it; the drop guard re-added 1 row verbatim
Deleted (0):
Kept verbatim: 1    Passed through (not named): 1
```

Every input id appears in exactly one line or one count, and every count is a count of ids — a merge may name any number of sources, so `Merges (3)` above is three ids folded into one row, and the numbers add up to the input total. Every id is quoted in the spelling the database holds: the parser accepts any case (`memIDKey` compares case-insensitively) and resolves every operation id and drop target to the stored row's own spelling before the result records it, so a response that spelled an id differently still names the row it matched and carries the stored spelling into the apply. That quoted-id discipline is what makes the count arithmetic checkable, and the reason an input a merge consumed can no longer disappear from the report. A merge line names no successor id because the merged row does not exist until `--apply` writes it; `ghost history <id>` shows the `related_id` that names it. `Deleted` is the set of rows an apply removes, one line each with the reason, and it is counted by the replace's own reuse pass rather than by asking whether the row's text is still in the result: a keep or pass-through claims the row it restates by id before text-keyed reuse runs for the rest, so a rewrite or merge whose text equals a kept row's text never takes that row regardless of operation order: the kept row keeps its identity, and the rewrite or merge grows its own successor row. The remaining emissions reuse stored rows by byte-identical content and claim **one** row per emission — a row among the emission's own named sources first, then the row in the same category, else the oldest in `(created_at, id)` order — so two unnamed inputs holding the same bytes each carry their own pass-through emission and claim their own row, and both stay live unless an explicit merge or drop consumes one. A row nothing carries is a loss; a row whose identical twin was reused is a deduplication, and the knowledge is still in the project either way. The offline SQLite tier records each cluster it collapses as a merge naming every member id against the emitted text, so its absorbed duplicates appear under `Merges` and the surviving row inherits their retention tier, claims, evidence, decision links and delete-history successor. A cluster whose member scopes disagree or that mixes scoped and unscoped rows is refused by the replace and every member is kept with its scope unchanged, and a cluster whose members' decision links overflow one `source_ref` is refused the same way; the overflow check counts every cluster member's links, not only rows matched by content. A line the drop guard overrode says so, rather than leaving a drop to be read as a deletion that did not happen. A `superseded by` reason names the successor it replaces, so that id is quoted on the drop line and accounted for by its own count — the accounting is per input id, not per mention.

The `Applied:` line states how many rows the replace removed (`Applied: 0 memories consolidated, 2 removed`) whenever that count is non-zero, and says nothing about removal otherwise. A round whose every emission the concurrent-edit guard refused can still delete the rows nothing claimed, and the count is what tells the operator so; the restore hint follows on the next line.

A round that compresses hard is reported on stderr: a corpus of six consolidatable memories or more that keeps less than half of them prints `WARNING: consolidation left N memories in the project vs M consolidatable (>50% reduction)`, counted as the memories the project ends up **holding** — a cross-project candidate counts as held with promotion off, because it is folded back into the project. On `--apply` the count is taken after the write, from the rows the project holds once the write is done — the corpus rows that are still there and the rows the write made: a proposal dropped for holding a token-shaped value was never written, so it is not a memory the project holds, and a proposal the store refused — a merge whose sources' scopes disagree, a merge that folds more decision links than one `source_ref` can hold, or a claim on a memory that changed or was deleted during the round — writes no row of its own and keeps every source row live, so an N-source refusal counts as N held memories rather than one. A corpus row that stopped being replaceable while the round ran — pinned, resolved or made persistent by another writer — is still a row the project holds, so it counts too. A round that wrote nothing prints no count at all, because the corpus still holds every row it held. A dry run prints the count before the write, from the proposals before the drop: the drop of a token-shaped proposal happens inside the apply, which a dry run never reaches, so a dry run's count can differ from the count the apply prints.

Four refusals are reported apart, because each asks the next run for something different. An emission the **concurrent-edit guard** refused claimed a memory that changed or was deleted while the harness was answering, so that memory is still live and still needs consolidating: the note says so and records no skip fingerprint, so `--skip-unchanged` re-merges it. An emission held back because its memory was **written in the same second the pass started** is the same refusal with a different reason: the window's own stamp and the row's `created_at` are both second-precision, so the fail-safe comparison cannot tell that row from one that arrived during the round. Nothing changed, and the proposal is still refused — the row is kept, nothing is written, and no fingerprint is recorded — but the report says the proposals were held back and that running the pass again applies them, instead of claiming a memory changed. An emission dropped because it **folded more decision links than one `source_ref` can carry** is a property of the corpus, not of the window — every merged memory stays live and linked to its own decision, and re-proposing the same merge would overflow again for the same reason. That one gets its own line (how many links, and the 512-byte bound) and does **not** block the fingerprint, so a later `--skip-unchanged` skips the project rather than paying for the same refusal on every round. A merge that overflows has to be split, or the memory recorded by hand. The accounting lists it under `Refused because the merge folds more decision links than one source_ref can hold` in the dry run and the apply alike, one line per merge naming its sources, the link count and the bound (`<ids> <- the merge folds 13 decision links, whose joined source_ref would exceed the 512-byte bound; the sources are kept unchanged`), and not under `Merges`. The verdict is the write's own rule over the input memories' `source_ref`, and the write checks it before the scopes, so a merge that would fail both is listed as an overflow only. A memory the merge does not name whose text is already the merge's text is kept by the write as well, so the same line names it (`…; the sources are kept unchanged, and so is <id>, which already carries the merge's text`) instead of the obsolete drop or plain keep the response asked for; one another merge or a grounding refusal already names stays on that line, and one an accepted output merges, rewrites or supersedes, or keeps while superseding another memory, is listed under that operation, because the write applies it. The third, a merge whose sources' scopes disagree (or mix scoped and unscoped memories), is refused the overflow's way: both sources stay live under their own scopes, the note says the merge was refused because the scopes disagree, the fingerprint is still recorded, and the accounting lists it under `Refused because the sources' scopes disagree` in the dry run and the apply alike. The write asks both questions of every surviving output, not only of a merge: `drop <id> reason: superseded by <survivor>` hands the dropped row to the survivor, so a `keep`, `rewrite` or pass-through of the survivor — or a merge of it — folds the dropped row's scope and decision links into its own and is refused when they disagree or overflow, with both rows kept. The accounting lists every row the refused output claims, the dropped one included, on that refusal line, which names the operation it came from (`<ids> <- the keep is refused because its sources' scopes disagree (…)`, `<ids> <- the rewrite folds 14 decision links, …`, with `, and so is <id>, which already carries the <kind>'s text` when an unnamed row already holds the clamped text), and under neither `Dropped` nor `Kept verbatim`. A memory the drop guard hands back verbatim after such a refusal, or after an overflow, lands on the memory that was kept as a keep, so no copy of it is written. A proposal dropped because it holds a token-shaped value is removed by the write boundary: any stored memory it was carrying forward is deleted by the replace if replaceable, and the round reports it separately. When a round writes nothing and more than one of these reasons applies, the `Applied:` line counts every reason on one line rather than naming only one: each single-reason line is printed only when its reason is the round's sole refusal, so an overflow beside a concurrent edit or a token-value drop beside any store refusal is reported as both and is never folded into another sentence. The same-second count is added to that line only when there is one, and the token-value drop count is added whenever present with any other reason, keeping the remove-by-hand instruction. A round with no same-second refusal reads exactly as it always did when no token drop is present.

CLI-backed maintenance runs each harness with an allowlisted environment, isolated configuration, and tools/MCP disabled; see [Harness subprocess environment](configuration.md#harness-subprocess-environment). Each call is bounded by its own deadline as a whole (an explicit consolidation timeout of 0 removes even the client's 5-minute per-call default for the consolidation's calls; see configuration.md): the harness starts in its own process group, the deadline signals that whole group and force-kills whatever the grace period left, and a short backstop closes the harness's output pipes, so nothing a harness started can hold the call open past its deadline. The group is also checked once the call returns — after a clean exit and after the backstop expires, not only when the deadline cancels it — and a helper still in it is swept the same way, so nothing a harness started outlives the call in those cases either. Because the harness is in its own group, the maintenance commands catch SIGINT/SIGTERM — and on unix SIGHUP, so a closed terminal or a dropped SSH connection stops them the same way, unless the command was started with SIGHUP ignored (`nohup`), which keeps it running — and cancel their work, so an in-flight harness is signalled before the command exits rather than orphaned — and a cancelled run is fatal rather than a tier failure, so it does not fall through to the mechanical consolidation and cannot apply a rewrite the operator stopped; a consolidation that outlives its own `consolidation_timeout_minutes` bound is refused the same way, so an expired deadline is never applied and never reports success, even on the offline tier that ignores the context.


### `ghost resolve <project>`

Marks resolved-evidence memories so they leave ranked session injection while remaining searchable:

```bash
ghost resolve myproject
ghost resolve myproject --apply
ghost resolve myproject --reassess
ghost resolve myproject --mark a1b2c3d4,e5f6a7b8 --apply
```

| Flag | Meaning |
|---|---|
| `--apply` | Stamp `resolved_at` on confirmed memories, or on the ones `--mark` names. |
| `--reassess` | Re-judge memories that are already resolved instead of unresolved ones. |
| `--stale-report` | Print a deterministic, no-LLM report of stale status-note candidates. Writes nothing to the store. |
| `--older-than <duration>` | With `--stale-report`: age cutoff, default `14d`. Accepts `Nd` or a Go duration. |
| `--out <path>` | With `--stale-report`: write one memory id per line for `--mark-file`. |
| `--mark <ids>` | Stamp `resolved_at` on these named memories, on your say-so. Comma-separated. Not combinable with `--reassess`. |
| `--mark-file <path>` | The same list, one id or prefix per line. |
| `--only <ids>` | With `--reassess`: judge only these memories. |
| `--only-file <path>` | With `--reassess`: the same, one id or prefix per line. |
| `--source <host>` | Classify through `claude-code`, `opencode`, `codex`, `goose`, or `antigravity` (through the claude CLI). Not used by `--mark` or `--stale-report`. |
| `--project <name>` | Project name instead of the positional form. Takes the next argument verbatim, so dash-prefixed names work. |

The classifier is KEEP-biased in code, not only in prose. A local keyword prefilter proposes candidates, then a deterministic veto settles a candidate as KEEP with no harness call when its text carries a standing imperative (`never`, `do not`, `don't`, `must`, `always`, `required`), an open marker (`not yet`, `outstanding`, `still pending`, `still open`, `still stale`, `unresolved`, `todo`), or a commit-anchored fix (`fixed in commit`) — case-insensitive and word-bounded. The commit-anchored fix stays live because it states the current behaviour; the crash it fixes is retired by the supersedes edge instead, and the fix itself is retired when a regression supersedes it. The prompt asks whether an agent starting a fresh session would make a mistake, repeat work, or break a rule without the note, and states that a date, PR number, commit hash, or "fixed in" does not resolve one. It also resolves a note that only restates what the repository already holds — the repository is authoritative, so an agent reads the file — while keeping any note that adds a rule, a constraint, or a reason the code does not state, whatever paths it cites. A `RESOLVED` verdict must carry a `closed-by:` fact naming what made the note obsolete; a verdict without one is read as KEEP, so a note the harness cannot explain away stays injectable.

Only explicit KEEP verdicts enter the cache (`memories.resolve_kept_hash`, written as `resolve.KeepStamp` — the bare content hash when no flag is filed against that memory, `<hash>:<flag count>` when one is (#880)); missing or garbled verdicts are counted as UNKNOWN, write nothing, and are asked again — and billed again — on **every** later pass for as long as the parser cannot read them. So "a flag re-asks the note exactly once" is a promise about a verdict that comes back: an explicit KEEP is re-stamped over the evidence it was judged with and then skipped, while a note whose verdict stays UNKNOWN never becomes a cache entry at all. It fails when no source-specific harness can be selected; it never silently falls back to another harness.

`--apply` stamps only rows that still hold the text that was classified (#1052). The pass reads candidates, spends a classify call adjudicating them, and only then writes; a save or edit that rewrote a candidate's text in that window leaves the verdict about text the row no longer holds — and because `resolved_at` is persistent and removes the row from every session start, the write refuses the stamp rather than hiding a fresh instruction on a judgement about its previous text. The match is the exact content the verdict was judged against, and it is in the UPDATE's `WHERE` clause as well as the read that precedes it, so the row stays live and is counted separately in the summary line as **skipped as stale** (`resolved 0 (1 classify call(s)), 1 skipped as stale`). The applied listing that follows the summary names only the rows the write actually stamped: a refused row is not printed as resolved at all — least of all with the pre-write text a verdict was reached on, which is no longer what the store holds. Content, not `updated_at`, is the freshness key: the classifier is handed content (and the KEEP cache is content-keyed for the same reason), so a tag- or importance-only edit never invalidates a verdict, and two writes inside one clock second cannot confuse a rewrite with the save that stored the judged text. The match covers the project as well as the text, because `ghost_memory_promote` can move a row out of it mid-pass by changing `project_id` only — content cannot see that, and a pass over one project must not stamp a row that is no longer its decision (the `--mark` rule) — so a row promoted out of the pass's project mid-classify is counted **with** the stale rows, being a confirmed row the verdict stopped describing. A row declined for any **other** reason — pinned, recategorized, already resolved, `persistent` — is not counted as stale; that decline is silent, exactly as it was before. A demotion that rests on a supersedes edge or a correction memory is refused the same way when that signal is gone at write time — the edge withdrawn, the correction deleted or rewritten during the classify call (#1389) — and is counted with the stale rows.

#### `--stale-report`

Prints a deterministic, no-LLM candidate report for dated status notes that often outlive their usefulness:

```bash
ghost resolve myproject --stale-report
ghost resolve myproject --stale-report --older-than 14d --out ids.txt
ghost resolve myproject --mark-file ids.txt --apply
```

The report lists unpinned, non-persistent, non-preference/convention, unresolved rows with no `valid_until` set older than the cutoff whose text matches a named heuristic bucket: release/PR/merge/rollout activity near a date, "as of <date>", "not pushed", "awaiting", or "in progress". A date may be an ISO timestamp (`2026-01-15T10:00:00Z`) or carry an ordinal day (`Jan 15th`). Each row is bucketed by the first matching heuristic. The output prints id, date, and a one-line preview rendered through the existing helpers, and `--out` writes one id per line so the file feeds `--mark-file` unchanged. The report itself writes nothing to the store.

For `_global`, where `--mark` refuses by design, the report prints full ids and names `ghost_memory_update` to set `valid_until` instead of suggesting `--mark --apply`. The report may include an optional supersession hint when a newer row in the same project names the same subject with a later version (a dotted number with a `v` prefix or exactly three parts; without the `v`, one that starts or ends with a year, such as `2026.03.01`, is read as a date). A stored id that is token-shaped, or that cannot occupy one line of a `--mark-file`, is left out of `--out`, and the report says how many were.

#### `--reassess`

Re-runs the vetoes and the classifier over the memories that are **already** resolved, and repairs the ones that now come back KEEP:

```bash
ghost resolve myproject --reassess           # preview: prints the list
ghost resolve myproject --reassess --apply   # clear resolved_at on those rows
```

It is how a wrong resolution gets undone — the ordinary pass never looks at a row that already carries `resolved_at`, so a rule it buried was invisible to every later pass. The repair pass skips the keyword prefilter on purpose: the pool is already the small resolved subset, and a wrongly resolved note is usually hidden by the *absence* of a resolution keyword or by a narrative that reads like a fix. With `--apply` it clears `resolved_at` so the notes return to ranked session-start injection, and records the classifier's KEEP verdicts in the cache under `resolve.KeepStamp` over the same retrieval evidence the ordinary pass reads — the repair reads that evidence once for its pool, asks the classifier with it appended, and stamps what came back with it, so the ordinary gate matches the key and does not ask about those notes again (#880). Both passes therefore write and read one key: before this, the repair wrote the bare content hash, so a repaired note whose audit held a negative verdict **was** re-asked by the very next ordinary pass with the contradiction attached, where a RESOLVED answer re-buried what the operator had just unburied. An unreadable audit does not fail the repair: it warns, appends nothing, and stamps the bare hash — a repair claims only the evidence it could read. A classify failure is fatal and repairs nothing; a clear failure is fatal too and clears nothing either, because every batch runs in one transaction. The clear re-checks the eligibility guard at write time — project, resolved, unpinned, outside the standing categories `convention`/`preference`, and not `persistent` — so a row recategorized or promoted during the classify call keeps its `resolved_at` and is not counted as cleared. An UNKNOWN verdict leaves `resolved_at` alone, records nothing, and is offered again — and billed again — on every later `--reassess` run until it can be parsed; while `resolved_at` stands the ordinary pass never looks at the row. The stop hook's lifecycle phase never passes `--reassess`: it is an operator command.

Rows that the ordinary pass would re-stamp for free are left alone and reported as **still asserted by a link or correction**: the older endpoint of a live `supersedes` link, a row an unresolved correction still pairs with, and a row whose own correction is being repaired in the same run (clearing that correction would put it back in the pool and re-assert the pairing on the next pass). Clearing any of those would print a repair that the next ordinary pass immediately undoes.

Every one of those rows is **named**, one line each, with the thing that holds it — `held by supersedes <source-id>` or `held by correction <id>` — and every holder is listed when more than one applies, because the two reasons have different remedies and only one of them has a command attached to it:

```
myproject: 3 of 143 already resolved judged, 0 KEEP vetoed, 0 KEEP cached, 1 still RESOLVED, 1 still asserted by a link or correction, 0 UNKNOWN, would clear resolved_at for 1 (1 classify call(s))
  9f2c1d4e5a6b7c8d9e0f1a2b3c4d5e6f  [changelog]  held by supersedes 1122334455667788990011223344556677  Cost estimate from May: $148/mo projected; …
```

The id named for an edge is its **source** — the newer note `ghost supersede --withdraw` takes — and all of these ids print in full, not abbreviated to eight characters, because they are operands rather than references: a repair is already in your hand and should not need a second lookup. A token-shaped stored id in the row or a holder is withheld behind the token guard placeholder instead of printed whole.

That hold-back is re-checked to a **fixed point inside one run**, because whether a row is held depends on which other rows the run clears: a row the run clears joins the pool the next ordinary pass reads, and holding a row takes it back out. The re-check iterates until a round finds nothing new (it is bounded, and the bound is reported), so one `--reassess --apply` reaches the answer a second identical pass used to be needed for. A dry run iterates the same way and reports the same rounds and the same held rows — it is a preview of that run, not a cheaper approximation of it.

Only rows the ordinary pass would actually consider are held back: its pairing mechanism pairs the keyword-prefiltered subset, so a durable rule with no resolution keyword is repaired even when a correction being cleared in the same run shares its subject tokens. A hold is not a soft warning — it is reported as asserted on every later run, so the filter keeps the pass from parking a row nothing asserts. When the pool holds no correction-marked memory, the pairing pass returns before tokenizing any row and its marker scan folds runes in place, so the pairing pass does no full-pool tokenization or allocation.

#### `--mark`

Stamps `resolved_at` on the memories you *name*, rather than on the ones a pass proposes:

```bash
ghost resolve myproject --mark a1b2c3d4            # preview
ghost resolve myproject --mark a1b2c3d4 --apply
ghost resolve myproject --mark-file stale.ids --apply
```

`--mark` is for the case no pass reaches. The ordinary pass only ever proposes a memory whose text carries a resolution keyword, and even then it asks a KEEP-biased classifier about *that note* — not about whether another memory in the project supersedes it. So a note whose claim a newer memory says was fixed is frequently invisible to every pass: it holds no keyword, so nothing proposes it. When you have read both notes and know the older one is finished, this is the supported way to say so. The previous alternatives were leaving the memory in every session's ranked context or writing `resolved_at` with SQL — and the SQL route bypasses the `memory_history` row every writer appends, so the record of how the memory reached its current state would show it resolved with nothing saying who decided.

Nothing is classified, so no harness is called, nothing is billed, and the command works on a machine that cannot spawn one at all. The refs are the ones `ghost supersede --withdraw` takes and go through the same code, not a copy of its rules: a full id, or an unambiguous prefix of at least 8 **characters** (counted in characters, not bytes, because that is how the reports abbreviate). A full id is accepted whatever its shape — `ghost import` writes an artifact's ids verbatim — and an ambiguous prefix is refused with the matches listed rather than guessed at.

What it writes is the ordinary store path, so the write is the same one the pass makes: the same eligibility guard, the same `resolve` history row, the same transaction. Two things differ, and both matter:

- The `resolve` history row records **you** as the performer. It is the only resolve row in the database that can say a person decided rather than a classifier judged, which is the whole reason this is a command rather than SQL.
- The memory's cached KEEP verdict is **dropped**. That cache is keyed by `resolve.KeepStamp` (content hash, plus the flag count if any), and a row carrying one is skipped by the ordinary pass as `N KEEP cached`; leaving it would mean a memory buried on purpose came straight back the moment anything rewrote its text.

Only a memory in the project you named is marked. A ref that reaches another project, or a `_global` row (which refs reach, because a promotion moves a row while keeping the links pointing at it), is refused. Naming `_global` as the project is refused too: it holds the promoted memories *every* project injects, so one command cannot decide for all of them. A memory that is **already resolved** is reported as a no-op rather than as a change, and nothing is written on its account — including no history row, since a history row records a write. A **pinned** memory, one in a **standing category** (`convention`, `preference`) and one in the **`persistent` tier** are likewise left alone and reported as such, because a pin is an instruction to keep a memory visible and resolve does not overrule it, and the persistent tier is exempt from resolve (see [Retention tiers](#retention-tiers)). Each is named from the read, so none of them is ever reported as **declined**.

The write is one transaction over the whole request, so a failure rolls the whole thing back and the report says none of them moved — there is no partial mark to interpret. Several ids may be given at once, and the request is settled before anything is written: one bad ref out of five marks none of them.

The eligibility guard is re-checked *where the write happens*, not only where the refs were read, so a memory pinned, recategorized or moved by something else in between is declined rather than stamped. That decline is silent — it is another process's decision, not a failure — so it is reported as its own state (**declined**). Under `--apply` the per-row markers are chosen so the success is never the default: any row state the report does not recognise reads as *not marked*, because a report that claims a change it did not make is worse than one that admits a row it did not write.

Its inverse is `--reassess --only`, and every `--mark --apply` report prints the exact command for the memories it just stamped — scoped, never the project-wide re-judge. The MCP tool `ghost_resolve_mark` does the same thing over the tool surface.

### `ghost supersede <project>`

Proposes and classifies directed replacement relationships:

```bash
ghost supersede myproject
ghost supersede myproject --apply
ghost supersede myproject --reassess
ghost supersede myproject --withdraw a1b2c3d4 e5f6a7b8 --apply
```

| Flag | Meaning |
|---|---|
| `--apply` | Write `supersedes` and `causes` links, or apply the withdrawals `--withdraw` / `--reassess` name. It does **not** withdraw a `supersedes` edge on the ordinary pass — a denying verdict on a live one is reported and left alone (see *Reclassification: the ordinary pass reports a withdrawal it refuses to make* below). |
| `--reassess` | Re-judge the `supersedes` links already in the graph under the current rules and withdraw the ones they no longer support. Takes `--consensus N` (see below). Not combinable with `--withdraw`. |
| `--withdraw <source-id> <target-id>` | Withdraw one named link — by default the `supersedes` edge from `source-id` (the newer note) to `target-id` (the older, buried one), and the `causes` edge when the pair has no `supersedes` one. Repeatable. `--source` and `--threshold` are not used: nothing is classified. |
| `--relation <supersedes\|causes>` | Which edge `--withdraw` acts on, for a pair that holds more than one. `supersedes` is the default, so a pair holding **both** needs this flag: it is the one case where the default and the operator's intent can differ. Only valid with `--withdraw`. |
| `--threshold <float>` | Minimum cosine similarity for a candidate pair; default `0.80`. Must be a number in `(0, 1]`: cosine runs from -1 to 1, so `0` or below would send every neighbouring pair to the classifier (one classify call each) and anything above `1` would propose nothing. A value that does not parse (a typo, a decimal comma such as `0,9`) or falls outside the range is refused with exit 1 rather than replaced by the default. |
| `--consensus <N>` | Classify the same pairs **N times** and act only on what *all N* passes agreed. `N` ≥ 2; default `1`, which is no gate. A pair the passes split on is reported as "not agreed" and nothing is written or withdrawn for it. Costs N times the classify calls. Applies to the ordinary pass and to `--reassess`; refused with `--withdraw`, which judges nothing. Gates the classifier's verdicts only — the deterministic veto is settled before the gate with no classify call, so a vetoed edge is withdrawn on the first pass and is never reported as "not agreed". |
| `--source <host>` | Classify through `claude-code`, `opencode`, `codex`, `goose`, or `antigravity` (through the claude CLI). |
| `--project <name>` | Project name instead of the positional form. Takes the next argument verbatim, so dash-prefixed names work. |

Each candidate is classified as `supersedes`, `causes`, `reversed`, or `neither`, with each note's creation timestamp in the prompt. A `supersedes` link only ever points from the newer note to the older one, so a `reversed` verdict — the classifier says the older note holds the current value and the newer one restates an obsolete claim — is reported and refused instead of written; `--apply` also drops any `causes` link the pair already carries, and reports a live `supersedes` one rather than dropping it. A refused verdict is never recorded in the NEITHER cache, so the pair is not skipped on later passes. The default source is the calling harness. Applying the pass enables targeted demotion during search for genuine replacement pairs.

Candidates come from two sources. The cosine scan proposes close vector neighbours above `--threshold`, and rescues a neighbour **below** that floor when the lexical replacement guess sees a value swapped or retired in the newer text — a rename, a cache moved in-process, a regression naming the commit it undoes. The second source is category-blind: a replacement filed as a decision rather than the fact it replaces is still proposed. Both sources only propose; the classifier still decides every pair, and the same scope, retention and chronology filters apply to both. The rescue is bounded to neighbours the vector scan already read, so a large project pays no all-pairs text comparison.

Setting `GHOST_SUPERSEDE_TRACE=1` adds a `TRACE <newer-id> -> <older-id> …` line per pair to the report: `not proposed` names a pair the candidate scan saw and rejected and why (below the cosine floor, a persistent endpoint, conflicting scopes, tied timestamps, a row from another project, a vanished neighbour), and `proposed: classifier verdict <verdict>` names a pair the classifier decided. A pair outside the vector scan's neighbour window is never seen at all, so it has no line — an absent trace means the pass never observed it, not that it proposed and rejected it silently. It changes no decision the pass makes. An annotated edge that never landed can then be attributed to the right stage instead of guessed from the graph.

**A `supersedes` has to retire *every* claim the older note makes, not one of them.** The link demotes the older note as a whole and marks it resolved, so a claim nobody retired drops out of an agent's context in the same instant as the one that was. A newer note that answers some of the older note's claims and leaves the rest standing is therefore `neither` — and specifically **not** `causes`, even when it reads as an elaboration that acts on the older one, because `causes` requires the older note's content to remain independently true and a partly-retired note by definition does not. A newer note that acts on an older one and retires *nothing* is `causes`; one that retires part of it and leaves the rest is not. The `replaced:` field may name several claims, separated by semicolons, when a whole note really is retired. Four shapes were the recurring wrong edges in [#779](https://github.com/wcatz/ghost/issues/779)'s re-measurement — three dry-run passes each on copies of three real stores — and none of them is a `supersedes`:

| Shape | Example | Why it is not a replacement |
|---|---|---|
| **Partial claim** | The older note lists four things about a nightly run; a newer note fixes one of them. | The other three claims are still true, and the edge would take them out of context with the fixed one. |
| **A log entry** | "Released 4.2: the worker moved to the new queue" / "Released 4.3: the worker gained a dead-letter topic". | Each entry records something that happened and stays true, so the later one does not make the earlier one untrue. Sharing a component, a host or a date is not a shared fact. **The exception, which overrides this rule only and not the coverage rule above: an entry that reports the open issue closed.** A status entry saying the fix shipped retires the earlier entry saying the build never got past it — so a blocker note and its fix are a supersession, while two releases are not. **Narrowing is not closing:** a report that leaves the blocker partly standing, or that is a second sighting of a problem still reproducing, does not retire the earlier report and is `neither` — which is why `#641`'s `status-report-divergence` pair is labeled `neither` and only its `status-report-fix` sibling is a supersession. |
| **A recurring defect** | The same failure seen on two different days. | One still-open problem, not a bug and its fix. Only a note that says it is fixed, and fixes it, supersedes the note that reported it. |
| **Parallel investigation** | Two notes on one stall, each about a different layer. | Neither retired the other; the timestamps say only which was written last. |

That pass measured 55% precision over its 108 distinct proposals, rising to 79% for the edges proposed in all three passes and falling to 33% for those proposed in one — so the wrong edges are an **unstable** classifier as much as a wrong one, which is what the [gate below](#gate-the---apply-on-agreement-between-passes) answers. [#779](https://github.com/wcatz/ghost/issues/779) carries those numbers; the table above is the rule the prompt carries, not a measurement of it.

**Upgrading: the tightened rubric applies to NEW pairs, and only `--reassess` reaches the edges already in the graph.** The NEITHER cache's key prefix moves with the rubric, so every cached verdict is re-asked — a fresh pair is judged under the new rules on the next ordinary pass. But a `supersedes` **edge** that is already live is held quiet by `skip-if-unchanged` until one of its endpoints changes, and a passing pass does not re-judge it. So an edge written under the old rubric stays until an edit touches it, or until you run:

```bash
ghost supersede <project> --reassess --consensus 3   # dry run: what the current rules would withdraw, vetoed edges included
ghost supersede <project> --reassess --consensus 3 --apply   # withdraw it: what all 3 passes agree does not hold, plus the vetoed edges
```

That is the whole upgrade step for the rubric, and it is deliberate rather than an oversight: a wrong edge under a tightened rubric is exactly the case no ordinary pass will look at again, which is the reason the repair path exists. The cache clearing is not the same thing and does not reach edges — a cached verdict is a decision about a pair the graph never linked.

One limit of the new rule is worth knowing, because the parser cannot check it: a `supersedes` answer must name a retired claim, and nothing verifies that it named *every* one. `replaced: the first claim; tbd` is accepted — the check is whether a claim is named, not whether all of them are. The coverage requirement is the model's to follow.
### Gate the `--apply` on agreement between passes

`ghost supersede <project> --apply --consensus 3` classifies the candidate set **three times** and writes only the edges all three passes proposed, in the same direction. A pair the passes split on is reported as **not agreed**, with its count and its ids, and nothing at all is written for it.

```
projy: 6 candidate pairs in 3 classify call(s), 0 cached, 1 supersedes, 0 causes, 0 reclassified, would link
  consensus 3: 18 pair(s) asked, and only what all 3 passes proposed was would link
  2 pair(s) not agreed: the classification passes split, so no edge was written and none was cached — re-run to ask again (fresh passes may agree), or drop --consensus to write the first pass's answer; raising it makes unanimity harder, not easier
  4b1c9e2a -> f0a3d5c7  [not agreed: 2 supersedes, 1 neither]
  91ee6b04 -> 2a7c1f88  [not agreed: 1 causes, 1 reversed, 1 unreadable]
```

**Unanimity, not a majority.** A 2-of-3 majority would write exactly the 0.56 row of that measurement. A pair the model read in one pass and answered differently in another is a pair whose verdict it has not settled, and the gate writes only settled ones.

A not-agreed tally reads in **descending vote count**, so the line leads with the majority — a split of one `supersedes` against two `neither` prints as `2 neither, 1 supersedes`, not the other way round — and a tie falls back to the fixed verdict order (`supersedes`, `causes`, `neither`, `reversed`, `unreadable`) so the same line comes out the same way on every run.

**Raising `--consensus` is not a remedy.** A split at N=3 has to satisfy one *more* pass at N=4, so a larger N makes unanimity strictly harder and can only suppress more pairs. The two things that help are a re-run — fresh passes may land on the same answer — and dropping the flag (or changing `--source`) to write what the first pass said.

Three things are worth knowing before you turn it on:

- **The gate is off unless you type it.** The default is one pass, so a hand-run pass is never silently tripled, and an existing script's bill does not change.
- **It does not multiply the pairs that were already going to be skipped.** A pair `skip-if-unchanged` or the NEITHER cache would have skipped is skipped **once**, and an unchanged live edge is not re-asked at all — so on a converged project the gate costs almost nothing, and the multiplier falls on the pairs that were going to be asked anyway. `consensus N: N × pairs asked` on the summary is the number to check the bill against.
- **A split is not a withdrawal, and not a cache row.** Nothing is written, nothing is withdrawn, and the pair is not cached — so it is asked again next pass rather than frozen on a verdict nobody reached. A live edge on such a pair is untouched and can still be withdrawn later, on a quorum.

`--consensus` also gates **`--reassess`**, which is the only command left that deletes a live `supersedes` edge — the ordinary pass has reported that withdrawal instead of making it since [#845](https://github.com/wcatz/ghost/issues/845). It is refused with `--withdraw` only, which judges nothing: N passes would buy no agreement about a decision you have already made by naming the edge.

The gate costs N times the classify calls and lets a **disagreement stand instead of deleting an edge**, which is the trade. It covers the **classifier's** verdicts and not the deterministic veto: a vetoed edge is settled from the two note bodies with no classify call at all, so N passes of a model cannot agree a rule it never was asked about — a vetoed edge is withdrawn on the first pass, exactly as before. On a copy of a production-shaped store, 6 of 11 withdrawals on a `neither` verdict were wrong *even when three unanimous passes produced them* ([#845](https://github.com/wcatz/ghost/issues/845)'s run, restated in [#862](https://github.com/wcatz/ghost/issues/862)), so a one-pass `--reassess --apply` is the weakest version of the command that repairs your graph. The default therefore stays one pass — an existing script's `--reassess --apply` keeps doing exactly what it did, rather than quietly tripling its bill behind a flag nobody typed — and an ungated `--apply` that withdrew something says so in a note:

```
projy: 4 live supersedes edge(s), 0 not judged, 0 vetoed, 1 still supersedes, 3 neither, 0 causes, 0 reversed, 0 UNKNOWN, withdrew 3, swept 0 causes edge(s) (1 classify call(s))
  withdrew     4b1c9e2a -> f0a3d5c7  [classifier]  neither: both notes are still true
  note: that withdrew 3 edge(s) on ONE classifier verdict each; `ghost supersede projy --reassess --consensus 3 --apply` withdraws one only when all 3 passes agree on it, at 3x the classify calls
```

The note is **scoped to the edges above it**, and deliberately not a claim about the whole command: those are the classifier-decided edges, and a vetoed edge — settled before the gate, at no classify call — is withdrawn on the first pass whether or not you type the flag.

A **gated** run names its multiplier on the summary line (`consensus 3`) and reports every pair the passes did not all agree on, with its tally, in the same descending vote order as the creation pass's own not-agreed rows. It does not say *split*: a pass whose reply could not be read votes for nothing and still blocks a quorum, so `2 neither, 1 unreadable` is one broken reply rather than a model that changed its mind, and the remedy is the same rerun either way:

```
projy: 4 live supersedes edge(s), 0 not judged, 0 vetoed, 1 still supersedes, 0 neither, 0 causes, 0 reversed, 0 UNKNOWN, consensus 3, withdrew 1, swept 0 causes edge(s) (3 classify call(s))
  withdrew     4b1c9e2a -> f0a3d5c7  [classifier]  neither: both notes are still true
  1 pair(s) not agreed: the 3 classification passes did not all agree, so every edge of these pairs stands exactly as it was — re-run to ask again (fresh passes may agree); raising --consensus makes unanimity harder, not easier
  not agreed  91ee6b04 -> 2a7c1f88  [2 neither, 1 supersedes, and the edge stands]
```

Two things a gated repair does differently from a gated creation pass:

- **A pair needs all N answers before it moves**, which is the same rule as a split and not a second one: a pair the passes did not all answer is short of a quorum, so it is unjudged with its edge **live** and the next pass asks it again. What that adds to [#808](https://github.com/wcatz/ghost/issues/808)'s partial repair is that a chunk which answered on **every** pass is still applied even when a later chunk dies — so the pairs the failed call carried stand, and the ones that reached N answers do not wait for the rerun.
- **A split is never half a withdrawal.** A pair live in **both** directions is judged once, so a split leaves both edges standing and reports the cycle as `not agreed` rather than withdrawing one of them on a hunch — half a cycle is a live edge nothing judged, which is the state the cycle report is about.

`auto_supersede: true` runs the automatic phase through this gate by default, with the pass count from `reflection.supersede_consensus` (default 3, read only when `auto_supersede` is true). `auto_supersede` itself remains **off by default**.

**The automatic phase's wall time scales with N and its deadline does not.** `lifecycle_timeout_minutes` still bounds the whole supersede phase, unchanged, and it is a hang detector rather than a work budget — so enabling the gate at 3 multiplies the work against the same 60 minutes, and on a large project you raise the bound or set the count to 2. A deadline that expires under `--apply` can land `SIGTERM` inside the apply block, whose per-pair writes are separate transactions, so the phase ends with a **partial write**, **no report at all** and a `lifecycle-last-failure` marker the next session-start turns into an alert. Nothing is corrupted and a re-run converges; the point is that there is no partial report to read, which is the reason to raise the bound rather than to rely on the retry. `ghost supersede <project> --apply --consensus N` run by hand has no such bound and prints its report as it finishes.





A pair that already carried a live `supersedes` link is a **reclassification**, and a verdict other than `supersedes` on it denies that link — which the ordinary pass **reports and refuses to remove**. It is reported per edge, in the same shape `--reassess` reports its withdrawals:

```
projy: 3 candidate pairs in 1 classify call(s), 0 cached, 1 supersedes, 1 causes, 1 reclassified, linked
  1 pair(s) withheld: a live supersedes edge this pass would withdraw on a denying verdict is REPORTED and left in the graph — measured over a real store, 6 of 11 such withdrawals were wrong (a newer note retiring one claim of an older note whose other claims still held), so the edge is still live and still demoting its target; --apply does not remove it either, and the repair is `ghost supersede projy --reassess --consensus 3 --apply` — which withdraws the edge only when all 3 passes agree, so run it without --apply first and read what it says it would withdraw
  4b1c9e2a  supersedes  f0a3d5c7
  91ee6b04  causes  4b1c9e2a
  would withdraw  7d2e8f10 -> 1c5b9a36  [neither: both notes are still true, and the edge it would have withdrawn is STILL LIVE — this pass reports a supersedes withdrawal and never makes one; `ghost supersede --reassess --consensus 3 --apply` withdraws it only when all 3 passes agree, so read its dry run first, and `--withdraw <source> <target> --apply` removes the edge you name without asking a model at all]
```

**Why an ordinary pass writes links but never withdraws one** ([#845](https://github.com/wcatz/ghost/issues/845)). Measured over a real store, of the 11 `supersedes` edges this pass removed: 4 were right, 1 unsure, and **6 were wrong**, sharing one shape — a newer note retiring **one** claim of an older note whose other claims still held. The verdict is a fair reading of the two bodies under the every-claim rule; the deletion is what was unsafe. A `supersedes` edge demotes its target in ranking and stamps `resolved_at` on it, so removing one promotes a memory that is current and un-hides one that is not — and it did all of that behind `--apply`, a flag an operator sets for *writes*.

So the ordinary pass reports the withdrawal instead of making it, **in a dry run and under `--apply` alike**, and:

- the row is `would withdraw` with a clause saying the edge is **STILL LIVE** — not `withdrew`, and not `already gone` either, which would claim a concurrent pass removed an edge that is in the graph;
- the summary carries its own `N pair(s) withheld` line, counted separately from `N reclassified`, because the first says the graph changed and the second says an edge is in it that the current rules no longer support. `reclassified` is no longer incremented for a pair whose only would-be change was the withheld withdrawal — except a `causes` verdict, which really does write the `causes` edge beside it and so really does change the pair;
- the pair is **not cached**, so the edge is re-reported on every later pass until it leaves. `skip-if-unchanged` compares the endpoints' `updated_at` against the link's `created_at`, and no withheld withdrawal moves that stamp, so silence is not what a withheld pair buys;
- and **no resolve follow-up is printed**, because there is nothing to repair: the edge is still live, so the piggyback that stamped the `resolved_at` is still holding that target down. A follow-up would un-hide a memory a live supersession is correctly hiding — and in a dry run it would also print `Re-run with --apply to withdraw these edges.`, telling you the flag is the repair when the flag is not.

Removing one is `ghost supersede <project> --reassess --consensus 3 --apply`, which re-judges the edge under the current rules and withdraws the ones that do not hold — an edge the classifier decided only where all three passes agree, a vetoed one settled before the gate — or `--withdraw <source> <target> --apply`, which removes the edge you name without asking a model. Both are dry-run by default, and `--withdraw` is unaffected by the gate because it asks no model.

**Read the `--reassess` dry run before its `--apply`, and gate it.** The measurement above is about the **verdict**, and `--reassess` acts on that same verdict — so without `--consensus` it reads the classifier **exactly once** per edge and can still delete a correct edge on a single answer. `--consensus 3` fixes that and is what every repair line here quotes: an edge the classifier decided moves only when all three passes agree (a vetoed edge is not part of the gate), and a pair they did not all agree on keeps its edge and is reported with its tally (see [the gate](#gate-the---apply-on-agreement-between-passes) for the cost, the report shape and the two ways a gated repair behaves differently). The gate stays **opt-in** so an existing script's `--reassess --apply` keeps doing exactly what it did, and an ungated run that withdrew something says so in a note — but the default is the weaker path, so name the flag yourself. `--withdraw` carries no such caveat: it removes the edge you name, on your say-so, with no model involved.

**The `causes` sweep is not withheld.** A denying verdict still removes a live `causes` edge under `--apply`, and there is no report-only counterpart for it: `--reassess` loads live `supersedes`/`llm` edges only, and `--withdraw` needs a pair whose live `causes` edge you can name but reaches it only when the pair has no `supersedes` edge (or with `--relation causes`). Leaving a `causes` edge contradicting a supersession would be a contradiction in the graph with a repair line pointing at a command that cannot see it — the same shape a refused `supersedes` cycle is refused for — and nothing ranks on a `causes` edge, so the harm the withholding buys on `supersedes` does not apply to it. A `causes` verdict on a live `supersedes` edge therefore leaves **both** relations live: the supersession is withheld and the `causes` write is not, and the row names both.

**The trade is a backwards `supersedes` edge.** A `reversed` verdict on a live edge used to be the only way such an edge left the graph — it is the shape [#641](https://github.com/wcatz/ghost/issues/641) found, a supersession pointing from the obsolete note to the current one — and it is reported now instead of removed. Nothing rewrites its direction, so an edge whose endpoints have not moved since is held quiet by `skip-if-unchanged` and the pair is not re-asked; run `ghost supersede <project> --reassess` to see whether the current rules still support it.

**The summary's two edge counts are about the mode's own fact.** Under `--apply` they count links **written**, and in a dry run they count what would be written — the same tense the line's verb already carries. So a verdict whose write the store refused is not counted in the summary of the run that refused it: that pair appears on the `N pair(s) not written` line below and on its own row, and one report does not claim an edge and take it back a line later.

The row names both ids, the verdict that denied the edge, and what the run did to it. Five markers, each a claim about the graph and only ever the one this run earned: `would withdraw` in a dry run, `withdrew` only where the write landed, `kept` where the edge the row is about survived and the run removed rows of the *other* relation instead, `already gone` where a concurrent pass had already removed it, and `not written` where the verdict was reached and the write refused. `kept` is a statement rather than a euphemism, and it exists because the row is reached whenever *any* row of the pair moved: a `supersedes` edge re-affirmed beside a `causes` cycle has its own edge still in the graph, and calling that `already gone` described an edge that never left.

A `causes` verdict says so on the same row, because it re-links the pair as well as denying the `supersedes` edge — and so does a `supersedes` verdict on a pair that was linked as `causes`, which is the same change of relation read the other way round. The two clauses on a reclassified row are **independent**, not alternatives, because one verdict can do both: a `causes` cycle answered `causes` keeps the direction it was asked about *and* drops the edge asserting the other, and a `causes` verdict on a live `supersedes` edge writes the new relation *and* withholds the withdrawal. The dropped clause is counted from what the run **moved** under `--apply` (`[+1 causes edge dropped]`) and from what it **read** in a dry run (`[+1 causes edge would be dropped]`), because a count only an applied run can reach is a count the preview does not preview — and the tense is the whole difference, since the dry run performs no deletion at all. The verb in the re-link clause follows the same reading: a changed relation is `re-linked`, an unchanged one is `re-affirmed`, and an unchanged relation *whose own edge moved* is `re-linked` too, because the edge the verdict wrote is a different edge from the one the row was about.

A dry run that would drop something says so and tells you to re-run with `--apply`; an `--apply` run that withdrew a `supersedes` edge prints **the same follow-up the two repair modes print**, scoped to the withdrawn targets' ids, because the withdrawal is only half the repair and the `resolved_at` the edge caused keeps the target out of ranked injection until that runs. A withheld withdrawal prints **no** follow-up, for the reason above, and a withheld `causes` edge prints none either: resolve's supersedes piggyback acts on `supersedes`/`llm` edges alone, so no `causes` edge ever stamped the `resolved_at` that repair clears, and naming its target would send you to clear a memory nothing is holding down. A `neither` on a pair the graph never linked withdraws nothing and is not reported as a withdrawal: no edge ever justified a resolution for it.

The unit the pass judges is the **pair**, and it is that unit because a demotion lands on the target alone: two `supersedes` edges in opposite directions demote *both* memories of one pair and neither withdraws the other. A live `supersedes` edge therefore decides which way round its pair is judged, so one pass can never carry one pair both ways round and write the cycle — and neither can two passes, because the store re-checks the pair's other direction inside the transaction that writes the edge. That is the relation whose edge IS the demotion, so the direction to judge it in is the direction it was written in, and a `reversed` answer is how the model declines a backwards claim.

A live `causes` edge gets two of those three guarantees and deliberately not the third ([#823](https://github.com/wcatz/ghost/issues/823)). **skip-if-unchanged holds it**: an edge whose endpoints have not moved since it was judged is not re-asked. And a pair a `causes` edge names is **never cache-skipped**, because a cache skip is treated as a `neither` verdict and would assert the edge is not there. Together those are the whole of the re-bill fix: before this, a `causes` edge whose direction disagreed with the timestamps was re-proposed every pass, paid a classify call for the re-ask, and answered `causes` again, so the pass wrote the *other* direction and left the pair live in both.

**A `causes` edge's direction does not decide the question, and the difference is the one that matters.** `causes` is written older→newer, so a pair whose edge runs against the timestamps is asked in the direction the **timestamps** give, and a `causes` verdict writes that direction — dropping the edge it contradicts, so the pair converges on one edge in a single pass. The first cut of this did the opposite and it was a blocker: read through the edge's own direction, a live `causes` September→January edge asks "does the January note supersede the September one", the model answers yes, and the pass writes `supersedes January→September` — an edge that **demotes the memory that is actually current** and buries it, which is [#641](https://github.com/wcatz/ghost/issues/641)'s harm produced by the pass rather than found by it. A direction that buries a memory belongs to the relation that demotes. So the two relations are asymmetric on purpose, and the `proposed the reverse` count is `supersedes`-only: a `causes` edge can no longer be what a proposal opposed, because it is never proposed against. A live `causes` edge whose direction disagrees with the timestamps is still settled, and still converges — it is just settled by the verdict instead of by the prompt.

A pair whose two `causes` edges disagree with each other is a **cycle** and is **not** refused, which is the one place the two relations behave differently and the reason is the harm. A `supersedes` cycle is refused (`refused: a supersedes link is already live in BOTH directions`), because both its edges demote one of the pair's two memories and no orientation of it can be judged into a state worth keeping. Nothing demotes on a `causes` edge, and `ghost supersede --reassess` loads live `supersedes`/`llm` edges only — so a refused `causes` cycle would be a contradiction in the graph with a repair line pointing at a command that cannot see it. Such a pair is judged once in the direction the timestamps give it — the same rule every other `causes`-only pair follows, so a cycle is not a special case of anything — and the verdict converges it: an affirming verdict writes that direction and drops the other, a denying one drops both.

The report says so in five lines, one per reason a pair was not judged or not acted on, and every count on them is per pass:

| Report line | What it means |
|---|---|
| `N pair(s) vetoed` | The older note states a standing rule the newer one never names as retired, so no harness call was spent, no link written and nothing cached. Settled for free and re-decided for free on a later pass. |
| `N pair(s) not proposed` | Both notes carry the same `updated_at` **and** the same `created_at` — a bulk import stamps a whole batch at once — so there is no chronology to order them by. No call, no link, not cached. A live **`supersedes`** link on such a pair is still re-judged, because that edge carries its own direction. A pair whose only live link is a **`causes`** one is the shape that is not, and it cannot be otherwise: the question is asked by the timestamps, and two rows sharing both of them cannot answer it. The count is per **pair**, so a pair the scan already found as a near neighbour and then declined is not counted again when its live `causes` edge reaches the reconciliation — the two halves of one pass both refuse it, and the line reads pairs. |
| `N pair(s) proposed the reverse of a live supersedes link` | The scan's timestamps ordered a pair the graph already asserts the other way round. The reverse orientation was refused and the pair keeps the link's direction; it is re-judged only if an endpoint changed since the link was last confirmed. A proposal that *agrees* with a live link is not counted on this line and buys nothing: the link already describes that pair, so it faces the same endpoint-changed test. **`supersedes` only** — a `causes` edge no longer decides the question, so it is never proposed against. Its own mismatches are settled by the verdict instead, and show up as a reclassified row. |
| `N pair(s) refused: a supersedes link is already live in BOTH directions` | A cycle a pass before #778 could write. Each of its two edges demotes the endpoint the other promotes, so the pass judges nothing, writes nothing and withdraws nothing here, and prints the command that settles it — `ghost supersede <project> --reassess --consensus 3 --apply`, with the real project name in it. |
| `N pair(s) not proposed` (stale) | An endpoint of the pair was replaced by a concurrent pass **before the classify**, so the re-read of the graph found it gone and **no classify call was spent**. It is not in the candidate count either, which is recomputed from the surviving set. The next pass proposes whatever pair the new text forms. |
| `N pair(s) not written` (stale) | The same race, but **between the classify and the write**: a verdict was reached and paid for, and then the endpoint was gone, so no edge was written. This is a distinct count from the line above it, because a report about it may claim a classify call was spent and the pre-classify one may not. |
| `N pair(s) not written` (guarded) | Two `ghost supersede --apply` passes over one project each found a pair unclaimed, scanned it in **opposite** directions — an endpoint's `updated_at` moved between the two scans — and both reached a verdict. The store re-checks the pair's other direction inside the transaction that writes the edge, so the second write is refused and the graph holds one direction rather than a cycle. **Either relation**: for `supersedes` the cycle it prevents demotes both endpoints, and for `causes` it prevents a pair asserting that each note caused the other. This run wrote nothing for those pairs, and the next pass judges them in the direction the live edge asserts — and the summary above counts only what landed, so the run's own totals and this line cannot disagree. On a `supersedes` pair, `ghost supersede <project> --reassess --consensus 3 --apply` settles it if the two passes disagree about which note is current; it loads live `supersedes` edges only, so on a `causes` pair the next ordinary pass is the whole of the repair. |

Each line says what the pass **decided**, not what it judged. The first four counts are taken before the filters that spend a call; the fifth is taken at the write, and it is the only one that can happen to a pair the classifier already answered. A pair whose live edge is unchanged is held quiet by skip-if-unchanged whatever the line above it says — and the stamp that test reads moves when a verdict re-confirms the edge — to the freshness of the text that verdict was made against, not to the moment the edge was written, so an edit made while the classifier was running still buys the next call — and so an edge costs one classifier call per **endpoint edit** and nothing at all on a pass where no endpoint moved. That is the whole difference between a converged project costing nothing per pass and costing a harness call per batch of eight over every edge in it, and it is why the ordinary pass is not a second way to withdraw an edge: verdicts on one pair are not stable run to run, so a pass that re-asked an untouched edge would drop a correct one and re-create it on the next, spending two history rows on the target each time it flipped. Since the ordinary pass reports a denied `supersedes` edge rather than removing it, the edge that can still flip that way is a `causes` one — nothing ranks on it, so the second half of the harm is gone with it.

Candidates come from the stored vectors, and a memory with no vector is proposed as no new candidate by that scan. Those vectors are normally written by the embedding worker inside `ghost mcp` — another process, on its own schedule, running only if a server is up — so a pass started right after a save would otherwise propose nothing and report `0 candidate pairs` for a pair that was in front of the operator. The pass therefore embeds the project's own unembedded memories (up to 50, and only when embedding is enabled) before it scans, and reports how many it had to write. A pass that still could not read part of the project says so beside it, counting what it did not see rather than what the embed did not manage to write — so a bound reached, a budget that ran out, an endpoint that did not answer and a vector left over from another model all read as the one honest fact they are. A pass that stops on its own budget says so and says to re-run it, because the batch continues there; the other three point at the embedding worker instead, and a pass with `embedding.enabled: false` points at nothing, since no worker is running to be behind. That count is about the **new** candidates only: an edge already in the graph is re-judged without the scan having to find it again — from the link row alone when the scan cannot see the pair at all, or from the scan's own candidate when it proposes that same pair — so a `N reclassified` printed beside the line is not bounded by it. The bound is what keeps a single pass from embedding a whole corpus: this is a pass making the corpus it is about to read searchable, not a backfill, and the rest is the embedding worker's sweep. `--reassess` and `--withdraw` read no vectors and do none of it.

`--reassess` settles a cycle when it can, and hands it back when it cannot. A pair live in **both** directions is judged once, as one pair, in the direction the timestamps give it: a `supersedes` answer names one of the two live edges as current, so that edge stands and its reverse is withdrawn; a `reversed` answer names the other one, so the other stands; `neither` and `causes` deny the replacement in either direction and **both** edges are withdrawn. The report prints a `cycle:` block for each one, naming both edges and which of them stands, in the same tense as the rows above it — `would withdraw` in a dry run, `withdrew` only where the write landed, `already gone` where a concurrent pass took the edge first. A headline count of `withdrew 0` over a pair whose two edges are both still live is the one line a repair report must not leave standing on its own.

Three outcomes decide **nothing**, and they are reported differently because your next step differs. A **missing verdict** — the classify call failed, or its reply could not be read — means the pass asked and got nothing: no edge of the pair moved, and the answer is to **re-run the pass**. For a failed call the run says so itself, in its non-zero exit and its `unjudged` rows; for a garbled reply it does not — an unreadable pair is counted in the summary's `UNKNOWN` total, leaves the run exiting 0, and the cycle block is the only line that says the next pass re-asks it. A pair whose **passes did not all agree** (only under `--consensus N`) is the third: the passes answered and named no direction, so both edges stand and the block says so on each of them. The remedy is a **re-run** — fresh passes may agree — and specifically *not* withdrawing one edge, because half a cycle is a live edge nothing judged, which is the state the cycle report exists to name. The tally is on the split line above it; a pass whose reply could not be read shows up there as `unreadable` rather than as a split, because one broken reply among three answers is a harness fault and not a model that changed its mind. A pair whose notes **share both timestamps** means there was no direction to ask about and the pass did not ask: that one a re-run cannot change, so the block prints the two `ghost supersede <project> --withdraw <source-id> <target-id> --apply` commands instead, because withdrawing one edge is the operator's own call — no model, nothing billed. An id beginning with a dash cannot be named from the CLI at all (the argument parser reads it as a flag), so for such an edge the block names the ids and points at `ghost_link_withdraw`, which parses no flags, with all three of that tool's parameters — `project_id`, `source_id` and `target_id` — since it refuses a call missing any of them.

The block's own line about the pair states the **decision**, never a write, because whether a write happened is per edge and is what the two markers above it say: `would withdraw` in a dry run, `withdrew` where the write landed, `already gone` where a concurrent pass took the edge first, and `not reached … STILL LIVE` where an earlier write failed and this one was never attempted.

A classify call that dies is **per call**, not per pass. A project's live edges are judged eight pairs to a harness call, so an 87-edge project is eleven calls, and a transport failure in the seventh used to throw the other ten away: every pair moved to `unjudged`, and the re-run paid for all eleven again. The chunks that answered are now applied like any other verdicts — those are complete, parsed, number-indexed answers, and nothing downstream needs the whole set at once, since a cycle is asked as one question and lives in one chunk — so the `unjudged` rows name only the pairs the failed call carried, and the non-zero exit still asks for the re-run. A cycle the failed call carried is reported as a **missing verdict** (the first outcome above), never as one that stood: no call answered about it, so both its edges are still live and the block says so. A reply whose verdict count does not match the pairs asked about is not a partial answer — the mapping from reply to pair is exactly what is in doubt — so nothing is applied there and every open pair is `unjudged`.

`--withdraw` is the repair for an edge the rules still accept. `--reassess` withdraws what the current rubric rejects, so a pair that is wrong for a reason no rubric can see — the newer note is not a replacement of the older one at all — keeps its edge and buries its target, because a classifier asked about it has not made a mistake by its own lights. `--withdraw` removes the edge you name, on your say-so, with no harness call and nothing billed. All three withdrawal paths are dry-run by default and a **`supersedes`** withdrawal writes the `unsupersede` history row — a `causes` one does not, and draws no resolve follow-up either, because a `causes` claim never held its target down. Only the two commands you named do it: the ordinary pass writes links and reports a denied `supersedes` edge instead of removing it (see *Reclassification* above), and under `--apply` it prints that report rather than the two things the repair modes print — the per-edge row and the resolve follow-up, which exists because a withdrawal orphans the `resolved_at` the edge stamped on its target, and a withheld withdrawal orphans nothing. The follow-up a real withdrawal prints is a **scoped** `ghost resolve <project> --reassess --only <the withdrawn edges' target ids> --apply`, with the same id list written as a `--only-file` beside it (an id holding a comma is not nameable by `--only`, which splits on commas, so it is carried by the file alone and the report says how many such ids there were; an id holding a newline is reachable through neither form, and the report says that memory stays resolved until the row is rewritten; a token-shaped stored id is withheld behind the token guard placeholder and left out of the command and the id file the same way, so it is never printed or persisted; a `#` on an `--only-file` line starts a comment when it begins the line or follows whitespace, so an annotated `<id>   # note` still works while `<id>#note` is one id — it never prints the unscoped repair, which would re-judge the whole project) — because the withdrawal is only half the repair and the `resolved_at` the edge caused keeps the target out of ranked injection until that runs. Prefer the scoped form: an unscoped repair re-judges every resolved memory in the project. The `--only-file` id list is written under the data dir's scratch (see Scratch hygiene) and is kept for two weeks so a repair run days later still finds it; after that scratch reaps it, so a file nobody ever ran does not accumulate in the root forever.

A ref is a full memory id, or an unambiguous **8-or-more-character prefix** of one, because every Ghost report abbreviates to eight characters. A full id is accepted whatever its shape — `ghost import` writes an artifact's ids verbatim, and the id column only *defaults* to hex — while the 8-character floor applies to a prefix, which names a class of ids rather than one. A prefix naming two memories is refused with the matches listed rather than guessed at. A pair with no live link in **either** relation is an error, and the message names the target's live edges. Several pairs may be given at once, and the whole request is settled before anything is written — one bad pair out of five withdraws none of them.

`--withdraw` names **either** relation. A pair whose only edge is a `causes` one is reachable without any flag, because there is no `supersedes` edge for the default to pick instead — and before that was true it had no repair at all, which matters most on the pair that the pass refuses for ever: two notes sharing both timestamps, so there is no chronology to orient them by, and their `causes` edge was written before that edge settled anything. A pair holding **both** needs `--relation`, because `supersedes` wins the default and the pair is exactly the case where guessing wrong withdraws the edge you did not mean. A refusal names the live edges of **both** relations, since the missing one is the common case for an operator holding the pair but not the relation — and a pin narrows the search rather than falling back, so `--relation causes` over a pair with only a `supersedes` edge is refused as a `causes` refusal rather than quietly withdrawing the other edge.

The report says which relation each row was, in the row and in the header, because the header's count is the number an operator quotes back:

```
projy: 2 causes edge(s) named, withdrew 2
  withdrew     a1b2c3d4 -> e5f6a7b8  [causes, source llm, strength 0.81]  January's migration notes predate the…
```

Withdrawing a `causes` edge invalidates that edge and writes **no** `unsupersede` history row, because a `causes` claim never held its target down; it also prints no resolve follow-up, for the same reason a reclassified `causes` withdrawal does not (see the reclassified-row rules above).

The edge belongs to the named project if **either** endpoint does, and `_global` belongs to every project:

- **`_global` is the shared scope.** `ghost_memory_promote` and `ghost reflect --promote-globals` move a memory into `_global` and keep its links, so a live edge is left with one endpoint in the project and one in the shared scope. The project that owns the memory the edge **buries** can name that edge and withdraw it, and `_global` can too — otherwise a promotion would silently remove the operator-facing undo for a wrong edge, and the note would be demoted and `resolved_at`-stamped with no command able to name the edge that did either. Refs resolve to `_global` from every project, which is the same rule, and a `ghost supersede _global --withdraw` resolves its refs without a project predicate at all so both endpoints of such a pair are nameable.
- **A project is not.** An edge with both endpoints in another project is that project's edge, and neither withdrawable nor discoverable from here. A source in another project is reachable in exactly one way: the target is resolved first, so the live edges already known to hold it are in scope, and a source ref that names one of them resolves. That is the whole of the widening, and it is deliberately that narrow — the extra ids come from a read you can already see, so the command cannot be used to ask what else exists in a neighbour's corpus, and an ambiguous or too-short ref is still refused rather than answered out of it. Everything else stays project-scoped, which is what keeps a ref from resolving into a project you did not name.

`SupersedePenalties` carries **no** project predicate at all, so the ranking demotes a target for *any* live edge, and every project-scoped surface sees a subset of those. Before #786 the two answers did not even overlap on a promoted edge: the ranking demoted a target on a claim no command could name, and resolve's floor had already released the resolution the demotion was still justifying. What each surface now covers, stated exactly:

| Surface | Reads | Agrees with the ranking on |
|---|---|---|
| `ghost supersede <project> --reassess`, the ordinary pass, resolve's supersedes piggyback, its floor | edges with **both** endpoints in the project or `_global` | every edge with both endpoints there |
| `--withdraw`, `ghost_link_withdraw` | edges with **either** endpoint there | every edge with either endpoint there |

The passes need **both** because they judge a pair and then write links on it, so judging an edge acts on both of its endpoints — a pass that loaded an edge whose target belonged to a third project would be writing on a graph it was not run against. A targeted withdrawal needs only **either**, because the caller has already named the memory being un-buried and its project may withdraw whatever buries it.

The one shape neither row covers is an edge with an endpoint in another project and **neither** endpoint here: the ranking counts it for you, but it is that project's pair and no pass of yours judges it. An edge whose *target* is yours is covered by the second row even when its source is not, which is what the target-first resolution order buys.

The follow-up is scoped to the project that **owns the target**, not the project the command was named with. They are the same project for an edge of your own, and different exactly for `ghost supersede _global --withdraw` over a target in a project — where `ghost resolve _global --reassess` would resolve the selector and then find nothing in its pool, and every id would come back a miss under a block promising a clear.

The withdrawal is a soft invalidation: a later pass that still judges the pair a supersession re-creates it. The MCP tool `ghost_link_withdraw` does the same thing over the tool surface.
## Retention tiers

Every memory carries a retention tier: how long it is wanted, and what may be done to it. It is set on save, and it is the only thing in Ghost that can take a memory away on its own.

| Tier | Meaning | Expiry | Exempt from |
|---|---|---|---|
| `session` | True of the current conversation — an observation that is about now. | Derived on save, 24 hours out (`memories.expires_at`). | nothing |
| `project` | The default, and what every memory written before schema v19 reads as after migration. Persists until resolved or deleted. | none | nothing |
| `persistent` | User-declared keep-forever. | none | `ghost reflect`, `ghost resolve`, `ghost supersede`, `ghost prune`, and the ranking demotions those passes cause |

The exemption is one decision asked in every place it matters. A `persistent` row is excluded from the consolidation's snapshot and its replaceable set (so a consolidation never saw its text and cannot re-emit it, and a restore has no copy to put back), from the resolve and repair candidate queries and from `resolved_at` stamping and clearing, from supersede candidate pairs — before the classify call, so the verdict is never paid for — and from the two ranking demotions a `supersedes` or near-duplicate edge causes, which is what stops a protection from being lost one pass after it was declared. A persistent row is still searchable, still injected, and still deletable by `ghost_memory_delete` or `ghost project delete`: the tier keeps a memory away from the automated passes, not from you.

A near-duplicate save **raises** the surviving row's tier and never lowers it, so a `retention: persistent` save protects the row a later consolidation would absorb rather than only the copy it just stored — and a `session`-tier restatement of somebody else's durable memory cannot schedule that memory for deletion. The save result says which row carries the protection.

A `session` row is never removed automatically. It is a candidate for `ghost prune` and nothing else.

A tier is set by a save (`ghost_memory_save`, `ghost_save_global`) and there is no update path: restating a memory with `retention: persistent` stores its own **linked copy** — a second row — and raises the existing row it was linked to as a near-duplicate, so both come out persistent and the row a later consolidation would absorb is protected. A save that finds no near-duplicate stores its own unlinked row, so restating a memory in substantially different words creates a second row rather than retiering the first.

### `ghost prune`

```bash
ghost prune                                     # report: dry run, writes nothing
ghost prune --apply                             # remove the rows it would have
ghost prune --project myproject --grace 168h --apply
```

| Flag | Meaning |
|---|---|
| `--project <name-or-id>` | Only this project. Default: every project, and the report says so. |
| `--grace <duration>` | How long past expiry an untouched row is left alone. Go duration (`168h`, `30m`); `7d` is not a unit, `0` is refused, and the default is `168h`. |
| `--apply` | Remove the rows instead of only reporting them. |

A row is a candidate only if **all** of these hold: its tier is `session`, it is not pinned, its derived expiry has passed, and nothing has touched it for the grace period. The activity a prune measures is `COALESCE(last_accessed, max(updated_at, created_at, expires_at))` — a recorded read is preferred, and nothing in Ghost records one today, so in practice the grace runs from the newest of the row's own stamps: its last write, or the expiry a fold refreshed when somebody restated the fact. An untouched session note is therefore wanted for a full `SessionTTL` after its last write and spared for another week after that, and a note somebody has just restated is not eligible at all until that fresh TTL is up. A `project` or `persistent` row is never a candidate however old it is, and neither is a pinned row — a pin is an explicit "keep this where it is", and the session promise was made for rows nobody overrode.

A store-wide prune (no `--project`) reaches `_global` too, and deliberately: `ghost_save_global` takes `retention`, so a global memory saved as `session` already carries an expiry, and sparing the project would leave that row in the store past an expiry nothing could honour. The report names every row it touches, and `--project <name-or-id>` is the way to keep the blast radius to one project. The headline renders its project scope through the project operand renderer — a token-shaped project id is withheld behind the guard placeholder, and a stored name with a line break, control or FORMAT character is escaped through `assemble.Label` — so the scope cannot break or forge a report line.

The dry run is a read-only preview built from the same query every apply batch re-runs — same predicate, scope, and order — so it cannot describe rows the apply would not have selected, and it writes nothing at all. With `--apply` the removals go out in bounded batches of 500 rows per transaction, each batch with its own `delete` tombstones in `memory_history`, so a backlog never holds the store's write lock open for the whole cleanup; a batch that fails rolls back whole and the report names the rows that actually landed. An applied report is counted and listed from the ids the batches actually removed, so a row that became eligible after the preview scan is still counted and named by id, and a preview candidate that stopped matching before its batch is named as spared instead of being counted as a removal. The tombstone is what makes `ghost history <id>` report what was lost, and with what text — while that tombstone survives. `memory_history` keeps only its newest 20000 rows and evicts the oldest first, delete tombstones included, so a prune that removes more than 20000 rows (or enough later writes) can evict the oldest tombstones it just wrote; for those ids `ghost history <id>` prints the no-record/pruned message and exits 0. The applied report and the command usage name that cap rather than promising every removed row remains in history.

**Nothing in Ghost runs this for you.** No lifecycle pass, no hook, no scheduler calls it. A prune removes memories, so it happens when a person asks for it, and the default run asks first.

Two consequences worth knowing, both the same reason: a tier is a claim about a memory's owner rather than part of its text, and most things that replay text do not carry one. `ghost export` / `ghost import` DO: every exported record names the tier it holds, and an import reads it back, but under the same rule as `source` and pin state. By default an import downgrades it to `project` — consolidatable, and never pruned — and only `--trust-provenance` restores it as stated, with a derived expiry for a `session` row because the artifact carries no `expires_at` (see [`ghost import`](#ghost-import)). A record that states no tier, such as one from an artifact written before the field existed, imports as `project`. And a memory a consolidation WRITES inherits its tier rather than inventing one: the successor takes the longest tier any row it replaces held, because a tier the model never chose is not a protection but a tier a source already carried must not be shortened. A merge of `session` rows comes out `session` with a derived expiry, a merge that consumes a `persistent` row comes out `persistent`, and only a consolidation that replaces no rows falls back to the `project` default. `ghost reflect --restore` puts back whatever tier the snapshot recorded, even over a tier a later save or fold raised. A snapshot written before the tier column (schema v26, `retention_captured = 0`) recorded none, so the row comes back at `project` — the one honest answer for a row arriving from nowhere — and the report says how many covered rows it could not put a tier back for; the change log records no tier at all either way.

## Memory operations

### `ghost memory move <memory-id>`

Moves a memory between projects while keeping its identity and the records that describe it:

```bash
ghost memory move <memory-id> --project <from> --to <to>
ghost memory move <memory-id> --project <from> --to <to> --dry-run
ghost memory move <memory-id> --project <from> --to <to> --confirm
```

| Flag | Meaning |
|---|---|
| `--project <name-or-id>` | Source project the memory belongs to (required). |
| `--to <name-or-id>` | Destination project (required). Accepts `_global` or `global` for the global project. |
| `--confirm` | Required to move a pinned or `persistent` memory. |
| `--dry-run` | Preview the move without writing any changes. |

The memory keeps its id, links, flags, evidence, provenance, full-text index and embedding. Its `memory_history` rows are reassigned to the destination project and a `move` history row is appended recording the source and destination projects; `updated_at` is not changed. The move works from a project to another project, from a project to `_global`, and from `_global` to a project.

The `move` history row records the performer as `operator` in its `agent` column, the same stamp `ghost resolve --mark` writes; a move made through the MCP tool records the calling agent instead.

The command refuses to move into the same project, refuses an unknown source or target project, and refuses to move a pinned or `persistent` memory unless `--confirm` is passed. A `--dry-run` reports the move it would make and writes nothing.

## Project operations

### `ghost project delete <name-or-id>`

Permanently removes a project and all of its child records. The command always previews the deletion first:

```bash
ghost project delete myproject
ghost project delete myproject --apply
```

The second form requires the project name to be retyped at the prompt. It is irreversible and refuses to delete `_global`.

### `ghost project merge <old> <new>`

Moves all records from the old project into the surviving project while preserving memory IDs, links, and pin state. The source project's learned context and reflection metadata do not go with its deleted row: the survivor keeps the newer reflection whole (learned context, summary, input signature and timestamp travel together), or takes the source's when it has none of its own, and keeps the larger interaction count. 

```bash
ghost project merge old-name new-name
```

Both arguments accept a project name, ID, path-prefix match, or basename match. A basename match is accepted only when exactly one candidate survives the recorded-path and repository-remote checks; an ambiguous match is rejected rather than guessed. The command refuses to merge a project into itself. That refusal fires on the STORED ids both arguments resolved to, not on the operands, and the `Merging …` line printed before the write names the same pair — so both render each id through `memory.RefusalArg` under the neutral `memory.ProjectIdentifierLabel`, the label the store's own sentences use, because a resolved id is no longer recognisably this command's operand. The self-merge refusal is byte-identical for an ordinary id — it already quoted the id with `%q`, and `RefusalArg` returns exactly `%q` for a value the token guard does not recognise — while the `Merging …` line, which printed each id bare, now quotes it; an id an artifact wrote verbatim under the bound-free import predicate, or one over 256 bytes, is in both places withheld behind a placeholder naming the field and the format rather than written to the terminal or the log. The package's structural guard keys on a format that names a project as well as on `was given twice`, so the next raw `%q` of a project id fails a test rather than reaching a reader.

The source project's recorded checkout and repository do not survive it: the survivor keeps its own, and the source row is deleted. A merge is therefore how two records of one project become one, not how two checkouts are joined — `ghost project bind` is what records a checkout, and a project that already records a repository refuses to take on another. Joining a checkout to a project that was refusing it is a merge *and then* a bind, in that order, and the bind is refused until the merge has deleted the project that recorded the directory.

### `ghost project bind <project-id> <checkout-directory>`

Gives a project a recorded checkout, so a session in that directory resolves it:

```bash
ghost project bind infrastructure /home/wayne/git/infrastructure
```

The first argument is an existing project **id** — not a name or a path. A project that records no usable location cannot be resolved from a directory, so it gets no session-start context and no Stop-hook lifecycle work; this is the command that repairs that, and `ghost mcp status` lists every project that needs it. Pass `-h` or `--help` for this section.

It is also the repair for a checkout that has moved or been deleted, which `ghost mcp status` does *not* report: the status notice tests the recorded path's shape, not whether the directory still exists, so a moved checkout needs this command with its new path.

The directory is made absolute and cleaned, must exist and be a directory, and is stored as its **physical** path — symlinks resolved, because that is the directory a session reports. Ghost also records the checkout's Git remote when the project records none, so a second worktree of the same repository resolves to the same project. That remote is read with every inherited git variable that can relocate the repository or replace the file its configuration is read from dropped from the git child — the location variables (`GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR`, `GIT_INDEX_FILE`, `GIT_CEILING_DIRECTORIES`, `GIT_OBJECT_DIRECTORY`, `GIT_ALTERNATE_OBJECT_DIRECTORIES`, `GIT_NAMESPACE`, `GIT_PREFIX`, `GIT_DISCOVERY_ACROSS_FILESYSTEM`) and the config variables (`GIT_CONFIG_PARAMETERS`, `GIT_CONFIG_COUNT` with its `GIT_CONFIG_KEY_`/`GIT_CONFIG_VALUE_` pairs, `GIT_CONFIG`, `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM`) — so a bind run from inside a git hook, or from a shell that exports one of them, records the remote of the checkout you named rather than the one the variable points at, and the config layer a hook inherits from its own `git -c` cannot supply a different `remote.origin.url` for it. A checkout that carries no origin of its own is still answered from your own global config, which is the answer git gives in your own shell. A `safe.directory` supplied through those file pointers, through `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n` or through `git -c` is no longer honoured, so set it in `$HOME/.gitconfig` or the system config; `GIT_CONFIG_NOSYSTEM` is kept, since it can only disable the system config and cannot redirect the remote. Every git child Ghost runs is built the same way.

The command refuses, writing nothing, when:

| Refusal | Reason |
|---|---|
| the project is `_global` | it holds every project's memories, not a checkout |
| the project id does not exist | bind never guesses which project was meant |
| the path is missing, is not a directory, or is the filesystem root | a path that cannot be compared against a session directory would never resolve |
| another project already records that directory | two projects on one checkout leave a session there resolving to whichever row ranked higher; the same directory reached through a symlink counts as already recorded |
| the path contains another project's checkout | a recorded path matches by prefix, so binding `~/git` while a project records `~/git/infra` would hand that project every unregistered clone beneath it |
| the path is inside another project's checkout, and that project has no remote | that project answers for every directory beneath it, clones of unrelated repositories included, so nesting a second project there entrenches an overlap only a repository identity resolves. Give the enclosing project a remote and the same bind succeeds: a session in a different repository then contradicts it, so a nested checkout — a submodule, a vendored repository — is legitimately its own project |
| the path holds a control character, a backtick or a `«»`, or a credential | a project whose recorded path is refused is left out of every export **along with every memory, task and decision under it**, under a named non-zero exit — so this is the same rule the export table states, asked here on the path about to be recorded rather than after a session has written into it. `ghost project bind` names the directory it refused, through the renderer its success report prints a path with: a line break, any other control character, a `«` and a `»` are written as escapes, and a backtick or a double quote keeps a backslash in front of it, so the name cannot end the line or open a data block; a **credential** is the one case it does not name, because that refusal already names the field and the format, and adding the path beside it would put the token back into the one answer that says Ghost never stores credential values |
| path resolution could never match the path | the path is compared the way resolution compares it, in resolved form, so a path of any length is bindable, but binding is refused when two recorded paths resolve to the same directory (a tie for the longest match) or another project's path is the longer match, so binding one would record a project no session can find |
| another project already records the detected remote | one repository is one project (git-ssh and https spellings normalize to the same remote) |
| the project already belongs to a different remote | a project keeps the remote it first recorded, so merging is the repair and rebinding is not — unless the repository itself moved, which `--remote-moved` (below) states |

`ghost project bind --remote-moved <project-id> <checkout-directory>` lifts that last refusal for a repository that itself moved — transferred to another owner, renamed, or a fork replaced by its upstream. It replaces the project's recorded remote with the one at the checkout. Every other refusal still applies, including a remote another project already records.

Binding the same project to the same directory again succeeds and changes nothing, so the command printed by `ghost mcp status` is safe to re-run. "The same directory" is compared in resolved form, the way resolution compares a recorded path: a row some earlier writer left as `/x/checkout/`, through a symlink, or through a `./` segment resolves to the same directory as the cleaned path, so a re-run leaves the row alone and prints no redirect follow-up. A stored path that no longer resolves is not the same binding — it names a directory that is gone — so it is rewritten like any other change. Every refusal above that names a project id — bind's own operand, and the other project a conflict points at — renders it through `memory.RefusalArg` (the neutral `memory.ProjectIdentifierLabel`, because the store cannot see this command's operand): a token-shaped id, or one an artifact wrote verbatim under the bound-free import predicate, is withheld behind a placeholder naming the field and the format, and an id over 256 bytes is not repeated. `ghost project merge` and `ghost project delete` name their ids the same way, including the `_global` guard's two operands.

A successful bind that records a directory is followed by one more step **on the standalone, init-managed Claude Code integration**: run `ghost mcp init` to write that checkout's memory redirect. The installer only writes redirects for projects with an absolute path, and `ghost mcp status` counts every project that has one — looking under the path currently recorded — so until init runs again the redirect check reports the repair as incomplete. That includes **re-pointing** a project at a moved checkout: the redirect on disk is under the old directory, so status goes red exactly as it does after a first bind. A re-run that resolves to the same directory again changes nothing and needs no step. This applies to neither of the other setups: the ghost Claude Code plugin manages its own wiring (its `mcp init` returns early writing nothing, and `mcp status` returns before the redirect check), and the opencode, codex and goose installers have no redirect at all.

One case needs action before init will write anything: `writeRedirects` decides by file content, not by who wrote the file. It skips a `MEMORY.md` that is byte-identical to the current redirect, leaves alone anything else that is not an unedited old-format Ghost redirect (including a redirect the user has edited), and rewrites a redirect only when it matches an old generated template exactly — so a checkout whose own `MEMORY.md` still holds an unedited old Ghost redirect can be replaced, while one that merely mentions Ghost or has been edited is left alone. Merge or remove such a file first. `mcp status` counts a skipped project as not redirected and prints the same line as any other failure, so the bind output states the condition init uses rather than promising a redirect that will not appear. The bind output names the installation the step belongs to as well. The directory it writes under is named by Claude Code's own project-path encoding — every character outside `[a-zA-Z0-9]` folds to `-`, and a checkout path longer than 200 UTF-16 units is truncated and suffixed with a base-36 hash of the full path — so the redirect lands where Claude Code actually reads it, including for a checkout under a dot-directory or one with a space, underscore or non-ASCII character in its name.

## Obsidian

### `ghost obsidian export`

Writes a one-way Markdown vault:

```bash
ghost obsidian export
ghost obsidian export --out ~/Documents/GhostVault
ghost obsidian export --project myproject --out ~/Documents/GhostVault
```

| Flag | Meaning |
|---|---|
| `--out <path>` | Vault directory. Defaults to `obsidian.vault_dir` or `~/Documents/GhostVault`. An EMPTY value is refused (`--out requires a value`, exit 1) rather than read as the default: `--out=` is a script with an unset variable, and the way to the default is to leave the flag off. Giving `--out` **twice** is refused too, naming both values (`--out was given twice ("A" and "B")`, exit 1) rather than mirroring into the last one. |
| `--project <name>` | Mirror one project plus global records, matched by id or name **exactly**, under the same rule as `ghost export --project`. An exact id is matched **first** and selects exactly one project, even when another project's name is the same string. A name that **more than one** project carries is refused, naming every id it matched, because a project's name is not unique and mirroring all of them would mix projects the caller never named into one vault run. A filter that matches nothing is an error. Either refusal happens before the vault is touched: the directory is not created, marked or written. |

Memory notes include `valid_from`, `valid_until`, `verified_at` and `resolved` in frontmatter when those values are set. A memory whose `valid_until` has passed is rendered in place with `expired: true` in frontmatter and a `> [!warning] Expired <date>` banner after the mirror notice. A memory with `resolved_at` set is rendered with `resolved: <date>` in frontmatter and a `> [!note] Resolved <date>` banner after the mirror notice. The vault shows these states and Dataview can filter on `expired` or `resolved`. Unchanged rows are re-exported byte-identically, and `ghost obsidian sync` also re-exports when the next retirement time is reached with no database change.

A list that reaches the per-project limit is logged as a truncation warning (`obsidian export: list truncated at limit`) naming the kind (`memories`, `decisions` or `tasks`); when pruning would need the rows the limit cut, the folder's prune is skipped instead. Every stored id those warnings and the `load memories for`, `links for`, `decisions for` and `tasks for` failures name renders through the token guard (`memory.RefusalArg`): an ordinary id reads quoted, while a token-shaped or over-256-byte stored id — an older store, a restored snapshot or a hand edit can hold one, because `ghost import` now refuses a token-shaped record id through `memory.CheckImportedID` — is withheld behind a placeholder naming the field and the format found or the length, so the log file never carries it raw.

### `ghost obsidian sync`

Keeps the vault current by polling the database:

```bash
ghost obsidian sync --interval 30s
```

| Flag | Meaning |
|---|---|
| `--out <path>` | Vault directory. An EMPTY value is refused, as for `export`, and so is a repeated `--out` (`--out was given twice ("A" and "B")`, exit 1). |
| `--project <name>` | Mirror one project plus global records, matched as for `export`: an exact id first, and a name more than one project carries is refused. A refused filter fails every pass (logged, retried on the next tick) and never writes the vault. |
| `--interval <duration>` | Positive Go duration; defaults to `obsidian.interval` or `30s`. An EMPTY value is refused (`--interval requires a value`, exit 1) rather than read as the default: `--interval=` is a script with an unset variable, and the way to the default is to leave the flag off. A repeated `--interval` is refused, naming both values (`--interval was given twice ("5m" and "9m")`, exit 1) rather than polling on the last one: the cadence in effect would not be the one the command line spelled twice, and the run says nothing about which it chose. |

The sync opens the database read-only and is safe alongside a live MCP server. Press `Ctrl-C` to stop it.

## Backup, export and import

The memory database is a plain SQLite file, and these three commands are the supported way to move it around. `backup` and `export` answer different questions — a **backup** is a restorable copy of the database; an **export** is an inspectable artifact you can read, edit and diff — and neither is built on the other.

### `ghost backup`

Writes a consistent snapshot of the live database, safe to run while the MCP server is using it:

```bash
ghost backup
ghost backup --out ~/backups/ghost.db.snapshot
```

| Flag | Meaning |
|---|---|
| `--out <path>` | Where to write the snapshot. Defaults to a timestamped file beside the database in the data directory. The path must not already exist. An EMPTY value is refused rather than read as the default — `--out=` is a script with an unset variable, and the way to the default is to leave the flag off. Giving `--out` **twice** is refused too, naming both values (`--out was given twice ("a.db" and "b.db")`, exit 1) rather than writing to the last one: the snapshot would land at a name the command line named twice and the run would still exit 0. |

The snapshot is taken with SQLite's `VACUUM INTO`, which reads one consistent snapshot of a live WAL database. Copying the file by hand cannot: copying `ghost.db` without its `-wal` loses whatever the write-ahead log held, and copying both while a write lands can capture a torn state. The write lock is held for the length of the vacuum and no longer.

The command prints the path, the file size, and the row count of each table it counted, so a restore can be checked against what the file actually contains:

```text
backed up ~/.local/share/ghost/ghost.db.backup-20260926T153207Z (204800 bytes)
  manifest:     ~/.local/share/ghost/ghost.db.backup-20260926T153207Z.manifest.json
  projects:     1
  memories:     4
  memory_links: 1
  tasks:        1
  decisions:    1
```

The file is created at `0600` **before** a byte of the snapshot is written to it, and the path is claimed with `O_EXCL`. Two things follow, both of which matter for an `--out` outside the `0700` data directory:

- **No window.** `VACUUM INTO` names no mode for the file it creates, so a copy it creates lands at SQLite's default minus the umask — `0644` under a permissive umask. Creating the file first means a full copy of the memory database is never group- or world-readable, not even briefly. SQLite accepts an existing *empty* file as a `VACUUM INTO` destination and keeps its mode; it refuses a non-empty one, which is what makes the emptiness the reservation guarantees into the thing SQLite checks.
- **No overwrite, and no symlink.** `O_EXCL` is the atomic claim, so there is no gap between "I looked and it was absent" and "I created it" for another writer or a symlink swap to slip into, and a dangling symlink at the destination is refused rather than written *through* to whatever it points at.

A vacuum that fails removes its own reservation, so a retry is not blocked by an empty leftover this run created. A failure after the vacuum — the copy could not be counted — removes the reservation if it is still empty, and otherwise leaves the copy in place and names its path in the error, so a failed run never leaves a full copy of the memory database behind that nothing names.

`--out` is always a filename. SQLite would read a destination beginning with `file:` as a URI (`file:snap.db` names `./snap.db`) and `:memory:` as an in-memory database, so the vacuum is handed a percent-encoded `file:` URI for the absolute path instead, and the copy lands in exactly the file that was reserved: `--out file:snap.db` writes `./file:snap.db`, and `--out :memory:` writes `./:memory:`.

To restore: run [`ghost backup verify`](#ghost-backup-verify) on the copy first, then stop Ghost, remove `ghost.db`, `ghost.db-wal` and `ghost.db-shm` from the data directory, move the snapshot in as `ghost.db`, and start Ghost again. Ghost migrates the restored file on the next open, taking a pre-migration copy first.

#### The sidecar manifest

Every backup also writes `<snapshot>.manifest.json` beside the snapshot, and the report names it:

```json
{
  "manifest_version": 1,
  "schema_version": 33,
  "created_at": "2026-09-26T15:32:07Z",
  "database": "ghost.db.backup-20260926T153207Z",
  "bytes": 204800,
  "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
  "counts": {
    "projects": 1,
    "memories": 4,
    "memory_links": 1,
    "tasks": 1,
    "decisions": 1
  }
}
```

`manifest_version` is the shape of this document and moves only when a field changes meaning; `schema_version` is the database schema the snapshot was written at, and is what a restore is checked against. `counts` are the same five numbers the report printed, counted from the snapshot, so the two can never disagree about what a backup holds.

`bytes` and `sha256` are the point of the file. A copy that opens is not much of a promise — SQLite will open a file whose header was never finalised, and every row count will read correctly out of one. The hash is the only thing that notices a change to bytes the database does not read, which is why it is recorded at backup time rather than computed on demand.

The manifest is at `0600` before a byte of it is written, like the snapshot: it is a full description of the memory database, and a description is not something to leave at the width a create-then-chmod would pass through. The mode is set with an explicit `chmod` as well as through the open, because the open mode applies only to a file being *created* — and a manifest is replaced rather than refused, so the replacing path is the one where it would otherwise keep whatever width something else gave it. The path is classified with an `Lstat` before the create, which the snapshot beside it also does, and enforced with `O_NOFOLLOW` on the open. Both, because replacing means no `O_EXCL`: the snapshot gets atomicity for free — `O_EXCL` is the claim, so its `Lstat` and its create are one step — whereas a link planted in the window between this `Lstat` and this open would otherwise be written *through*, and its target truncated, overwritten and narrowed. On Windows there is no `O_NOFOLLOW` to enforce it and the `Lstat` is the whole of the defence, so that window is not closed there; creating a symlink on Windows needs a privilege it does not have on unix, which is a reason the exposure is smaller and not a fix.

Unlike the snapshot, the manifest *is* replaced rather than refused. It is derived from the snapshot beside it, so a manifest found at that path belongs to an earlier backup of a file that has since been deleted. Nothing is lost: the snapshot it described is gone, and it is the snapshot, not its manifest, that a backup is.

A **pre-migration** copy — the `<db>.pre-migrate-<unix>` file an upgrade takes before touching the schema — is written with **no** manifest. `ghost backup verify` still checks one, and says so; see below.

### `ghost backup verify`

Checks a backup before you restore it, and exits non-zero if the file cannot be vouched for:

```bash
ghost backup verify ~/.local/share/ghost/ghost.db.backup-20260926T153207Z
```

It reads the file it is given and the manifest beside it, and it does **not** open the database in your data directory — so running it can neither migrate that store nor seed its builtin rows. That is the property that matters, and it is the one that is true: the moment a user reaches for this command is the moment they are least sure what state their own store is in, and a check that quietly changed it would be the worst possible answer. It is equally safe against a copy on another machine and against a copy of a store this binary has never seen.

The narrower wording is deliberate. SQLite builds the WAL index of a database that is already in WAL mode, so a hand copy of a live `ghost.db` can acquire a `-wal` and a `-shm` beside it during a verify. They are empty — a read-only connection writes nothing to them — and Ghost's read-only constructor cannot be narrowed to stop it without breaking every other reader in the tree.

Four checks, all reported, in the order they run:

| Check | What it answers | What only it can see |
|---|---|---|
| `sha256` | Is this byte-for-byte the file the manifest describes? | Anything at all in bytes the database does not read: a flipped header field. |
| `integrity check` | Is the file a database SQLite considers structurally sound? | A torn or half-written page. SQLite's answer is printed as it stands — every finding it names, not just the first, and how many were left out of a capped report. |
| `schema version` | Will this build open this file? | Whether the file is from a newer Ghost (a downgrade to restore — refused, upgrade first) or an older one (restorable; the next open migrates it). |
| `row counts` | Does the file hold what the manifest says it holds? | A snapshot that lost rows, which a successful open and a matching hash between them would not. |

`sha256` runs first because it is the only check that needs nothing but the path. A truncated copy, a file appended to, and a file that is not a database at all are all cases where the digest is the most informative thing that can be said — and a truncated file has no schema to read, so the other three checks cannot run at all. The size is compared before the digest, so a copy that is short is named as the size change it plainly is rather than as a 64-character hash to diff by hand.

Every check that can run does run, and one that cannot reports as `skipped` rather than being dropped. A run that stopped at the first failure would answer "this is not a backup" to a file whose only problem is a manifest it cannot read — a different claim, and the wrong one to hand someone deciding whether to keep looking. A run that could not finish at all still prints the findings it did reach, and says `not checked` in place of a row count nobody read: "no rows" would be a claim about the file, and this report must never make one it did not check. A copy whose schema version and rows cannot be read at all — one cut short mid-write — still prints all four rows: the two that ran carry their verdicts, and the two that could not are marked `skipped` with the read that failed named, rather than silently missing from the table.

The first line is the verdict, and there are three of them:

| Verdict | Meaning |
|---|---|
| `verified` | Every check ran and every one passed. |
| `checked` | Nothing failed, but something did not run. |
| `refusing` | A check failed, or the file could not be checked at all. Exits non-zero. |

```text
verified ~/.local/share/ghost/ghost.db.backup-20260926T153207Z: 204800 bytes, 1 project, 4 memories, 1 link, 1 task and 1 decision
  sha256           ok       matches the manifest's sha256 9f86d081884c…
  integrity check  ok       SQLite reports the file is structurally sound
  schema version   ok       the file is at schema v33, this Ghost reads v33
  row counts       ok       the file holds the 1 project, 4 memories, 1 link, 1 task and 1 decision the manifest records
```

A file with **no manifest** beside it is not refused, and does not get the word `verified` either. A pre-migration copy — taken by an upgrade before it touched the schema — is written without one, and it is exactly the copy a user wants to check after a bad upgrade. It is reported as `checked`, with the two manifest-derived checks marked `skipped`:

```text
checked ~/.local/share/ghost/ghost.db.pre-migrate-1758800000: 204800 bytes, 1 project, 4 memories, 1 link, 1 task and 1 decision
  sha256           skipped  no manifest to compare against
  integrity check  ok       SQLite reports the file is structurally sound
  schema version   ok       the file is at schema v32 and this Ghost reads v33 — it is restorable, and the next open migrates it
  row counts       skipped  no manifest to compare against; the file holds 1 project, 4 memories, 1 link, 1 task and 1 decision
  (no manifest at ~/.local/share/ghost/ghost.db.pre-migrate-1758800000.manifest.json, so the hash and the recorded counts were not checked)
```

Both outputs above show the format and the column widths the command prints; the schema numbers are the ones of the build that wrote this page, and a build reads its own.

Note the `schema version` line: a pre-migration copy is **always** at a lower version than the build that wrote it, because that is what "before the migration" means. So this case is not an accident of the example, and it is why an older file passes. `OpenDB` refuses a file from a newer Ghost outright, so that direction is a real failure and the message says to upgrade; an older file is what every restore of a pre-migration copy produces, and the next ordinary open migrates it.

A manifest that is *present but unreadable* **is** a refusal, and the report says so in those words rather than calling it absent — that is damage, not a missing optional file, and treating it as absent would send the reader looking for a file that is sitting right there. A symlink whose target is gone is the case that makes the two look alike: `Lstat` finds the sidecar while the read reports the same `ENOENT` a genuinely absent manifest does, so absence is decided by the `Lstat` and never by the read's error. A manifest symlink is **followed**, and its target must be a regular file: the resolved target is `stat`ed before it is opened, and a FIFO, device, socket or directory (reached directly or through a link) is refused with the same present-but-unreadable report without being opened, because opening a FIFO blocks until a writer appears and would hang `ghost backup verify`. The report also never states a size or a row count it did not measure: a run that stopped early says `not checked` rather than `0 bytes` or `no rows`, because the zero value of a size is a 0-byte file and the zero value of a row count is an empty database. A manifest whose `sha256` is not exactly 64 lowercase hex digits is unreadable in the same sense, and the refusal shows the value quoted with any control byte escaped, so a crafted sidecar cannot move the cursor or start a line that rewrites the verdict on screen. The backup path itself gets the same rule: it is `stat`ed first, a symlink is followed, and anything that is not a regular file (a FIFO, device, socket or directory, reached directly or through a link) is refused as `refusing` with exit 1 and a sentence that names the file type, before anything opens it. The path is the one thing the hash reads whole, so a FIFO there would otherwise block until a writer appears. Nothing was measured, so the headline says `not checked` and no check rows are printed.

Verify **before** restoring, not after: it is the difference between restoring a copy and finding out afterwards that it was never the copy you thought. The restore procedure itself is above, under [`ghost backup`](#ghost-backup).


### `ghost export`

Writes memories, tasks, decisions and projects as JSON Lines:

```bash
ghost export
ghost export --project myproject --out ~/backups/myproject.jsonl
ghost export --out - | head -3
```

| Flag | Meaning |
|---|---|
| `--project <name>` | Export one project, matched by name or id **exactly**. No path-prefix or basename fallback: a filter is a choice about what to copy, and one that resolved like project resolution could select a different project on another machine than the one named here. A filter that matches nothing is an error. A filter that matches **more than one** project is refused too, naming every id it matched: a project's name is not unique (only `path` and `repo_remote` carry unique indexes), so exporting all of them would silently capture a project the caller never named into an artifact handed to someone else. An exact id is matched **first** and always selects exactly one project, even when another project's name is the same string. Default: every project. An EMPTY value is refused rather than read as the default — `--project=` is an unset variable, and the way to export everything is to leave the flag off. |
| `--out <path>` | Where to write it. Defaults to a timestamped `.jsonl` beside the database. `-` writes to standard output, with the summary on stderr so the stream stays pipeable. An EMPTY value is refused rather than read as the default: `--out=` is a script with an unset variable, and the way to the default is to leave the flag off. Giving `--out` **twice** is refused, naming both values (`--out was given twice ("a.jsonl" and "b.jsonl")`, exit 1) rather than writing to the last one: an export is a file handed to someone else, so a destination the reader did not mean is a copy under the wrong name. |

The file is JSON Lines: one self-describing object per line, opened by a header line carrying the schema version.

```json
{"type":"header","schema_version":3,"features":["links","retention"]}
{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one","repo_remote":"github.com/wcatz/one","created_at":"…","updated_at":"…"}}
{"type":"memory","memory":{"id":"…","project_id":"p1","category":"gotcha","content":"…","importance":0.5,"source":"manual","pinned":false,"created_at":"…","scope":{"environment":"production"}}}
{"type":"link","link":{"source_id":"…","target_id":"…","relation":"supersedes","strength":0.95,"source":"llm","created_at":"…"}}
{"type":"task","task":{"id":"…","project_id":"p1","title":"…","status":"pending","priority":2}}
{"type":"decision","decision":{"id":"…","project_id":"p1","title":"…","decision":"…","rationale":"…","status":"active"}}
```

A memory record carries every column of the row that describes the memory: category, importance, access count, pin state, source, tags, the retention tier, created/updated timestamps, `resolved_at`, the validity triple (`valid_from`, `valid_until`, `verified_at`), the provenance fields (`agent`, `session_id`, `source_ref`, `confidence`) and `scope`. Since artifact schema v2 it also carries `evidence`, the list of `memory_provenance` records backing that memory — every agent that reported it and what each said. A restore that kept the row and dropped the evidence would report "supported by 0 observations" about a fact two agents had already reported, which is the one thing that table exists to prevent. A project record carries its id, path, name, repository remote and timestamps.

A **link** record carries one edge of the memory graph: the memory that makes the claim, the memory it is about, the relation, the strength of the judgement, the writer that made it (`llm` for the supersede pass, `auto` for the linker, `manual` for a person) and the stamp of the judgement. Only the edges nothing recomputes travel — the `supersedes` and `causes` edges the supersede pass writes, each one a classifier's judgement about a pair of memories. An edge travels only when **both** its endpoints are memories the artifact carries; one whose endpoint is missing is left out, and the export counts what it left out. The `related` edges the linking worker writes are derived from the cosine similarity of two vectors and are rebuilt after an import, so they are not in the artifact.

`retention` is the one of those that a file could otherwise use to cheat with: `persistent` is the one tier no lifecycle pass may take back, and `session` schedules the row for deletion. So an import **downgrades** it to `project` by default, exactly as it downgrades `source` and `pinned`, and restores it as stated only under `--trust-provenance`. A record that states no tier at all — every artifact written before the field existed — imports as `project`, which is the column's own default and the direction that changes nothing.

The header's `schema_version` is the *artifact* format version, not the database schema version: an artifact is a file that outlives the Ghost that wrote it, and its meaning is the shape of its records. A build reads a range rather than one version, and refuses a file outside it — a newer one is records whose fields it cannot interpret, and an older one would be a file written under rules that no longer hold. The header also declares the features a file relies on, and the `links` feature is what the edges cost an older build: a Ghost that does not understand `links` refuses every artifact this build writes — one with no edges in it included — rather than reading it as a store whose demotions are missing. The format's `schema_version` is 3: it was bumped once because the feature list arrived after the `links` and `retention` fields it protects, so the one check every released build performs is what refuses a new artifact on those builds. Later must-understand additions use the feature list instead of another bump.

A file export is **atomic**: the artifact is written to a temporary `.ghost-export-*.tmp` file (mode `0600`) in the destination directory, flushed and synced, and only then given the name asked for. A failure, or a kill mid-write, leaves nothing at that name, because the format has no trailer and a file cut on a record boundary would otherwise import cleanly while missing records. An existing file at the destination is still refused, never replaced. On a filesystem without hard links the final step claims the name exclusively and copies the file in instead, which still refuses an existing file but is not atomic. A killed run can leave its temporary file behind; it is safe to delete. `--out -` is unchanged.

Two exports of an unchanged database are **byte-identical**: projects come first, then memories, links, tasks and decisions, each in id order, and the header carries no timestamp. An artifact can therefore be diffed against the previous one, and a diff shows only what changed in the store.

These things are deliberately **not** exported:

| Excluded | Why |
|---|---|
| `memory_embeddings` | The vector is derived from the content by a local model, not stored knowledge. The embedding worker rebuilds it for every imported memory. |
| The **derived** edges of `memory_links` — the `related` ones the linking worker writes and the `duplicate` ones a near-duplicate fold writes | They are derived from the content and the vectors, and a worker rebuilds them after an import. The `supersedes` and `causes` edges are NOT derived — each one is a classifier's judgement about a pair of memories, and nothing recomputes it — so they **are** exported, and an artifact that dropped them would restore a store in which a memory a `supersedes` edge had demoted was no longer demoted. |
| `resolve_kept_hash` | A cache of the resolve classifier's verdicts, keyed by `resolve.KeepStamp` — the content hash plus the flag count if one applied. Ghost recomputes it. |
| `memory_history` | The append-only change log of how a memory reached its current state. It is not a derived value, so nothing rebuilds it: an imported memory gets exactly one `import` version, and `ghost history` on a restored memory shows only that row. Carrying the versions would be a format change of its own, and `ghost backup` is the full-fidelity copy that keeps them. |
| `memory_flags` | An agent's own `wrong` or `stale` claim about a memory — append-only and attributed, with the reason that agent gave. Nothing recomputes it either, so a restored memory carries no flags; `ghost backup` is the copy that keeps them. |
| Ghost's own `_global` `builtin` seeds | The shipped rules this Ghost carries, identified by the sentence they carry rather than by their `source` or their id. Each is written under a per-install random id, so your copy and the destination's could never be recognised as the same row and the import would add a second one beside it — and nothing would ever remove it. The destination writes them itself, by content, on every open, so the restored store ends up with one copy, written by Ghost. A memory of your own filed under `_global` — even one whose `source` is `builtin`, which `ghost import --trust-provenance` stores verbatim — is **not** one of these: it is the only copy of itself, and it exports. |

That last row is why an export's memory count can be one lower than the row count `ghost backup` prints for the same store: the seed is in the database copy and deliberately not in the artifact.

**An edge whose endpoint the artifact does not carry is left out, and counted.** An edge joins two memories, and it travels only when the artifact holds both of them — the endpoints are ordinary memories the file already carries, so there is no foreign key to fail and no relationship to fabricate. An edge that reaches out of the export's scope — one endpoint in a project the export did not cover, or a memory the exporter had to leave out — is not carried, and the demotion it caused is lost with it. The count says so, because nothing else in the report would:

```
exported 1 project, 2 memories to backups/one.jsonl
  1 link left out: an endpoint of the edge is not a memory this artifact carries, so the edge did not travel
```

That is a **count**, not a refusal: the export is complete for the scope it covered, and it exits zero. The rows the importer would refuse are a different thing — those are named one by one and the command exits non-zero, below.

**A record `ghost import` would refuse is left out and named.** The exporter applies the **importer's own** refusal predicates — the same four functions `ImportProject`, `ImportMemory`, `ImportTask` and `ImportDecision` call, and not a second copy of the rules — because a store can already hold a record this build refuses to import: written by a pre-`#791` import, reinstated by `ghost reflect --restore`, seeded by another tool, or edited by hand. Exporting one produced an artifact its own importer then rejected record by record, so the backup was not a backup and nothing said so until you needed it. Such a record is **left out** and reported on stderr, one `!` line each, with the id rendered so it cannot forge a line of its own:

```
exported 1 project, 1 memory to backups/one.jsonl — 1 record left out, see below
  ! left out: memory m-empty — ghost import refuses it: content is required
  Ghost cannot re-key a row: memory_links, the recorded history and every `ghost history` read are attached to the id this store holds, so the row was left as it is and left out of the artifact.
```

The reason on each `!` line is the **importer's own sentence**, verbatim — not a second description of the rule, because a second description is a second thing to keep in step with the first, and that is what made `ghost export` and `ghost import` disagree in the first place. The `!` line's own reason is also the only sentence about the record: the advice beneath it is per-batch and names commands, never records.

The file is **kept** and the command **exits non-zero**, the same convention the importer uses for a rejected record: what it wrote is a valid artifact, it is just not the whole store, and a partial export reported as a success is the failure mode worth spending an exit code on. So a `ghost export && …` backup script notices.

What is refused is everything the importer refuses, which is the whole of it:

| Refused | Why |
|---|---|
| An id carrying a control character, whitespace, a backtick or a `«»`, or over 128 bytes, or shaped like a credential | A record id is a primary key and is printed **outside** the `«...»` data delimiters, so one of those forges a line of its own, and a token-shaped id is replayed whole on every assembled line. A **project's** id, name and path are held to the same characters *except* whitespace **and except any length**, because a project id is routinely a filesystem path and a deep checkout is a long one. |
| An empty `name` or `path` on a project, an empty `project_id`, `content`, `title`, `decision` or `rationale` | A required field the importer will not write. A project with an empty name is the worst case, because a project step that fails takes its records with it. |
| An unknown `category` or `source` on a memory, an unknown `status` on a task or decision, a `priority` outside 0–4 | A value outside the schema's own set, which the importer refuses by name rather than letting a statement fail. |
| A credential-shaped value in any guarded field, including a record's `id` | **By design** — Ghost never stores a credential. See below. |
| A memory `scope` with more than 16 keys, a key over 64 bytes, a value over 128 bytes, a blank or whitespace-only key or value, a NUL byte, invalid UTF-8, a control character, an invisible Unicode FORMAT character (category Cf — a zero-width space, a soft hyphen), or a line separator (U+2028, U+2029, U+0085) | The write paths refuse it, so only a row stored before this rule can hold one; such a row is left as it is and is now skipped by export, named in the `!` report, until it is deleted and re-saved with a scope that carries none. The report names the bound or character class that is broken and, for a value, the key it sits under (withheld when the key is token-shaped, in both bound and character-class refusals). For bound refusals the repair is to delete the row and re-save it with a shorter scope; for character-class refusals the repair is to delete the row and re-save it with a scope containing no blank, NUL, control, FORMAT or line-separator characters. In neither case is the fix to re-save under another id — that is not what is wrong with it. |
| An over-long `source_ref` or `agent`, an unknown evidence `kind` | Refused rather than clamped: a truncated path is a different path, and an id is a different row. |
| A memory `valid_from`, `valid_until` or `verified_at` no accepted form reads, a window whose `valid_until` is not after its `valid_from`, a `confidence` outside 0 to 1 | The save tool refuses each of them, with the same sentence. Every reader treats an unreadable stamp as no claim at all, so a row carrying one is served as current whatever it says. Only a row an older import, a snapshot restore or a hand edit wrote can hold one. The id is fine, so the report gives no re-key advice: it says to replace the value in place with `ghost_memory_update` and re-export, and, because the tool can replace a stamp but not remove one, to delete the row with `ghost_memory_delete` and re-save it to clear a stamp. A repaired row may be named again if its evidence records hold a stale copy of the same claim — the evidence row is not updated by ghost_memory_update, so the supported route is the same delete-and-save-again the evidence advice names, with its stated cost. |
| An **evidence record's** `observed_at` or `verified_at` no accepted form reads, a `confidence` outside 0 to 1 | The save tool refuses each of them, with the same sentence, because an evidence record's stamp is a moment exactly as a memory's own is — and the support summary COUNTS it: a record carrying a verification stamp counts as a verification whatever its kind, so an unreadable stamp would report a memory as supported by verified observations. The report names the record's position (`evidence[0].verified_at`), and quotes the value the way the save tool does, withholding it only when it is token-shaped or over-long. No tool edits an evidence row, so there is no in-place repair to name: the repair is to delete the row with `ghost_memory_delete` and re-save it, which loses its links, history and evidence, and then re-export. |
| Any record whose **project** is left out of the artifact | The importer resolves each record's project against the artifact, so a memory under an absent project would be rejected as project-not-found. **A project's records go with it.** The child's own bytes were never judged and its id is fine, so the report advises it as a consequence of its project — fix the project and re-export — and gives it none of the re-key or delete advice below: deleting it would drop the only copy and leave the project as broken as before. |
| A memory's or a decision's **`tags`** carrying a control character, an invisible FORMAT character (Unicode category Cf), a backtick or a `«»` | **Never.** A tag is a LABEL on an otherwise exportable row, so refusing one costs you the memory — or the decision, along with the companion memory `RecordDecision` wrote beside it — and nothing on the write path refused such a tag for the whole life of the feature, so any store written through it can hold one. A tag is carried byte for byte in both directions and printed neutralised and bounded. The characters are refused where a new tag can arrive: the four MCP write tools. |

A tag's characters are the one place this table says **never**, and the row above says why. The class is refused where a NEW tag can arrive instead — `ghost_memory_save`, `ghost_save_global`, `ghost_memory_update` and `ghost_decision_record` each refuse a tag holding a control character, an invisible FORMAT character (Unicode category Cf, so U+200B and U+2060 among them), a backtick or a `«»`, naming the position and the tag and writing nothing. `ghost_decision_record` is the only writer of a decision's tag list, so a decision's tags follow the same rule and the same round trip: a decision carrying `["«urgent»"]` exports whole and imports whole. A tag over 64 bytes is trimmed on a rune boundary rather than refused, because a shortened LABEL is a different label and not a different row. A list longer than ten tags is refused rather than cut, because a silent cut leaves a label unaccounted for behind a success answer and the count is a number the caller can act on (#1041). A CREDENTIAL-shaped tag is the one thing that class does not cover, on a memory **and** on a decision: `CheckImportedMemory` and `CheckImportedDecision` each ask `rejectSecretList("tags", …)`, and since `ghost export` runs the importer's own predicates, a token in either tags column is refused on import AND named and left out of the artifact (#835). That is the one tag refusal which does cost you the row — a decision, along with the companion memory `RecordDecision` wrote beside it — and it is accepted for the reason the credential guard accepts the same cost on `content`, `source_ref`, `agent`, `session_id` and evidence: the VALUE is the leak and the label is not, so a `!` line naming the field is a repair rather than a silent loss. The SHAPE rule above is untouched by it: neither predicate judges a tag's characters, so `["«urgent»"]` still round-trips whole.

The same predicates run on the way **in**, at the three places a project row can be created. `Store.EnsureProject`/`EnsureProjectWithRepo`, `Store.ResolveOrCreateRepoProject` and `Store.BindNewProjectToCheckout` each ask `memory.CheckImportedProject` — the exporter's and importer's own function, not a copy — so a project the table above would leave out cannot be opened by an ordinary `ghost_memory_save`, by a bench seeder, or by anything else that goes through the store. No CLI command creates a project row outside `ghost import`, which applies the same predicate ahead of its own INSERT. The check is on **creation**, and at each store route that means it is asked on the arm about to `INSERT`, in the same transaction as the `INSERT` and after the lookups that decide whether a project exists at all. So a store that already holds a project of this shape — a pre-guard save, a restored snapshot, a hand edit — keeps working, including when the save names it by its **recorded path** rather than its id, which is the ordinary case: the reference resolves to the hostile id and the write still lands in the project you already have. The MCP boundary asks the same predicate, and gates it on the same question answered the same way, so an agent naming that project by its session directory is not refused either. `Store.BindProjectPath` (behind `ghost project bind`) and the INSERT in `Store.BindNewProjectToCheckout` (a save that creates a project from a name, recorded at the top level of the git checkout the server was started in) are the writes of a checkout path to `projects.path`, and both ask the predicate too; `BindProjectPath` asks it on the **new** path only: that closes the route by which a checkout whose **directory name** carries a refused character used to reach this state, while leaving a project that already records one repairable — binding it to a directory that passes is the way out, and the bind refuses nothing about the path it already holds.

There is no re-keying: a different id is a different row, and the links, the recorded history and every `ghost history` read are attached to the one this store holds. What you can do about a left-out row depends on its kind, and only two kinds can be deleted **on their own**: a **project** through `ghost project delete <project>` and a **memory** through the `ghost_memory_delete` tool. A **task** and a **decision** have neither — there is no `ghost task delete`, no `ghost decision delete`, no MCP tool for either, and no `DELETE` against those two tables anywhere in Ghost — so removing one of those rows on its own means editing the database directly. They are not unremovable, though: both tables cascade from `projects`, so `ghost project delete <project>` **does** remove them along with every other row in that project. It is the blunt repair, and it is available. Until you run it the row stays in the store and out of every artifact, and the export report says which of the two cases you are in. None of this applies to a record left out only because its project was: the report names it beside its project and says to fix the project and re-export. (There is no top-level `ghost delete`: `delete` is a subcommand of `project`, so the full spelling is `ghost project delete`.)

### A credential-shaped field

A row refused by the credential guard is different from every other left-out row, and the report says so in its own paragraph rather than folding it into the delete advice:

```text
  ! left out: memory m-9f3c — its content is credential-shaped, and ghost import refuses to store one by design — Ghost never stores a credential value
  A credential-shaped field is refused on import BY DESIGN and the value is never stored — this report names the field, never the value. Replace the value with WHERE it lives and how to read it, never the value itself, then re-export: a corrected row is still refused until the artifact is written again.
  · `ghost_memory_update` edits content, source_ref or tags — on a memory row; a decision's tags have no tool (see below)
  · `ghost_task_complete` edits notes — which also marks the task done
  · `ghost_task_update` edits description
  · No tool edits a memory's agent and session_id — the memory update overwrites both with the EDITING SESSION's identity, because a caller must not be able to name its own author, so it cannot clear a value a pre-#656 row already holds; edit the row's agent and session_id in the database directly
  · No tool edits a memory's evidence id, agent, session_id and source_ref — no tool writes an evidence row; they are appended by a save, an import and a reflect, and the only surface that reaches one is `ghost history purge <memory-id>`, which erases the memory's whole recorded history rather than editing a field
  · No tool edits a memory's scope keys and values (scope_key and scope) — written when the memory is saved; `ghost_memory_update` takes no scope, so the only routes are to delete the memory with ghost_memory_delete and save it again with a clean scope, or to edit the row's scope in the database directly
  · No tool edits a task's title — written when the task is created; `ghost_task_update` takes status, priority and description only, so the only route is the database directly
  · No tool edits a decision's title, decision, rationale, tags and alternatives — there is no decision update tool of any kind, and `ghost_memory_update` edits a MEMORY's tags rather than a decision's, so the only route is the database directly
  · No tool edits a project's path — `ghost project bind <project-id> <checkout-directory>` rewrites it, and note that `ghost project delete` is NOT the fix here: it cascades away every memory in the project
  · No tool edits a project's name — nothing rewrites it; a project is created, bound, merged or deleted, never renamed, so the only route is the database directly
  · No tool edits a record's id — Ghost cannot re-key a row, because links, history and every history read are attached to the id this store holds, so a memory can be deleted with ghost_memory_delete and saved again under a new id, and a task's or decision's id can only be changed in the database directly
  Ghost cannot re-key a row: memory_links, the recorded history and every `ghost history` read are attached to the id this store holds, so the row was left as it is and left out of the artifact.
  To include it, delete the row and re-save it (for a credential-shaped field, editing the field is usually what you want instead — see above): `ghost project delete <project>` drops that project and every row under it, and a memory goes through the ghost_memory_delete tool.
```

The `!` line names the **field** and nothing else. The value is not in the report, not in the exit error, and not in any part of the export's own output — a refused credential must not be relocated into a terminal, a log or a paste. When the credential-shaped value is a record's own **id**, the `!` line withholds the id behind a placeholder naming the field and the format (a link's target label and any token-shaped detail are withheld the same way), and the report adds the queries an operator can use to find the row without printing its id: `SELECT rowid, created_at FROM memories` (or `tasks`, `decisions`) and `SELECT rowid, created_at FROM projects` for a project. The `!` line of a withheld memory, task, decision or project also gives its `rowid` and table, to match against those queries. A memory and a project can be deleted on their own: a memory through `ghost_memory_delete`, which takes the id the report withholds, and a project through `ghost project delete <name>`, where it has a name, which needs no id and deletes every row under the project with it. A task or a decision cannot be deleted on its own. Any other change to a row found by its rowid is a direct database edit. An edge has no rowid on a `!` line: it has no id of its own, and one whose endpoint memory is left out is only counted. A task's `blocked_by` or a decision's `superseded_by` that is token-shaped is never written: the record travels without the pointer, a `! cleared:` line names the record and field, and the export exits non-zero. The stored row is unchanged. The same is true of the importer's report and the import per-record lines, and for the same reason: a token-shaped id or dropped pointer is withheld behind the placeholder there too, and a token-shaped title or content preview is replaced by the record's id (itself withheld if token-shaped), on a dry run and an apply alike. A record's own id, title or dropped pointer is withheld by the token guard alone, so a long title or a path-style project id is printed whole there; a refusal sentence that names a value, such as an import line saying a project is not found, also withholds one longer than 256 bytes and says its length.

The value is judged as a READER sees it, so an invisible Unicode FORMAT character (category Cf — a zero-width space, a soft hyphen) inside a token does not hide it: a record whose token carries one is refused exactly as the record carrying the token itself is, and the report names the field in the same words. **The detection-only set is broader: category Cf, combining marks (Mn/Me), the Hangul fillers (U+115F, U+1160, U+3164, U+FFA0), the object replacement character (U+FFFC), the braille blank (U+2800), and all control characters (Cc) except tab, newline and carriage return. This set is used only to build the copy the detector judges; the renderers and tag boundary still use Cf only.**

To fix the row, **edit the field** rather than delete the memory: put a pointer to where the value lives and how to read it, never the value, then **re-export** — a corrected row is still refused until the artifact is written again.

Which tool edits which field is derived from the tools' own arguments, so the list cannot drift from them:

| Field | Fix |
|---|---|
| a memory's `content`, `tags` or `source_ref` | `ghost_memory_update` |
| a task's `description` | `ghost_task_update` |
| a task's `notes` | `ghost_task_complete` — which also marks the task **done** |
| a memory's `agent` or `session_id` | **no tool sets them from a caller argument.** The update *does* write both columns, but with the **editing session's** identity, because a caller must not be able to name its own author. It therefore cannot clear a value a pre-`#656` row already holds — so edit the row's `agent` and `session_id` in the database directly. |
| a memory's **evidence** `id`, `agent`, `session_id` or `source_ref` | **no tool.** Nothing writes an evidence row: they are appended by a save, an import and a reflect. The one surface that reaches one is `ghost history purge <memory-id>`, which erases the memory's whole recorded history rather than editing a field. |
| a memory's `scope` keys and values | **no tool.** `ghost_memory_update` takes no scope, so the routes are `ghost_memory_delete` and a re-save with a clean scope, or the database directly. |
| a task's `title` | **no tool.** Written at insert; `ghost_task_update` takes status, priority and description only. |
| a decision's `title`, `decision`, `rationale`, `tags` or `alternatives` | **no tool.** There is no decision update tool of any kind. A decision's `tags` is the one column above whose fix depends on the record kind: `ghost_memory_update` edits a **memory's** tags and cannot reach a decisions row. |
| a project's `path` | `ghost project bind <project-id> <checkout-directory>` — and note that `ghost project delete` is **not** the fix: it cascades away every memory in the project. |
| a project's `name` | **no tool.** Nothing rewrites a project's name; a project is created, bound, merged or deleted, never renamed. |
| a record's `id` | **no tool.** Ghost cannot re-key a row: links, history and every history read are attached to the id this store holds. A memory can be deleted with `ghost_memory_delete` and saved again under a new id; a task's or decision's id can only be changed in the database directly. |

Where the route is "the database directly", the alternative is the delete command above. The field lists in the first three rows are derived from the tools' own arguments, so they cannot drift from them; the rest are stated per group because each has a different reason and a different route.

The two task writers were the last row editors that read on the pool OUTSIDE the write transaction and now read inside it (#1083), joining the arrangement `Store.UpdateMemoryWithOptions` (the memory edit) and `Upsert`'s dedup probe already had. `ghost_task_update` reads the task, merges the caller's fields and writes the result in ONE `beginWrite` transaction, so two clients editing different fields of one task — two MCP servers on one store is a documented, supported mode — each land rather than one overwriting the other with a copy it read before the other's write, and `completed_at` is stamped from the status the row holds when the write lands. `ghost_task_complete` reads no row of its own: it resolves the id prefix and UPDATEs by id, so for it the fix is the other half below. Nothing about the argument list changes. Both writers also read their UPDATE's `RowsAffected`, so a task deleted between the read and the write is an ERROR naming the field's tool rather than a reported success, which is the silent half of the same defect: the old `ghost_task_complete` and `ghost_task_update` both committed a 0-row UPDATE and returned success, so a completion nobody could detect was reported as saved. Both take the task id through the store's resolver, which tries a byte-exact match first and only expands a unique prefix for an id that names no task exactly, so a task whose id prefixes another's — which `ghost import` can write verbatim, `T1` beside `T10` — is reachable by its full spelling rather than refused as an ambiguous prefix under every spelling (`docs/invariants.md`).

### `ghost import`

Loads an artifact written by `ghost export`:

```bash
ghost import ~/backups/one.jsonl
ghost import ~/backups/one.jsonl --apply
ghost import ~/backups/one.jsonl --apply --trust-provenance
```

| Flag | Meaning |
|---|---|
| `--apply` | Actually write. Without it the command is a dry run that reports what it would create, skip and reject, and writes nothing. |
| `--trust-provenance` | Keep each memory's own source, pin state and retention tier instead of downgrading them. Off by default; pass it when the artifact is **your own** export. |

A memory's `valid_from`, `valid_until` and `verified_at` are read the way `ghost_memory_save` reads them: RFC 3339 (`2026-10-01T09:00:00Z`, normalized to UTC) or a bare date (`2026-10-01`), stored in the `YYYY-MM-DD HH:MM:SS` layout. A bare date as `valid_until` means the end of that day, `23:59:59`, as it does to the save tool; as `valid_from` or `verified_at` it is midnight. A value the stored layout reads, which is what `ghost export` writes for every row the writer tools stored, is kept as its raw text, a fractional second included, so an export of such a store re-imports byte-stable. A bare date is not kept: export writes a stored bare date verbatim, and a bare-date `valid_until` an older import stored comes back as `23:59:59` of that day. Today's readers take that stored date as the start of the day, so a row that reads as expired now reads as live through the end of that day after a round trip. That direction is intended, because it is what the same text means to the save tool. An empty value is no claim and is stored as NULL. A record whose stamp no form reads, whose window ends before it starts, or whose `confidence` is outside 0 to 1 is rejected by name with the save tool's own sentence (`valid_until must be RFC 3339 (2026-10-01T09:00:00Z) or a date (2026-10-01), got "next tuesday"`), in a dry run and an apply alike, and the rest of the artifact still lands.

The **edges of the memory graph** come with the memories they join. A `supersedes` edge is restored as a live edge, and it demotes the memory it is about exactly as it did where it was written; a `causes` edge is restored as the claim it is, so `ghost supersede --withdraw` and `--reassess` have an edge to act on. An edge naming a memory the artifact does not carry is **rejected** and named — the file is a copy of a graph whose endpoints it holds, and an edge against a memory nobody carried is a relationship the file does not describe. An edge the store already holds is left alone, and an edge the store holds **withdrawn** stays withdrawn: a withdrawal is an explicit act, and an import is not a claim about it. The per-record line and the rejected-records list name an edge by its relation and its target, and where either field is token-shaped both name the edge by its source memory's id instead. Where the refusal is about that field, it names the token's format; an edge can also be accepted, with no refusal at all — the value itself never reaches output in either place.

An **evidence record's own claims** are read the same way. Each of a memory's `evidence` records carries its own `observed_at`, `verified_at` and `confidence`, and they are the values the support summary counts: a record carrying a verification stamp counts as a verification whatever its kind, so an unreadable stamp or a rating outside 0 to 1 would have the memory reported as supported by verified observations on the strength of values the save path would never write. They are rejected by name, with the record's position in the list (`evidence[0].verified_at`), in a dry run and an apply alike, and the rest of the artifact still lands. A stamp that IS readable is stored in the stored layout — RFC 3339 and a bare date are read as the save tool reads them — and a stamp already in the stored layout is kept as its raw text, so an export of a store Ghost wrote re-imports byte-stable.

A dry run is not a separate code path: every record goes through the same validation an apply run would, so the preview describes the run that follows rather than a similar one. It also opens the database **read-only** — `ghost import` without `--apply` cannot migrate a database whose schema is behind, or seed the builtin rows, while reporting "nothing written". Two consequences worth knowing:

- A dry run needs a database to preview **into**, so on a machine with no Ghost store yet it reports that rather than creating one. Start a session (or run `ghost mcp init`) first, as `ghost export` also requires.
- Because it cannot migrate, a store from an **older** Ghost is refused with a message naming both versions rather than failing on a missing column:

  ```text
  error: the database at ~/.local/share/ghost/ghost.db is at schema v32 and this Ghost reads v33
         — start a session, or run ghost mcp init, to migrate it before exporting it or
         previewing an import into it
  ```

  A store from a **newer** Ghost gets a different message — upgrade Ghost — because migrating backwards is not the fix. Both are checked by reading `PRAGMA user_version` on the read-only connection, so the check never writes.

  The check is strict: the store must be at exactly this Ghost's schema version, not merely at or above some floor. `export` and a dry run read past v10 more than `projects.repo_remote` (v11) and `memories.scope` (v12): they also select `memories.retention` (v19) and read the `memory_provenance` table (v18), so a v12–v16 store would NOT in fact query fine — a floor would have to hardcode which columns and tables exist at which version, and the day a reader selects a newer one it would quietly admit a store that fails with a missing-column error again. So a v12–v16 store is asked to run one read-write open first, which is `ghost mcp init` or any session. `ghost backup` runs no version check of its own, but it is itself a read-write open: it reaches the store through the same path as a session, so it migrates and seeds the store it copies, and a store from a newer Ghost is refused outright. That makes it one way to *pay* this cost — run it once, then the export works — rather than a way around it. It is safe to run against a live MCP server, which is why it uses `VACUUM INTO` at all.

### Imported provenance

By default an imported memory is stamped `source = "onboarding"` and unpinned, whatever the artifact says, and its retention tier is set to `project`:

```text
  create  memory:   line 3  "carried across machines" (a1) (provenance downgraded to onboarding, unpinned, retention project)
imported 1 memory from ~/backups/one.jsonl
  provenance and retention downgraded to onboarding, unpinned and project — pass --trust-provenance to keep the artifact's own
```

The reason is that an artifact is a file that arrived from somewhere, and on its own authority it would otherwise be able to plant rows that read as yours or as Ghost's:

| The artifact claims | What the store would then treat it as |
|---|---|
| `source: "manual"` | the user's own words — excluded from consolidation by name |
| `source: "builtin"` | a rule Ghost ships — excluded from consolidation by name, and presented as Ghost's own |
| `pinned: 1` | exempt from consolidation whatever its source |
| `retention: "persistent"` | keep-forever — exempt from consolidation, supersede, resolve and pruning, and from the ranking demotions those passes cause |
| `retention: "session"` | scheduled for deletion, on a clock the file chose rather than the store |

`onboarding` is the source `internal/claudeimport` already uses for memories brought in from outside Ghost at first contact, and it is in the database's `CHECK` already, so downgrading needs no migration. A downgraded memory stays ordinary: consolidatable, prunable only as the durable tier is (never), and honest about where it came from.

**Importing your own export? Pass `--trust-provenance`.** The rows come back with their own source, pin and tier, which is what a restore wants. The asymmetry is deliberate: the cost of the default being wrong is planted provenance, and the cost of the flag being wrong is passing it once. A `session` row restored that way is given a fresh derived expiry (24 hours from the import), because the artifact carries no `expires_at` and a session row with none would be a row no `ghost prune` could ever reach.

The artifact carries no `memory_history` either, and it is the one thing here `--trust-provenance` cannot bring back: a restored memory's change log starts at its own `import` row, so `ghost history` on it shows only that row. `ghost backup` is the copy that keeps the versions, and the [not-exported table](#ghost-export) says why they do not travel.

```text
  skip    project:  line 2  "one" (p1)
  create  memory:   line 3  "the WAL holds a transaction…" (3A6B…)
would import 1 project, 1 memory from ~/backups/one.jsonl

nothing written — pass --apply to import
```

Rules the import follows:

- **A record whose id already exists is skipped, never overwritten.** The artifact is the older of the two copies by construction, so overwriting would restore stale data over live data. This also makes re-running an import always safe, which is how you repair a run that rejected a record. The rule holds **within one artifact** as well as against the store: an id repeated on two lines is a create and a skip, and a dry run reports it that way rather than previewing a create the apply will turn into a skip.
- **A file whose schema version this build does not read is refused outright**, in either direction. Reading a newer one would insert records whose fields this build interprets by guesswork.
- **Imported memory content goes through the same length cap and the same validation as a normal save** — category, source, the retention tier and importance are all checked against the schema's own value sets, and over-long content is cut at `MaxContentLen` with the same explicit marker. An artifact from another machine is another way to reach the memories table, and must not be a way around its rules.
- **A task's and a decision's text gets the same treatment, through the same caps their own writers apply.** A task's title is cut at `MaxTitleLen` (300) and its description and notes at `MaxContentLen` with the same marker; a decision's title and each entry of its `alternatives` list are cut at `MaxTitleLen`, its `decision` and `rationale` at `MaxContentLen` with the marker, and the list is kept to its first `MaxAlternatives` (20) entries in artifact order. These are the caps `ghost_task_create`, `ghost_decision_record` and `ghost_task_complete` apply, so a record restored through an artifact is stored exactly as a save of the same text would store it — which is what every row-rendering read tool assumes when it fits a whole row to its 16,000-byte response budget. An oversize artifact field used to import verbatim and produce a single `ghost_task_list` row of about 200 KB, or a `ghost_decisions_list` row of megabytes, that no `limit` could narrow. The cut is a cut rather than a refusal, and the row carries the marker naming what was lost; a tag list is still carried byte for byte, both directions, whatever its length.
- **The per-record line names every field a cap cut, in the dry run and in the apply.** A body field's own marker is in the stored value, but a title's cut appends nothing and the alternatives past the twentieth are not in the row at all — so for those the report is the only place the loss can be said, and it says it before the write rather than leaving the reader to discover it afterwards:

  ```text
    create  task:     line 3  "a task title …(truncated at the cap: title)" (tb1)
    create  decision: line 4  "a decision …(truncated at the cap: alternatives)" (dc1)
    create  task:     line 5  "a task title …(truncated at the cap: description, notes)" (tb2)
    create  memory:   line 6  "long content x… (provenance downgraded to onboarding, unpinned, retention project) …(truncated at the cap: content)" (a1)
  ```

  The fields are named, never their text: a cut field may be the one holding a value that should not reach a terminal or a pasted log, which is why every refusal here names a field too. A record that was skipped or rejected names nothing, because no row was written. The last line is the one the two notes share: a memory can be **both** provenance-downgraded and over-long — and under the default policy it always is, since an untrusted artifact is always downgraded — so the downgrade clause and the cut clause are built independently and the line states both, the downgrade first and the cut second. The `provenance kept as exported` note is stated only when neither rewrite happened, because a downgrade or a cut has just said what became of the artifact's own value.
- **Projects are created when missing**, and records are applied projects first, then memories, links, tasks and decisions, so a file whose records were reordered by an editor still imports. A `blocked_by` or `superseded_by` pointer is honoured when the record it names is in the same artifact, is applied first and lands in the project the record is imported under, or is already in the destination store in that project (in both cases after projects are mapped onto local ones; a record the store already holds lands where the stored row is). Otherwise it is dropped and the dependent record still imports, without the pointer, and its report line names the drop and says why: the record it names is in neither the artifact nor the store (`(blocked_by tb1 dropped: not in this artifact or this store)`, which is also the line for a record that lands, or that the store holds, in a different project), the pointer is part of a cycle (`(blocked_by tb1 dropped: part of a cycle)` — a record that only points into a cycle keeps its pointer), or the artifact contains that record but this run rejects it (`(blocked_by tb1 dropped: that task was rejected)`). A token-shaped pointer is never restored from the destination store, even when an older store holds a row under that id: it is dropped. When the pointer would otherwise read as absent, the line says the reason is its shape, with the value withheld (`dropped: token-shaped, so not restored from this store`); when the artifact contains that record and this run rejects it, the line says that record was rejected. The dry run makes the same drop the apply does, so the preview and the run agree about the dependent record. An **edge** of the memory graph is a record of its own, and it is applied after the memories it joins: an edge naming a memory the artifact does not carry is rejected and named, and the rest of the file still lands.
- **A record that cannot be imported is rejected and the run continues**, so one hand-edited line does not abandon the rest of a large artifact. Rejections are counted and the command exits non-zero, so a partial import is never reported as a complete one.
- **A line that will not parse is rejected on its own.** A truncated, badly merged or hand-edited artifact still imports every record around the damage, and the bad line is reported with its line number. This is what the line-per-record shape buys: a file-level refusal is reserved for the problems that are not one line's — a missing or unreadable schema version, a second header, an unknown record type, a line missing the payload its type names or carrying a payload of another kind beside it, or a line whose record repeats a top-level key (two `memory` objects, or a second `type`, compared case-insensitively as the decoder does; a key repeated inside a payload is not checked) — where applying part of the file would mean importing data whose meaning is a guess.
- **A whole-file refusal leaves the data directory untouched.** The artifact is read and checked **before** the store is opened, so a file refused as a whole — no header, an unreadable schema version, an unknown record type, a mismatched payload or a repeated key — is reported without creating `config.yaml`, opening or migrating `ghost.db`, or seeding the builtin memories, even with `--apply`. The artifact is read once and the parsed records are what the run applies, so a pipe or a FIFO is imported without being rewound. A line that will not parse is not one of those refusals: it is collected and reported, and the rest of the file still imports.
- **No length ceiling of its own applies to a record's line.** A memory's content is capped at 8000 bytes, but its evidence list is not — one row is appended every time the same fact is saved again — so a record can be far larger than the content cap, and the importer reads whatever the exporter wrote. There is no per-line size cap to hit, and a record a long-saved memory produces is exactly what an export hands back. What a long line does cost is memory, so an artifact carrying a memory with a very large evidence list takes as much to read as it did to write.
- **A project this store already has is adopted, not duplicated.** Project ids are per-install, so an artifact from another machine names a project the destination has never seen while the destination very often has its own project for the same checkout or the same repository. Both `path` and `repo_remote` are unique, so inserting the artifact's project would collide — and because every memory, task and decision names the artifact's project id, one collision would take the whole file with it. Instead the records are attached to the project that is already there, and the report line says so:

  ```text
    skip    project:  line 2  "thing → ghost (this store already records that checkout or repository)"
    create  memory:   line 3  "the WAL holds a transaction…" (3A6B…)
  ```

  The same holds between two projects of one artifact. A file from an older release, which stored remotes as given, can carry `github.com/o/r` and `github.com/o/r?x=1` as two projects, and a hand-merged pair of exports can carry one path twice. The later project is the same checkout as the earlier one, so it is mapped onto it and its records land there, in the dry run and the apply alike:

  ```text
    create  project:  line 2  "a" (pa)
    skip    project:  line 3  "b → pa (an earlier project in this artifact records that checkout or repository)" (pb)
  ```

  An earlier project the run refuses writes nothing and claims nothing, so the later one is then judged on its own record.

  A collision that survives that — another writer claiming the same directory between the plan and the write — is refused by name, in the dry run as well as the apply:

  ```text
  error: project laptop-1 cannot be imported: this Ghost already records /src/thing as project ghost — import into that project, or merge it with `ghost project merge`
  ```

- **A record with no `created_at` or no `importance` takes the column's own default**, not a bound zero. A stored empty string makes `julianday('')` NULL, which makes the whole time-decay expression NULL and sorts the memory out of every ranked read — present in the store, invisible to recall. A *stated* `importance: 0` is kept as 0 and round-trips as `"importance":0`: re-importing it must not promote it to the column's own default. An omitted importance does not land at 0 either — `ghost_memory_save` stores 0.7 when the caller states nothing and `ghost_save_global` stores 0.8 — so the only 0 an artifact can carry is one a caller asked for.

Import does not run Upsert's near-duplicate probe. A restore is putting back what was there, not adding knowledge, and folding two rows of the artifact into one would silently drop a memory the user chose to keep.

## Context and benchmarks

### `ghost context`

It prints the passive session-start context block (its open-task and live-decision windows list the newest row first, including rows created in the same second, so a cap drops the earliest of a burst):

```bash
ghost context
ghost context --cwd /path/to/project
```

When the directory resolves to no project (a session started from your home directory with `routing.default_project` unset, for example), the block lists the open tasks of every project under `### Open Tasks (All Projects)`, one line each as `[project] id title (status, P#)`: active first, then blocked, then pending, each by priority and then most recently updated, at most 15. Those lines count against the same byte cap as the rest of the block; when the fit has to give the list up to stay under the cap, the section is omitted and an omission notice says so and points at `ghost_task_list` to read the tasks.

This is primarily used by the opencode adapter, which injects the returned block as instructions because opencode does not consume a stdout hook response. It is a session start, with a session start's side effects: it records the session-start retrieval call (including when no project matches the directory or the session resolves to `_global`), counts a session for the project and starts the Obsidian mirror when that is configured. It is also the host's only session-start surface, so a current render leads with the same one-line maintenance alert the SessionStart hook prints when a failed unattended `ghost lifecycle` run has left a current per-project failure marker — the phase(s) that failed, the first line of the recorded error, and the retry command (or, when the id cannot key lifecycle bookkeeping, the rename the project needs instead), on a line with a byte cap of its own so the alert and the block stay inside the host's 10,000-character limit together; `--as-of`, a reading of the past, omits it. An oversized stored project name or a printed `project_id` handle is clamped on every current and compact session-start block, ordinary starts included, so the heading and handle line stay within the 9,000-byte block cap. The block's `Recent Decisions` section lists the project's live decisions — active and revisit, active first — and labels a revisit one `(revisit)`, matching the `ghost://project/{id}/decisions` resource and the context resource's `## Recent Decisions` section; superseded decisions stay out. Where two rows are a lexical replacement pair, the older one is shown first with its `[maybe replaced by a newer note]` marker and the replacement directly after it, so the block reads as a timeline for questions about the value before a change; a ranked `ghost_memory_search` deliberately keeps the replacement first. A near-duplicate loser the retriever demoted also stays behind every unpaired row through the per-category share and passive replacement arrangement, whether it is named as a replacement or is the older row, so it is not promoted back into the block ahead of unpaired or deferred rows.

This mode takes three flags:

- `--cwd <dir>` — the directory to resolve. Without it, or with an empty value (`--cwd=`), it is the directory you are standing in; the empty value is accepted because the opencode adapter passes whatever directory it was handed, and a refusal there would be a session with no context and no visible error.
- `--source <host>` — the host the block is for (`claude-code`, `codex`, `goose`, `opencode` or `antigravity`). A memory row that restates one rule of the instruction files that host loads on its own is withheld and counted in the heading as withheld, so the block does not spend its bytes repeating them: for `claude-code`, `~/.claude/CLAUDE.md` (or `$CLAUDE_CONFIG_DIR/CLAUDE.md`) and `CLAUDE.md`, `.claude/CLAUDE.md` and `CLAUDE.local.md` from the directory up; for `opencode`, `AGENTS.md` in its config directory and from the directory up to your home directory (outside home, up to the repository root); for `antigravity`, only text Antigravity certainly inlines: the global `GEMINI.md` and `AGENTS.md` in `~/.gemini/` and `~/.gemini/config/`, `GEMINI.md` and `AGENTS.md` from the directory up to the repository root (only the directory itself when there is no repository), and the rule files in `.agents/rules/` on that walk, in `~/.gemini/config/rules/` and in the `rules/` of a plugin under `~/.gemini/config/plugins/` that `~/.gemini/config/config.json` (or, with no entry there, the plugin's `plugin.json`) leaves enabled, each only when its frontmatter says `trigger: always_on`. A file is read up to Antigravity's 24,000-byte per-file cap, cut on a line boundary. Nothing is withheld for `antigravity` when any rule file it might inline holds an `@[label](path)` include, when a `rules.json` or `plugins.json` declares rules Ghost does not follow, or when the rule files it might inline total more than 16,000 bytes, since past its 20,000-token rules budget Antigravity demotes rules to path pointers. The session-start hook reads these from the agent's own `cwd`, not the workspace path the project was resolved from. A row is covered when one bullet or paragraph shares at least 60% of the smaller side's words and at least 30% of the row's own. The opencode adapter passes `--source opencode`, and the Claude Code SessionStart hook applies the same rule from its own `--source`. A covered row does not spend a passive window slot: the block refills those slots from the next-ranked uncovered rows (bounded by the same 200-row refill as a near-duplicate drop) and still counts the covered row as withheld. When every row in a section is withheld this way, the section says they restate already-loaded instruction files instead of reporting that no matching memories were found. Without the flag, and for a host with no known file list, nothing is withheld. It has no effect with `--as-of`.
- `--as-of <RFC3339>` — print the block as the store stood at that instant (`2026-09-20T09:00:00Z`) instead of now. The wording each memory held then is shown, including memories deleted since; tasks, decisions and learned context have no history and are omitted rather than shown as they are now. A historical read is a diagnostic, not a session start: none of the side effects run. A session routed to `_global` through `routing.default_project` reads that bucket once on this path too, so no global row prints twice, the unknown-version note still reports a global row with no recorded version at the instant, and a failed history read is stated in the block. The project's memories and the global rows are capped as on the current block, and each heading counts the rows valid at that instant that the cap left out in the current block's own words (`15 shown of 21 total — 6 not shown, ranked by …`). Both halves arrive in the decay composite's order, with decay applied once to place each row rather than again to reorder the window or the tail, so both name that ranking; the Global heading does not borrow the current block's `pinned status, then importance, then most-recently-updated` phrase, which would misdescribe this order. A supersede claim is read per recorded edge at the instant, so withdrawing one of several superseders leaves the other live edges marking the target, and the marker uses any live edge on the page rather than only the newest. A source whose current scope conflicts with the target's current scope is ignored. A fractional second in the instant is kept in the block's `as_of` sentence and validity note, and a stored validity bound's fractional second is kept both when the row is judged at the instant and when its window is rendered, so a row still inside a fractional window at the instant is shown as valid rather than truncated to an earlier second and marked expired. Rows withheld for validity at that instant are stated once in the block's validity note. An in-scope memory with no recorded version at or before the instant is disclosed with `memory.AsOfUnknownNote` instead of being silently omitted — for global rows too, even when no project matches the directory, so the block does not read as an empty store. The block carries the current block's own budgets as well: each row shows a preview of at most 200 bytes of the text it held then (300 for a cross-project row), with an ellipsis where the text was cut, and the whole block is fitted to the 9,000-byte cap — the lowest-ranked rows are given up to keep it there, and the count line says how many were given up for size; a Global section whose every row is cut for size keeps its heading and counts line rather than disappearing (#1837). The stored text is untouched; `ghost_memories_list` reads it back whole. An unreadable instant is refused.

Anything else is refused with exit `1` and a one-line diagnostic on stderr, **before** the block is rendered, so a refusal counts no session and prints nothing on stdout: an unknown flag, a stray positional, `--cwd` with nothing after it, an unknown `--source`, and `--cwd`, `--as-of` or `--source` given twice. Before #1195 every one of these was dropped silently and the live block rendered for the directory, side effects included, with exit `0`.


#### `ghost history compact`

Repairs what the pre-#727 reflect behaviour left in a store. Until #727 landed,
every applied reflection appended a **byte-identical** `reflect` version for each
memory it kept and set that memory's `updated_at` to the run's own time. On a store
that ran the unattended lifecycle, that measured at 80% of `memory_history`, and it
pushed real events toward the retention caps above while leaving `updated_at`
holding the time of a reflection instead of the time of the last real change — which
is what `ghost supersede` orients a candidate pair by and what `--skip-unchanged`'s
fingerprint carries as a change proxy. #727 stopped the new damage; this removes the
old.

```bash
ghost history compact                                  # dry run, every project
ghost history compact --project my-project             # dry run, one project
ghost history compact --apply                          # remove the redundant versions
ghost history compact --apply --fix-updated-at         # and restore updated_at too
ghost history compact --before 2026-10-01              # widen the bound (see below)
```

A version row is removed **only** when it records the same state as the row before
it of the same memory, in rowid order, compared over every column a version stores:
`content`, `category`, `importance`, `resolved_at` and `source`; and only when it is
a `reflect` version recorded before the bound. Six things always stay:

- a memory's **first** version — the only statement of what it said, with nothing
  to duplicate;
- a memory's **newest** version — the statement of what it says *now*, and the same
  row the per-memory retention cap already declines to trim;
- a `delete` tombstone, a `supersede` or its `unsupersede`, a `resolve` or its
  `unresolve`, a `merge`, an `import`, a `restore` — each records a claim the state
  does not, and a phase added to the schema later is not removable until it has
  been classified;
- any row carrying a `related_id` or `merged_content` — it is the thread a reader
  follows from one memory's past into its successor's, not a statement about this
  one;
- any version recorded at or after the bound;
- **every version of a memory that has since been deleted.** A deleted memory has
  no live row, so an `as_of` read of it takes the age it measures from the version
  that answers — and removing a version from it would change what a past read
  computes, for a memory nobody can edit and nobody can restore. Its history is
  frozen the moment it is deleted, so this costs nothing: the flood it would have
  cleaned up is never written to again.

`save`, `update` and `baseline` are never compacted even though they record a state
and nothing else, and the reason is a real one rather than caution: the MCP tool
`ghost_memory_update` appends an `update` version on **every** edit, and a **tags-only** edit is a
change to what the memory says about itself that this table cannot see, because it
has no column for tags. Both `update` versions and the stamps they moved survive.

`--before <t>` bounds the repair, and the default is `2026-09-28T17:14:07Z` — the
instant #727 reached main. A current build still files a byte-identical `reflect`
version on purpose: a consolidation merge whose survivor is one of its own sources
carries the union of that source's tags, and nothing in this table can see that,
because the tags are not a column. So the repair does not try to tell such a row
from the damage; it declines to touch any row a current build wrote. Widen the bound
only for a store whose clock is behind — a restored backup, a copied database —
and read the dry run at the wider bound before applying it. `<t>` is a `2006-01-02`
date or an RFC 3339 instant, and a bound the command cannot read is refused rather
than defaulted. **Every count is a count at a bound**, and the report names the one
it used:

```
history compact (dry run — nothing was written; pass --apply to write)
  removing only versions recorded before 2026-09-28 17:14:07
  my-project  19 redundant version(s), 1 updated_at restored
```

A bound that reaches **past** the default is warned about on **stderr**, in a dry
run as well as an apply, because a dry run is where you decide whether to pass
`--apply`, and a risk disclosed only by the write is disclosed after the decision.
It names the risk rather than restating the bound you typed:

```
warning: --before 2026-10-02 00:00:00 reaches past 2026-09-28 17:14:07, the instant
#727 shipped, so this run can remove 'reflect' versions a current build wrote — …
```

The default does **not** warn. A command whose zero configuration printed a warning
would train its reader to skip the one that matters.

`--fix-updated-at` is a second, separate repair, behind its own flag. Each live
memory's `updated_at` becomes the `recorded_at` of its **anchor**, and only where a
version that changed nothing sits **above** that anchor — that version is the
evidence a reflection run moved the stamp, and without it a stamp the history
cannot account for belongs to some other writer. The bound reaches this gate too,
for the same reason it reaches the delete: a version this repair would not remove
is not a version it may treat as proof that a reflection ran.

**The anchor is the newest version that does not itself repeat the version before it
whose WRITER moved `updated_at` in the same statement that filed it** — `save`,
`update` or `reflect`. The test for "repeats" is the DAMAGE rule on its own, not the
full removal rule: a version is damage when it records the state its predecessor
recorded, is a `reflect`, was recorded before the bound, and names no other memory.
The two retention guards — a memory's newest version is spared, and a deleted
memory's history is left alone — are **not** part of the anchor's definition — which
is why being spared by one is not what makes a version an anchor, and is not a reason to
look for one. A version can be the anchor while a guard spares it from removal, but only
if it repeats nothing; a repeating row is damage at any position in the history. A `ghost resolve` changes
`resolved_at` and says
in as many words that it leaves `updated_at` alone; a duplicate save that folds
changes `importance` and moves nothing. Answering with either would set a memory's
stamp to an instant the store never held on that column at all, and on a real store
this did so for 49 of 288 restored stamps. `ghost history compact --fix-updated-at`
therefore skips over all three and lands on the newest write that really moved the
stamp without itself being the damage. Note what that does *not* mean: the anchor is
not necessarily earlier than the last write that moved the stamp — a memory later
touched by a deliberate `update`, or by any post-#727 write, anchors on that write. It
does *not* mean a newest no-op `reflect` can be one: a pre-#727 no-op repeat is damage
whatever its position, so being spared by the newest-version guard does not make it an
anchor, and `TestCompactHistoryFixUpdatedAtRestoresTheLastStampWrite` is the case — its
newest version is a no-op reflect and the anchor is the `update` beneath the flood. "The
damage is earlier" is the reason a *flood* does not pin the stamp, not a guarantee about
any one memory. A version a
deliberate writer filed *and* moved the stamp is still an anchor: that is what
`save`/`update`/`reflect` membership means, and `TestCompactHistoryDoesNotRewindADeliberateBumpUnderARemovableRow`
pins the interleaving.

A memory whose history holds **no** version written by such a writer has no anchor
at all, and the answer is to leave its stamp exactly where it is and say so. A
pre-#727 memory is the case: it has no `save` version, so if its next writer was an
unresolve its only recorded version is one whose writer moved no stamp. Its no-op
reflect flood is still removed — the version removal never depended on there being a
stamp to move — and the report counts the row separately as
`no recorded stamp write`, so a report of `0 updated_at restored` beside a store full
of removed versions cannot be read as a finished repair. It is a different count from
`unreadable` on purpose: an unreadable stamp is a value that exists and no layout
reads, and this is a value whose *author* does not exist anywhere in the table.

It moves **only backward** — the damage moved a stamp forward, so the repair undoes
that — and a memory whose stamp is already at or before the target is left as it
is. Both stamps are read through the store's own layouts and the restored one is
written in the layout the store writes, so a whole-day value on either side is
readable and never written back. A memory whose stamp no layout reads is left alone
and counted separately (`stamps unreadable`), because a row this run could not
repair is a row whose supersede orientation is still wrong.

For a memory that is still **live**, neither repair changes what an `as_of` read
of it returns *for*. Its `content`, `category`, `importance`, `resolved_at`,
`source`, `project_id`, `created_at` and supersede edges are all read from the live
row or from a version carrying the same state, so a read of the same instant gives
the same answer after the repair as before it. Three fields do move, and they move
for two different reasons. `UpdatedAt` moves because the stamp repair *is* a write
to `memories.updated_at` — the column the as-of read takes from the live row — and
it moves **backward** to the recorded time of its anchor: the newest version that
does not itself repeat the version before it whose writer moved the stamp in the same
statement that filed it. That is the field a reader comparing output across the repair
would notice, and it is the one the flag exists to move. The anchor is not necessarily
earlier than the last write that moved the stamp: a memory later touched by a deliberate
`update` or any post-#727 write anchors on that write. A newest no-op `reflect` is damage
all the same and is never the anchor. The other two fields move only
because they *name* which version
answered: `VersionRecordedAt` and `VersionPhase` can now describe an earlier,
equivalent version — a memory that was resolved and unresolved, or folded, may read
as merely saved for an instant whose reflect flood has been compacted away. Nothing a
historical read is *for* changes; the attribution and the stamp do. A **deleted** memory is excluded from both repairs
instead, so for one of those none of the three fields move at all — which is why the
exclusion is a scope rule rather than a retention one.

Because the stamp repair needs that evidence, pass both flags in the **same** run:
`ghost history compact --apply --fix-updated-at`. An earlier run that already
removed the versions took the evidence with it, and the second run has nothing to
act on. That is not a quirk — a dry run reports the same numbers either way, and
the same is true of the apply.

`ghost mcp status` (and the `ghost_health` MCP tool) report how much of that damage
a store is still carrying before any of it is removed — the restatement share over
the last 24 hours, and how close the table and the memory nearest each cap are to
the two caps above. The share it names is the same comparison this command removes rows by,
over the same state columns, so the two cannot disagree; it counts every
restatement while the repair removes a **subset** of them (a memory's newest version
stays), so the share is how much noise the table carries rather than how much is
disposable. See [`ghost mcp status`](#ghost-mcp-status) for the thresholds.

Both repairs leave a memory that keeps only the versions a reader could want: its
first, its newest, and every event. Nothing here removes a `delete` tombstone, a
supersede or its withdrawal, a resolve or its clearing, a merge, an import, a
restore, or a row that names another memory.

A dry run is the default and writes nothing; `--apply` writes. Either way the
counts are per project, and the dry run's numbers are the apply's numbers rather
than an estimate: deleting a version that changed nothing cannot change whether the
row after it changed anything, so the set of removable rows is a fixed point of the
deletion. The work runs in bounded `BEGIN IMMEDIATE` batches, so it never holds the
write lock over a whole store's history, and running it twice is a no-op the second
time. It refuses to run while a lifecycle run holds any of the projects' locks, and
it checks **every** project before it touches any of them — a refusal that arrived
after the first project had been compacted would be a check that protects nothing.
That check reads each project's claim the way the stop hook reads it: a claim path
that is not a regular file is no claim, so a FIFO planted where the claim belongs
cannot hang the command that is asking whether a run is in progress.
The refusal names the projects, so an operator can either wait or re-run scoped with
`--project`. Both that sentence and the one naming the project a run stopped in
render each stored id through `memory.RefusalArg`: an ordinary id is quoted, a
token-shaped or over-256-byte one is withheld behind a placeholder naming the field
and the format, and neither can split the sentence over more than one line. The
**report's own per-project line** needs both of a stored id's properties rather
than one, and holds both: a token-shaped id is withheld behind the same
placeholder, and any other id is rendered by `assemble.Token`, which escapes the
`«` and `»` a stored id can carry from an older import artifact, a restored
snapshot or a hand-edited row. It has to hold both, because a run that stops
partway prints the projects it had already reached — the failing one among them —
above the error, so a report that named the id in full would hand over the value
the error sentence withholds, one line earlier. An ordinary id therefore prints
**bare** in the report, the shape it had before the guard reached it.

This is the only `ghost history` mode that writes. It opens the store read-write
like the rest of the command and, under `--apply`, deletes `memory_history` rows and
updates `memories.updated_at`. Both are repairs rather than edits: a version row is
removed only when the row before it of the same memory says the same thing, so no
event and no state a reader could want is lost.

A run that fails partway through says what it had already done, per project,
including the project it stopped in — its committed batches are a store already
rewritten, and a report that dropped the project for having failed would send an
operator re-running a whole store to find out about one.

### `ghost bench`

Runs the built-in retrieval-quality benchmark without a network call or LLM judge:

```bash
ghost bench
ghost bench --sweep
ghost bench --context
ghost bench --passive
ghost bench --cutoff-sweep
ghost bench --no-answer-sweep
```

Plain `ghost bench` prints the three-conditions table (keyword, vector, fused) over the embedded dataset, then the **top-row shares and the R@1 ceiling** — the share of queries whose first result is relevant, the share whose first result carries the best label, the share with a relevant row in the first five, and the mean ceiling a perfect ranking hits on these labels — then the **no-answer false-positive table** — what each condition returns for the 24 queries nothing in the corpus answers — then the **paired 95% interval between the fused condition and each single leg**, so the fusion margin quoted in the docs is a number the command prints rather than one only a test logs, and finally the **abstention baseline for the shipped fused path**.

`--sweep` is a different report: it grid-searches the vector-leg weight (FTS weight is the complement) and prints each point's NDCG@10, R@1, R@10 and MRR@10 **plus a paired 95% interval against the shipped default** — because a sort by point estimate is not a ranking of points the dataset cannot separate. It returns there, so it prints neither table above. See [Benchmarks and methodology](benchmarks.md).

`--context` is a third report, and the only one that measures the **block** rather than the ranking: it assembles one context block per graded query through the same path `ghost_memory_search` takes, at that tool's own budget (5 items, 16000 response bytes), and reports how much of each block is graded-relevant, how much of it is contamination, whether it fit the budget, how the rows are spread across buckets and what the block costs in bytes and estimated tokens per answered query. It is report-only, and it prints only this section. The two flags cannot be combined — they are two reports over two questions — and the report is measured at a fixed instant rather than the wall clock so two runs of one binary print the same bytes. See [Benchmarks and methodology](benchmarks.md#context-assembly-ghost-bench---context).

`--passive` is a fourth report and measures the other half of what a model is handed: the **passive** blocks — session start (and `ghost context`, which renders the same block), `ghost_project_context` and the `ghost://project/{id}/context` resource. It builds a synthetic four-project store plus `_global` in a temporary directory (resolved, expired, not-yet-valid, out-of-scope, superseded and near-duplicate rows, a `contradicts` pair stage 5 separates from the pinned row, and enough low-importance rows that every budget cuts), reads each surface through the function production calls at its production budget and a fixed clock, and prints per surface: withheld leakage (must be 0), expected-row recall, cross-project contamination, `_global` share, budget use and cut, duplicate rate, and — for session start — whether the header's shown/ranked-out/withheld counts agree with the rows rendered. It is report-only, touches no data directory, and cannot be combined with `--sweep` or `--context`. See [Benchmarks and methodology](benchmarks.md#passive-context-ghost-bench---passive).


`--cutoff-sweep` is a fifth report: it sweeps the query-mode relevance cutoff (`context.relevance_cutoff`) over the same graded corpus and fixed clock `--context` uses, and prints per share the graded-relevant rows admitted, context precision, result rate and estimated tokens per answer — the gradient the shipped default (0.63) is chosen from. It is report-only and cannot be combined with another mode. See [Benchmarks and methodology](benchmarks.md#the-relevance-cutoff-ghost-bench---cutoff-sweep).

`--no-answer-sweep` is a sixth report: it measures the query-mode no-answer bar (`context.no_answer_cosine`) over the same graded corpus and fixed clock, at the shipped relevance cutoff, with the 24 no-answer queries as the false-positive half. Per rule and setting it prints the no-answer false-positive rate (no-answer queries that still got rows), the answerable queries refused (of 220), the graded-relevant rows still admitted, context precision, estimated tokens per answer and whether the gate is met (false-positive rate at most 0.500, at most 7 answerable queries refused). Three rule families are in it: the cosine floor the assembler ships (every row is the real assembler path), and a fused-score floor and a cosine-plus-keyword rule that are measured from the block and not built. It is report-only and cannot be combined with another mode. See [Benchmarks and methodology](benchmarks.md#the-no-answer-bar-ghost-bench---no-answer-sweep).

### `ghost replay`

Replays the search queries recorded in `audit_log` against a pinned snapshot and reports where two builds disagree. A retrieval change ships with this diff, and every changed top hit is explained in the change's review; the command is the gate that makes that diff cheap to produce. It is local only — it opens a SQLite snapshot and, for the keyword ranking, calls no network or LLM endpoint:

```bash
ghost replay --snapshot /path/to/ghost.db.backup-... [--baseline /path/to/old/ghost]
ghost replay --rank --snapshot /path/to/ghost.db.backup-... --record /path/to/query.json
```

| Flag | Meaning |
|---|---|
| `--snapshot <db>` | The pinned snapshot to replay against. Required. Opened read-only, never migrated or written. |
| `--baseline <binary>` | A second ghost build to rank the queries through this command's rank mode instead of comparing against the ids the queries recorded when they ran. Use it for a true A/B: the recorded ids came from the live build's hybrid search, while this command's current side is keyword-only. |
| `--limit N` | Max rows the ranking returns per query (default 10), further bounded by the limit each call recorded: a call that asked for one row is compared at one row. |
| `--top-k N` | Size of the result window the overlap and membership are measured over (default 5); rank shifts are still read from the full lists. |
| `--max-queries N` | Replay only the newest N recorded calls (default 0 = all). |
| `--rank` | Ranking mode, not a report: read one JSON search record from `--record` and print a JSON array of ranked memory ids. This is the stable contract a `--baseline` binary calls. |
| `--record <file>` | The JSON search record for `--rank`. Refused in report mode. |

The report prints, per recorded query, the top-k overlap and Jaccard, every id that moved rank with its old and new position, the ids that entered or left the window, and — the line a review has to answer — `changed top hit: <old> -> <new>` whenever the first result differs. It ends with a count of queries and changed top hits. A query one build cannot rank is reported as an error for that query and does not stop the rest. Query text is printed through the shared data renderer and ids through the shared token renderer, so neither can forge a line of the report.

Each call is re-ranked at the instant its audit row records, not at the replay's wall clock and not at a fixed instant: a memory whose validity window had not opened, or a version that did not exist yet, must stay out of the replay the same way it stayed out of the answer. A call made with `as_of` carries that instant into the replay, so a historical question still reads the version the caller saw rather than a memory edited since; the recorded per-call limit bounds both sides of the comparison, so a one-row answer is not compared against a wider current ranking. A row whose recorded time or `as_of` cannot be read is reported as an error for that query rather than silently re-ranked at some other instant.

The default baseline is the recorded result set, so read it with care: those ids were ranked by the build that recorded them, normally with hybrid vector fusion, while this command ranks the current side with keywords alone. A recorded-vs-current diff is therefore only meaningful for keyword-only recordings — on an embedding-enabled install most queries would show a diff no retrieval change caused. Pass `--baseline` to compare two builds through the same rank mode instead; the report prints that caveat when no baseline was given.

Replay is deliberately keyword-only. The snapshot's vectors describe the stored memories, not a fresh query, so producing a query vector would need the embedding endpoint; the gate compares lexical result sets and calls no endpoint. This makes the diff deterministic and local, and it means a vector-only retrieval change needs its own evidence — the built-in `ghost bench` reports — beside the replay diff. A recorded `ghost_search_all` call is replayed as the whole-corpus read it was, not scoped to `_global`: it uses the same keyword-only `SearchHybridAll` path over every project, so a memory in an ordinary project still ranks on both sides.

Search calls are recorded only while `search.record_queries` is on (the default); see [configuration](configuration.md#search-ranking). The audit write refuses a token-shaped query and drops that call, so a query holding a credential never reaches the snapshot or the report.

## Scratch hygiene

### `ghost maintenance status`

Shows the live scratch root usage (bytes, file count) against the configured
`scratch.max_bytes` budget, followed by the most recent hygiene events — one
line per run with its timestamp, scratch bytes, and reaped counts:

```bash
ghost maintenance status
```

Budget checks that fired before a harness spawn (root was over budget, so
stale entries were reaped and possibly a loud warning emitted) are recorded to
the database; quiet under-budget spawns add no rows. `0` budget prints as
disabled.

A root that could not be **measured** is reported as such: the header names
the failure — an entry under the root the walk could not read — instead of
printing a byte and file count. The count of a failed measurement is zero, and
zero reads exactly like an empty root, which is the one thing the line must
not claim. The command still exits `0`: the scratch side of this report is
best-effort by design, the same way the budget check that measures the same
root warns and continues rather than refusing the spawn. A root that does not
exist yet is the other state, and it holds nothing for real.

The failure is printed escaped, like every other name this CLI prints. The
entry the walk could not read is a name any local process can choose, and the
walk puts that name in the error it returns — so a name holding a line break
or a control character must not end the header line and become a second line
of output wearing the product's own voice.

### `ghost maintenance clean-scratch`

Reports pre-scratch-root debris — `~/.cache/ghost-tmp` and the shared system
temp dir's hidden `.<hex>-00000000.so` JIT-cache droppings — with counts,
bytes, and exact paths. Report-only by default:

```bash
ghost maintenance clean-scratch            # report: counts, bytes, paths
ghost maintenance clean-scratch --apply    # remove strict-signature matches
```

`--apply` removes only regular files matching the strict droppings signature
(never directories, even ones named like droppings), skips anything an
`lsof`/`fuser` probe reports as open or mmap'd, and — when neither probe tool
is available (Windows, minimal containers) — refuses to remove anything and
says so rather than risk deleting an open file.

### `ghost maintenance consolidate-global`

Folds near-duplicate rows in `_global`, the scope every project's context replays.
Rows written before promotion began folding equivalent text accumulated there, and
nothing folded them afterwards. Dry run by default: it lists each cluster (the row kept and
the rows folded into it) and writes nothing, not even a snapshot.

```bash
ghost maintenance consolidate-global            # list clusters, write nothing
ghost maintenance consolidate-global --apply    # fold them
```

**Read the dry run before `--apply`.** The pass deletes rows, and the guards below
are heuristics: a near-duplicate rule can still pair two rows that disagree, and a
pair it wrongly clusters costs the folded row's text.

"Near-duplicate" is the rule the SQLite consolidation tier applies to a project
(token Jaccard of at least 0.5, or full containment of the smaller row, and never
across a differing number), not a second one. The fold adds guards. Two rows never
cluster when one is negated and the other is not (always against never, must
against must not, do against don't), when they take opposed stances (use against
avoid, enable against disable, allow against deny or forbid, always against avoid),
when both prefer something and the preferred things differ, or when they differ by a
swapped word rather than an addition: each row holds a token the other lacks and
the smaller side of that difference is at most two tokens ("indent with tabs"
against "indent with spaces", "turn on" against "turn off", "squash" against
"rebase"). A row that only adds detail to another still folds. The guards are
conservative but incomplete, and a miss is a false cluster, not a leftover
duplicate; a harmless one-word paraphrase is kept as two rows.

The row whose text contains the others is kept verbatim (else the longest, newest
as the tie-break; for byte-identical rows, the oldest), so its embedding and links
stay with it. It takes the highest importance, the union of the tags and the longest
retention tier among the cluster, and its text is never written. It also takes the
folded rows' decision links, appended to its own `source_ref`, so a later supersede of
a decision a folded row stood for still retires the survivor, and, by the rule a
reflection merge into an existing row uses, a validity window, verification stamp,
confidence, agent and session from the folded rows only where it states none of its
own. Only `source = 'reflection'` rows are planned.

`--apply` folds every cluster in one transaction, naming rows by id and checking each
again inside it before anything is written: a row that is no longer
reflection-written or has become pinned, resolved or persistent, was saved at or
after the run's start, or was edited since the plan is skipped and reported, never
reverted. A cluster whose decision links would not fit in one `source_ref` is refused
whole rather than folded with links dropped: each of its rows is reported as
`skipped <id>: decision links do not fit in one source_ref (N link(s), 512-byte bound)`
and stays live, and the other clusters still fold. The replaceable set is snapshotted once, before the first delete. Each
folded row's history ends in a `delete` naming the survivor, and its evidence is
carried onto the survivor. The fold writes only the survivors and deletes only the
folded rows: an agent-saved row whose text is identical to a survivor's is not
written in any column. The folded rows' own memory links (the related/contradicts
graph) and access counts go with them; their decision links do not.
The dry run opens the store read-only, so a store behind this build's schema is
reported and left as it was. The command plans every reflection-written
consolidatable row; only the `ghost mcp status` and `ghost_health` reads stop at
2000.

Pinned, resolved, `manual`, `builtin` and `persistent` rows are never planned by the
pass, so their text is never rewritten and they are never folded, including a
pinned row that is a near-duplicate of a cluster.

**Undoing a fold is partial.** `ghost reflect _global --restore` replays the
snapshot taken before the fold, and as measured it:

- brings the folded rows back as rows, with their text, importance and tags;
- reverts any edit made since the fold to every row in the snapshot, agent-saved
  rows included, not only the rows the fold touched;
- deletes reflection rows created after the fold;
- does not bring back the folded rows' embeddings or links, which went with them;
- puts the survivor's retention tier back as the snapshot recorded it, with a
  fresh derived expiry when that tier is `session`, so a raise the fold made does
  not outlive the undo. A snapshot taken before the tier column (schema v26)
  recorded no tier, so those rows keep the tier they hold and the command prints a
  note saying how many it could not restore, rather than presenting the revert as
  complete.

Treat the dry run as the safeguard and the restore as a last resort.

## OpenCode sessions

### `ghost opencode cleanup-sessions`

One-shot cleanup of the lifecycle sessions OpenCode stored before the child's
data directory was isolated (#588): it targets sessions whose title is
**exactly** `[ghost]` and whose most recent activity is older than a grace
period. Sessions with any other title — including `[ghost] follow-up` or a
different casing — are never touched. Report-only by default:

```bash
ghost opencode cleanup-sessions                 # count what would go
ghost opencode cleanup-sessions --grace 24h     # older than a day instead of 1h
ghost opencode cleanup-sessions --apply         # delete them
```

| Flag | Meaning |
|---|---|
| `--grace <duration>` | Minimum age before a session is eligible, measured from its most recent activity (`created`/`updated`, whichever is later). Default `1h`; `0` accepts any age. |
| `--limit <n>` | How many sessions `opencode session list` is asked for. Default `20000` (`0` means that default, unlike `--grace 0`); a list that reaches the limit prints a truncation warning instead of pretending it is complete. |
| `--apply` | Perform the deletes. Without it nothing is deleted. |

Sessions are read through the real `opencode` binary (`session list --format
json`), so — like your own `opencode session list` — the run is scoped to the
current project: run it from the checkout whose sessions you want cleaned. The
child receives Ghost's harness environment allowlist, whose OpenCode-specific
entry is `OPENCODE_API_KEY`, so a store override such as `OPENCODE_DB` in your
shell does not reach it (opt in with `GHOST_PASSTHROUGH_ENV`, which re-exposes
whatever else you name). Timestamps are read as Unix milliseconds on the CLI's
word alone, so a timestamp that is missing or outside a plausible window
(before 2020-01-01, or more than five minutes ahead of the clock) is refused
instead of being read as "very old": a unit or session-JSON-shape change in
OpenCode's output fails closed on one session rather than making every session
look eligible, and the command prints a `warning:` line with the number it
skipped so the refusal never reads as an empty, clean run. To verify the unit
against your real CLI — `GHOST_LIVE_TESTS=1 go test ./internal/ai/ -v
-run TestOpenCodeSessionList_TimestampsAreMilliseconds`; it lists read-only,
resolves the binary the same way this command does (`cli.opencode_binary`,
else `PATH`), skips when your checkout has no sessions to inspect, and *fails*
when sessions are listed but none carries a timestamp — that is the shape
drift, not an empty checkout. Deletion uses `opencode session delete <id>` with
up to three attempts per session; a failed delete is reported and counted but
never stops the rest, and the command exits non-zero when any delete failed.
The timestamp and truncation warnings do not change that exit status: the run
did what it was asked, so read the report. The binary comes from `cli.opencode_binary`
(`GHOST_CLI_OPENCODE_BINARY`) when configured, otherwise from `PATH`.

New lifecycle sessions no longer need this command: since #568 the opencode
child runs with its data directory inside Ghost's invocation-owned scratch
tree, so it writes to its own store rather than the user's (see
[Harness subprocess environment](configuration.md#harness-subprocess-environment)).
This command exists for the backlog that predates that isolation.

## Maintenance and installation

### `ghost upgrade`

Checks GitHub Releases and replaces a standalone binary after verifying the release:

```bash
ghost upgrade
ghost upgrade --allow-downgrade    # install a release older than this binary
ghost upgrade --allow-prerelease   # install a prerelease (an rc, a beta)
ghost upgrade --allow-unattested   # install when the attestation cannot be checked
```

A plugin-managed binary refuses this path because the plugin manager owns it; use `/plugin update` in Claude Code instead. The refusal is a diagnostic on stderr and the command exits `1`, like every other refusal here — a bad argument, an unknown binary path, a downgrade, a prerelease, or an attestation that is missing, unreachable or unverifiable. Nothing was downloaded, verified or replaced on that path, so the exit status has to say so; only "already up to date" exits `0`.

**What is verified.** The downloaded archive has to agree with three things before a single byte reaches the installed binary:

1. the `digest` GitHub reports for that asset in the releases API (`sha256:<hex>`) — a digest GitHub computed for the bytes it holds, rather than one uploaded beside them. A missing digest, a digest for an algorithm this binary cannot compute, and a mismatch are all refusals, not warnings;
2. the release's `checksums.txt`, which every ghost release carries. The two checks are independent: `checksums.txt` is a second file in the same release, so whoever can replace the archive can replace the manifest that vouches for it;
3. from **v0.43.0 onwards**, the release's [build attestation](https://docs.github.com/actions/security-for-github-actions/using-artifact-attestations/using-artifact-attestations-to-establish-provenance-for-builds), fetched from GitHub by the digest of the bytes just downloaded and verified against the public Sigstore trust root. The first two are *integrity* checks; this third one is the *provenance* check, and it is the one that answers "which workflow built this". See [Attestations](#attestations) below.

The archive is checked before it is unpacked, so a substituted release is refused without its bytes ever being decompressed.

#### Attestations

The first two checks are both *integrity* checks. A digest from the releases API proves the download matches what GitHub holds; it does not say who published it, so anyone able to replace a release asset *and* the API's record of it defeats both. The attestation closes that gap. Every release asset from v0.43.0 carries one, minted by this repository's release workflow running on the release tag, and `ghost upgrade` checks it and refuses to install an archive nothing has vouched for.

The check is: the Sigstore bundle GitHub holds for the digest of the downloaded archive must carry a Fulcio certificate whose identity is `https://github.com/wcatz/ghost/.github/workflows/release.yml@refs/tags/v<version>`, issued by `https://token.actions.githubusercontent.com`, and must cover the archive's own digest. The trust root is fetched through TUF from the public Sigstore repository and cached under your Ghost data directory for a week, so a typical upgrade makes no network request to Sigstore at all and works offline against the cached root.

Three refusals, and they are not the same thing:

| | what it means | what permits it |
|---|---|---|
| **no attestation** | the service's index says the release publishes none for these bytes | `--allow-unattested` |
| **could not check** | the index, a bundle behind it, or the trust root could not be fetched | `--allow-unattested` |
| **attestation did not verify** | a bundle exists and is not this repository's release workflow, or does not cover these bytes | **nothing — always fatal** |

Only the *index* answering 404 means "no attestation". A 404 on the presigned `bundle_url` behind a listed attestation is a fault: the index said the release has one, so a user told otherwise would pass a flag that means something different, for a release that is in fact attested. And one attestation the service cannot serve does not discard the ones it can — a release legitimately has several, so refusing the whole lookup would let anyone who can publish one extra unreadable attestation make a release uninstallable.

`--allow-unattested` means exactly "this release has no attestation" and "nobody could be asked", never "the attestation did not check out". An attacker who can mint one bundle of their own would otherwise be handed the whole feature, so a rejected bundle is refused whatever flags you pass and its message does not name the flag. Either way the flag is loud: proceeding prints a warning on stderr *before* the install, not after it.

An outage is reported as an outage, never as "this release has no attestation" — a service that answered 500 established nothing, and telling you otherwise would turn a transient fault into a permanent belief about a release.

**Where the boundary is, and why it is a constant.** Releases before v0.43.0 are not checked, because a release published before the release workflow minted any cannot have an attestation; requiring one would make every upgrade to a pinned older release fail and would teach `--allow-unattested` as a routine flag. A version this binary cannot order (`dev`, a tag that is not a semver) counts as *requiring* an attestation, so "cannot tell" never reads as "old enough to skip". The boundary is a constant in [`internal/selfupdate/attestation.go`](../internal/selfupdate/attestation.go) rather than something computed, and the producer side is guarded by a test that fails the build if the release workflow stops attesting an asset — so the constant cannot quietly outrun the releases that have attestations.

**A second attestation from GitHub would change a fatal into a refusal you cannot override.** This repository attests with [`actions/attest-build-provenance`](.github/workflows/release.yml), whose certificate identity is `.github/workflows/release.yml@refs/tags/v*`. GitHub can *also* mint a release attestation of its own, with the identity `https://dotcom.releases.github.com`, when a repository has that feature enabled. If that ever happens here, a release that carries only GitHub's own attestation is no longer *absent* — the service lists a bundle for those bytes — and it is not this repository's release workflow, so it does not verify. The result is **unverifiable**: refused, and `--allow-unattested` does not reach it, because an attacker who can mint one bundle would otherwise be handed the whole feature.

So the operator's lever is not a flag. It is to keep the release workflow attesting every asset, so that any release that lists *any* attestation also lists one this client can verify. If a release ever reaches a user in the unverifiable state, the diagnosis is on the release, not on the machine: check that the release workflow's `attest` step ran, that the `Every attestation subject guard` step passed, and that the asset is named in the step's `subject-path`. The same applies to any release built from a commit where the workflow was edited to skip attestation.

**The `install.ps1` path** verifies the attestation too, using `gh attestation verify` when `gh` is present; see [installation](installation.md#windows) for exactly what happens when it is not.

**Ordering.** Three guards, and the release has to pass all of them. The release tag and the running version are compared as semantic versions, so a release older than the one already installed is refused rather than installed; `--allow-downgrade` turns that refusal into a deliberate install (with a warning on stderr) for a release that was withdrawn, or a build that has to be pinned while a newer one is investigated. And a release that is not final — a prerelease, an rc, a beta — is refused however new it is, so a candidate never ends up installed by a machine that asked for a stable build; `--allow-prerelease` is the deliberate opt-in, and it does not also permit an older release (a prerelease that is *also* backwards needs both flags). The prerelease check is reported as the prerelease it is, so the message names the flag that actually reaches it. Both refusals happen before anything is downloaded.

The attestation check runs *after* the download and *before* the archive is unpacked, and that order is forced rather than chosen: the lookup is keyed on the digest of the bytes that actually arrived, so it cannot happen before the transfer. Asking first, by the digest the release *reports* for the asset, would mean consulting the attacker's own metadata about the attacker's own bytes — the exact thing the digest checks exist to distrust. The cost is one wasted transfer on a release that turns out to be unattested; what it buys is that nothing nobody has vouched for is ever handed to a decompressor.

Neither flag re-installs the release you already have: being on the latest version is still "up to date". A version that cannot be ordered — a `dev` build, a tag that is not a semver — keeps upgrading unless it is identical to the release tag (ignoring a leading `v`), which reports up to date as before, and it is not read as a prerelease either; the digests still have to agree before anything is replaced.

**Bounds.** The whole run is bounded by a 12 minute budget — the release lookup, the manifest, the archive and the attestation lookup together — so an upgrade cannot sit through the sum of four per-request deadlines (twenty and a half minutes) on a link that is slow but not broken; the error names the budget, because "context deadline exceeded" on its own says which request gave up and not that the command ran out of time. The budget is longer than one transfer's own deadline, so a transfer that begins at once and would have finished is never cut short — but a slow manifest can leave the archive less than its own ten minutes, which is the budget working rather than a separate rule. Every request also carries its own context deadline (30s for the release lookup, 10 minutes for an asset transfer) that a caller can shorten or cancel, and every response is size-capped — 4 MiB of release metadata, 1 MiB of `checksums.txt`, 200 MiB of archive, and 128 MiB of what an archive inflates into. For a `.tar.gz` that last cap covers *every* entry, not just the binary: opening one inflates the entries ahead of it too, so a few KiB of highly compressible data in `README.md` would otherwise expand without limit. The attestation lookup has its own 30s deadline — applied to the attestations index, to a bundle fetched from it, and to the trust-root fetch, each separately, so a stalled Sigstore endpoint cannot hold the command open for the whole budget and then report the budget — plus a 4 MiB cap on the attestations response and 8 MiB cap on a fetched bundle, the latter applied *after* decompression, because a small compressed body could otherwise expand without limit and this is the one place a remote service chooses what a client decompresses. A stalled connection, a hung server or an oversized body fails the command instead of hanging or exhausting memory.

**Archive formats.** Windows releases ship a `.zip` and everything else a `.tar.gz`; both are unpacked, and the container decides which, not the file name. Only a regular, non-empty `ghost` or `ghost.exe` at the archive root is accepted — a directory or link entry carrying that name is not the binary: a directory or a tar link has no body, and installing one would leave a zero-byte executable behind a "Updated" line, while a zip link's body is its target path. What a `.zip` entry *is* is read from the Unix mode bits the entry's own header carries, because a zip reader translates them only for an archive stamped Unix or macOS: for FAT, NTFS or VFAT it reports every non-directory entry as a regular file, whatever the bits say, so a link stamped that way would otherwise be installed as the short text of its target. An entry that records no type at all is a regular file — that is all a DOS-created archive carries — so the refusal never reaches the archive shape a Windows release can ship.

**Replacing a running binary on Windows.** Windows holds a running executable's image open, so a new binary cannot be renamed over it. The old one is renamed to `<binary>.old` first — which Windows does allow — and the new one takes the path it vacates. If the second step fails, the old binary is moved back, so a failed upgrade cannot leave an install with no binary. The fixed `<binary>.old` name is reused only when it can actually be removed. When an earlier run left one behind and it cannot be cleared, `ghost upgrade` says so by naming that path and noting a running `ghost mcp` client may hold the old binary (restarting the client releases it), and then moves the current target to a unique `<binary>.old-<timestamp>` sibling so the upgrade still succeeds. The same run then sweeps older `<binary>.old-<digits>` siblings — that exact pattern, regular files only, never the plain `<binary>.old` or a directory — best-effort. The Windows installer `install.ps1` applies the same unique-aside fallback and sweep for `ghost.exe` and reports a locked fixed aside by name; it extracts only the archive's root `ghost.exe` entry, and because its .NET Framework compression API exposes no file mode it cannot tell a link entry from a regular one. Unix renames over the target atomically and leaves nothing behind.

**When a write does not finish.** The replacement is staged in a temporary file beside the binary and renamed into place, so the install path only ever holds one whole binary. A write that is interrupted, a digest that does not agree, or a disk that fills all fail against the staging file: the installed binary comes out of them byte for byte unchanged and the partial file is removed, so a failed upgrade is a failed upgrade and never a half-installed ghost.

**After the swap.** The release that was just installed is asked to run its own client-wiring check ([`ghost mcp wiring`](#ghost-mcp-wiring)) and what it prints is passed through. It runs in the **new** binary rather than in the process that performed the upgrade, and that is load-bearing: the opencode-plugin and goose-package checks byte-compare installed wiring against the plugin sources embedded in the image running them, and the upgrading process is still the release that was just replaced — a check run there would judge the new release's wiring against the old release's sources and call everything current. A child that cannot be run says so, naming the command to run by hand, rather than passing the check over in silence.

### `ghost version`

Prints the binary version:

```bash
ghost version
```

## Automatic lifecycle command

When automatic lifecycle work is enabled, the Stop hook may spawn:

```bash
ghost lifecycle <project>
```

This is an internal integration command rather than the normal way to start maintenance. It runs enabled phases in order—`reflect`, `resolve`, then `supersede`—for the session's project only; `_global` is not consolidated unattended — including when the session was routed to it through `routing.default_project`, which starts no lifecycle run (run `ghost maintenance consolidate-global --apply` or `ghost reflect _global --apply` by hand); `ghost lifecycle --project _global`, or an operand that resolves to `_global`, is refused with exit 1 before the lock, so it runs no phase and writes no start stamp or failure marker — and `ghost_health` reports its live near-duplicate pairs. Each phase is bounded by the lifecycle timeout configured in `docs/configuration.md`.


The Stop hook can also decline to spawn, because a run started inside `lifecycle.min_interval`. That decision is not a command output: it is one line in the `lifecycle.log` beside it, because the host's stderr belongs to the editor and would otherwise get a line per turn. The project named in it is the id resolved out of the store, rendered through `memory.RefusalArg` the way the runner's own operand is above, so a token-shaped project id is withheld instead of being written into a file in the data directory.

A reflect phase whose project is above the 2000-memory input bound (see `ghost reflect`) completes as a skip with one `reflect: skipping` line in the log, and is not a failure. A reflect phase whose project has no consolidatable memories is a successful no-op: it prints the no-op line, spawns no harness, and records no failure. A run reports its own preconditions and outcomes on stderr — a reflect skip, the scratch reap, the supersede-consensus clamp notice, a phase that failed — and every line it writes itself names its run in the shape of the hook's cooldown-skip line: `<RFC3339 UTC time> lifecycle: project "<project>": <message>`, for example `2026-10-17T23:07:09Z lifecycle: project "alpha": reflect failed after 1s (continuing): exit status 1`. The first of them is `run started pid=<pid>`, written before the lock is taken, so even a run the lock turns away opens with one. `lifecycle.log` is shared by every project's detached chain, and this is what lets two chains that ended close together be separated again by project and time. The phase children's own output (the `Project:` and `Consolidator:` lines, their `error:` report and slog's lines) are written as they are. The run also records the outcome durably in the `lifecycle-last-failure` marker the next session start surfaces. A coordinator killed outright (SIGKILL, the OOM killer, a power loss) cannot write any of those records, so the next session start reads the two files it did leave — the start stamp and the per-project claim naming a parseable pid whose process is gone — as a run that never finished and raises the same alert, and the next run records the same cause when it reclaims the dead claim (a claim naming a parseable pid for no live process; a file over the read bound or naming no parseable pid is no claim) before its phases begin. The pair counts only when the stamp is at least as new as the claim: the stamp file is never removed, so a newer claim beside an older stamp is a run that died before it stamped — one that burned no cooldown window — and it is not reported. A marker is swept at the next session start once it is older than 30 days, and a marker dated more than 24 hours ahead — past the tolerated clock skew — is swept the same way: a stamp from a clock that was set forward (or a marker copied in from another machine) has a negative age that no "older than" horizon ever reaches, so without the 24-hour future bound it would alert at every start until wall time caught up. A session start sweeps EVERY expired marker it reaches, not only the one it reads: every read returns a single marker — the newest real failure in a session that resolves to no project, the first usable candidate in a session that resolves to one — so an expired marker behind it was never returned and never removed, and the dead file stayed on disk for as long as the marker in front of it did. A sweep the directory refuses leaves the marker on disk as un-clearable, so the session-start alert names the directory as the blocker rather than going silent — but never in place of a current failure, which is still shown. A marker up to 24 hours ahead still alerts, and in a session that resolves to no project the marker shown is the one `newestMarker` ranks first: a stamp dated after the read's now ranks below every stamp dated at or before it, so a future-dated marker never outranks one dated at or before the read, and among future stamps the least skewed wins. A DEAD marker never ends that read: one the sweep could not remove and one past an expiry bound are dropped before the ranking, so a refused expired marker 40 days old cannot outrank a current failure stamped an hour ahead — the ranking would have put it first, because a stamp dated ahead ranks below every stamp at or before now, and the session would then have been told about the data directory instead of about the failure that was current. A marker older than the 14-day alert horizon stays silent but is passed over, so it does not suppress one behind it. A marker path that is not a regular file — a FIFO or a symlink planted in the data directory — reads as no marker: the reader opens without following a symlink and without blocking, and refuses anything that is not a regular file, so the session-start alert, `ghost context` and a clean run's clear all return at once. The project operand in the runner's own lines is rendered through `memory.RefusalArg`, and the marker's recorded argv renders the value after `--project` through `memory.ProjectArg` — the bounded and the unbounded spellings of the same guard, per `docs/invariants.md`. An ordinary name appears as usual (quoted), and a token-shaped `--project` value is withheld behind a placeholder naming the argument and its format, so the runner's own output and the argv it records do not relocate one. The argument parser's own refusals — a second positional argument and an unknown flag, which is where `--project=<value>` lands — render the argument the same way, so a token-shaped or oversized value is withheld there too. A phase that failed reports the harness or store error it holds, and the pair prefixes and log lines on those supersede, reassess and relation outcomes render each stored memory id through `memory.RefusalArg` under `memory_id` — a stored id can still hold a token (an older store, a restored snapshot or a hand edit can hold one), so a token-shaped or oversized one is withheld behind a placeholder naming the field and the format rather than written into `lifecycle.log`. (The marker's own project field and file name are written by `internal/mcpinit`, outside this command.)

A run first claims the project's lifecycle lock. Another live run holding it is the only lock outcome that stops the run ("another lifecycle is already running"). A lock that cannot be evaluated — its files cannot be created or written, or the project id is not usable as a file name (for example, longer than the file names built from it allow) — is a warning on stderr, and the phases run unlocked.

Each phase runs in its own process group, so the phase deadline can signal it — and the phase command (`ghost reflect`, `ghost resolve`, `ghost supersede`) catches that signal and cancels its work, so each CLI harness it spawned, now in a process group of its own, is signalled through the harness's own Cancel before the phase exits. The escalation `phaseWatchdog` re-asks the group every 50ms through the 30-second grace period and force-kills whatever is still in it when the grace is up, so a phase that takes the signal and exits costs a moment rather than the whole grace, and only a group still inhabited at the end is signalled: the criterion is the GROUP, not the phase process, because a phase that does not wind down is reaped at once while a harness grandchild that ignored the signal can still be running. An empty group is never signalled, because by then its process group id names nothing in this run and could be reused by an unrelated group on a busy machine. The coordinator waits for that escalation at the end of every phase, before the next phase starts, so a group member that ignored a phase deadline's signal is swept rather than left running beside the next phase. This mechanism is Unix-only: on Windows there is no process group, the deadline kills the phase directly, and no second escalation runs. The tests that pin it end the group they spawn on their own teardown rather than relying on the escalation, because the grace period comes first and a run that finishes inside it would otherwise leave a phase and its harness behind.

Exit status: `ghost lifecycle` exits `1` when the run recorded a failure — a phase failed, reflect was skipped because no LLM backend is available (a project with no consolidatable memories or above the consolidation input limit is not a failure: the skip is a clean no-op), the run was interrupted before it finished its enabled phases, or the config could not be loaded — and `0` otherwise: every phase that ran succeeded, or the run was a clean no-op (another live run held the lock, no phase is enabled, or a signal arrived after the last phase had already finished). A phase turned off in the config is not a failure. The status matches the `lifecycle-last-failure` marker the run writes, so a script or supervisor can tell a failed run from a clean one; the Stop hook's detached spawn does not read it.

The coordinator itself catches SIGINT/SIGTERM for the length of its phase chain, exactly as the phase commands do, and on unix SIGHUP too unless it was started with SIGHUP ignored (`nohup ghost lifecycle ...` keeps running when its terminal closes). A signal aimed at its own pid — `kill <pid>`, Ctrl-C on a foreground run, a closed terminal or dropped SSH connection, or a supervisor stopping only that pid — cancels the phase in flight, which delivers the phase group's SIGTERM through the phase's Cancel, and the chain stops there rather than starting the next phase under a cancelled context. Before it releases the per-project lock and exits, the coordinator waits for the phase's group escalation to finish — a moment, since that escalation ends as soon as the group empties — so a group member that ignored the signal is not orphaned beside a claim that was already freed. That wait is the per-phase one above, not a final-only wait: each phase's escalation finishes before the chain goes on. The interruption is recorded as its own outcome rather than as a phase's failure: a phase the signal caught in flight is named, with `interrupted by SIGTERM while running <phase>` (the same text whichever signal reached the coordinator: it names the group SIGTERM the phase received) and the output it had printed, a signal that landed between phases names no phase and records `interrupted by SIGTERM before <next phase>` (a phase that never started is never blamed for work that never happened), and a chain that had already run every enabled phase records nothing, because nothing was cut short. The run writes the same `lifecycle-last-failure` marker — an interruption that names no phase and follows no earlier failure is written directly, since an empty failure list would otherwise read as a successful run and clear an earlier record, while one that follows an earlier failure is appended to that failure's cause so one marker carries both — and releases the lock before it exits, so the next session start raises the maintenance alert instead of leaving the phase running and writing behind a claim whose pid is already dead. A signal that lands before the first phase starts — while the coordinator reads its config, or reaps scratch — ends the run the same way once the step in progress returns, recorded as `interrupted by SIGTERM before <first phase>`, rather than holding the run there.

## Development builds: refusing a real store

`GHOST_DEV_FORBID_DATA_DIR` names data directories a build that is **not a
release** refuses to open. It exists because a development build opened against a
real store migrates it to the branch's schema, and the installed release then
refuses that store as "newer than this build" until a release catches up. The
protection used to be an instruction to set the data paths on every command, and
an instruction is not a mechanism — the case that broke was a malformed
environment export that left `XDG_DATA_HOME` pointing at the real store.

```bash
# In a development shell:
export GHOST_DEV_FORBID_DATA_DIR="$HOME/.local/share/ghost"
```

- **The value is a list** of data directories, separated by the platform's list
  separator (`:` on Unix and macOS, `;` on Windows). An empty entry is a
  separator, not a directory.
- **Name the data directory itself** — `$XDG_DATA_HOME/ghost`, or
  `~/.local/share/ghost` — not its parent. The match is equality, so a store
  nobody listed is never refused.
- **Both sides are canonicalized** before they are compared: made absolute, with
  symlinks resolved and a path that does not exist yet handled. A store reached
  through a symlinked home, named relatively, or written with a trailing
  separator is the same store, and refusing one spelling only would be a guard
  that works for the spelling its author tested. (`git describe --long` is what
  `make build` stamps for the same reason: without it, a local build on a clean
  tree at a tag describes as the bare tag, which reads as a published release and
  would switch the guard off for the one binary that is definitely not one.)
- **A release build ignores the variable entirely.** "Release" is read from the
  build's own version — the same semantic-version parser `ghost upgrade` orders
  releases with — so `dev`, a `git describe` stamp, a prerelease, and anything
  that is not a semantic version are all development builds, and `0.39.0` (with
  or without a leading `v`) is not. That is what makes the variable safe to
  export into a development shell: the same environment reaches the release Ghost
  those sessions use through their MCP integration, and that one keeps working
  against the real store.

The refusal happens **before** anything touches the file, so nothing is created,
migrated or backed up — including the pre-migration copy a schema change would
otherwise write beside the database. The error names both the variable and the
directory:

```console
$ XDG_DATA_HOME=/home/ada/.local/share ghost backup --out /tmp/snap.db
error: resolve data directory: GHOST_DEV_FORBID_DATA_DIR refuses to open the data directory /home/ada/.local/share/ghost: this build is "dev", which is not a release, and a development build migrates a store it opens. Run a released ghost against this directory, or unset GHOST_DEV_FORBID_DATA_DIR
$ echo $?
1
```

**Every path into the data directory honors it**, because the check runs where
the directory is *resolved* rather than at each command that opens a store. That
covers the CLI subcommands, `ghost mcp`, `ghost mcp init`, the read-only
`ghost export` and dry-run `ghost import` — and also the paths that only write
bookkeeping into the directory: the scratch root a lifecycle run reaps, the
lifecycle-failure marker a run writes or clears, the per-project start stamp, the
Obsidian mirror's pid file, and the marker read on every session start. Nothing
is created, migrated, written or deleted in a refused directory, and a command
that resolved nothing does not fall back to a raw name and write there anyway.

The Claude Code installer (`mcpinit.Run`) resolves the directory once, after its
settings pre-flight and before its first step, so a refusal stops it there: the
MCP server is not registered, no configuration file is written, and
`ghost mcp init --client claude` exits `1` instead of printing `Done!`. The two
steps that resolve the directory for real — the scratch root and the memory
import — both treat a failure as a best-effort warning when the run does reach
them (the harnesses fall back to the inherited temp dir, and a per-project
import failure is not fatal), so the guard is asked up front and only its
refusal is fatal. The codex, opencode and goose installers never resolve the
data directory — no scratch root, no memory import — so no refusal reaches
them, and a run that installs several clients continues past the Claude
installer's failure for that reason and exits `1` at the end.

Two paths behave differently, and both are deliberate:

- **The hook paths fail open.** A SessionStart/Stop hook, and the `ghost context`
  render opencode's plugin spawns, read the store and already answer every
  failure by rendering an empty block; a refused directory is one more such
  failure. The session is never blocked, no database is opened, and nothing is
  written beside it — so a development session simply has no context, while the
  release Ghost in the same session keeps serving the real store. A development
  build that is refused the store is not a broken session, it is the outcome the
  variable asked for.
- **`ghost mcp status` reports it.** The status report's job is to say what is
  wrong, so a refused directory appears as a failed line naming the variable,
  and the run exits non-zero — except under a plugin-managed install, where the
  report returns after naming the plugin and runs no store checks at all.

`ghost backup verify <file>` is the one command that reads nothing but the file
it was handed, so it resolves no data directory and has nothing to refuse.
