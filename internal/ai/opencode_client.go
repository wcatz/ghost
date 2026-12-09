package ai

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wcatz/ghost/internal/memory"
	_ "modernc.org/sqlite"
)

type OpenCodeClient struct {
	binary string

	model string
	// env is the base environment a child is built from instead of the
	// process environment, when set. An in-process caller that seeded a
	// credential into a scratch tree passes that tree's environment, so the
	// credential copy (which reads XDG_DATA_HOME) finds the seeded file
	// rather than whatever the process's own home holds. The harnessEnv
	// allowlist still filters it before anything reaches a child.
	env []string
}

const DefaultOpenCodeModel = "opencode/big-pickle"

// NewOpenCodeClient creates an OpenCodeClient that invokes `opencode` on PATH.
func NewOpenCodeClient() *OpenCodeClient {
	return NewOpenCodeClientWithBinary("opencode")
}

// NewOpenCodeClientWithBinary creates an OpenCodeClient that invokes the given
// binary path (absolute, or a name resolved from PATH).
func NewOpenCodeClientWithBinary(binary string) *OpenCodeClient {
	return &OpenCodeClient{binary: binary}
}

func NewOpenCodeClientWithBinaryAndModel(binary, model string) *OpenCodeClient {
	return &OpenCodeClient{binary: binary, model: model}
}

// NewOpenCodeClientWithEnv is NewOpenCodeClientWithBinaryAndModel plus the
// base environment a child is built from, instead of the process
// environment. A nil env keeps the process environment; a non-nil env,
// including an empty one, is used as-is so a caller can request an empty
// environment. An in-process caller that seeded an auth file into a
// scratch tree passes that tree's environment, so the child
// authenticates from the seeded file.
func NewOpenCodeClientWithEnv(binary, model string, env []string) *OpenCodeClient {
	var copied []string
	if env != nil {
		copied = make([]string, len(env))
		copy(copied, env)
	}
	return &OpenCodeClient{binary: binary, model: model, env: copied}
}

// baseEnv is the environment a child of this client is built from: the
// constructor-set one when given, the process environment otherwise.
func (c *OpenCodeClient) baseEnv() []string {
	if c.env != nil {
		return c.env
	}
	return os.Environ()
}

func (c *OpenCodeClient) Reflect(ctx context.Context, prompt string) (string, TokenUsage, error) {
	text, err := c.run(ctx, prompt)
	return text, TokenUsage{}, err
}

func (c *OpenCodeClient) Classify(ctx context.Context, systemPrompt, userContent string) (string, error) {
	return c.run(ctx, systemPrompt+"\n\n"+userContent)
}

func (c *OpenCodeClient) run(ctx context.Context, prompt string) (_ string, err error) {
	ctx, cancel := boundHarnessCall(ctx)
	defer cancel()
	defer func() { err = explainDefaultBound(ctx, err) }()

	major := c.majorVersion(ctx)
	model := c.model
	if model == "" {
		model = harnessEnvValue(c.baseEnv(), "GHOST_OPENCODE_MODEL")
	}
	if model == "" {
		model = DefaultOpenCodeModel
	}
	cmd, cleanup, err := c.subprocessEnv(ctx, openCodeInvocationArgs(major, model), openCodePolicyFor(major))
	if err != nil {
		return "", err
	}
	defer cleanup()

	cmd.Stdin = strings.NewReader(openCodeNoToolsPreamble + prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := runHarnessCommand(cmd); err != nil {

		if cause := ctx.Err(); cause != nil {
			return "", fmt.Errorf("opencode run: %w: %s: %w", err, harnessFailureOutput(stdout.String(), stderr.String()), cause)
		}

		return "", fmt.Errorf("opencode run: %w: %s", err, harnessFailureOutput(stdout.String(), stderr.String()))
	}
	return parseOpenCodeOutput(stdout.String())
}

var opencodeMajors sync.Map

type opencodeBinaryID struct {
	path    string
	size    int64
	modTime time.Time
}

func (c *OpenCodeClient) majorVersion(ctx context.Context) int {
	path, err := exec.LookPath(c.binary)
	if err != nil {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	id := opencodeBinaryID{path: path, size: info.Size(), modTime: info.ModTime()}
	if v, ok := opencodeMajors.Load(id); ok {
		return v.(int)
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	probe, release, err := harnessCommand(pctx, path, []string{"--version"}, c.baseEnv(), harnessOpencode)
	if err != nil {
		return 0
	}
	defer release()
	out, err := runHarnessCommandOutput(probe)
	if err != nil {
		return 0
	}
	major := OpencodeMajorVersion(string(out))
	if major <= 0 {
		return 0
	}
	opencodeMajors.Store(id, major)
	return major
}

func OpencodeMajorVersion(out string) int {
	for _, field := range strings.Fields(out) {
		field = strings.TrimPrefix(field, "v")
		major, _, ok := strings.Cut(field, ".")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(major); err == nil {
			return n
		}
	}
	return 0
}

func openCodeInvocationArgs(major int, model string) []string {
	if major >= 2 {
		return []string{"run", "--format", "json", "--standalone", "--title", ghostSessionTitle, "-m", model}
	}
	return []string{"run", "--format", "json", "--pure", "--title", ghostSessionTitle, "-m", model}
}

func openCodePolicyFor(major int) string {
	if major >= 2 {
		return openCodeAskConfig
	}
	return openCodeDenyConfig
}

const openCodeAskConfig = `{
  "$schema": "https://opencode.ai/config.json",
  "permission": {
    "*": "ask"
  },
  "mcp": {},
  "plugin": []
}`

const openCodeDenyConfig = `{
  "$schema": "https://opencode.ai/config.json",
  "permission": {
    "*": "deny",
    "mcp_*": "deny"
  },
  "tools": {
    "bash": false,
    "edit": false,
    "write": false,
    "read": false,
    "grep": false,
    "glob": false,
    "list": false,
    "patch": false,
    "webfetch": false,
    "task": false,
    "todowrite": false,
    "todoread": false
  },
  "mcp": {},
  "plugin": []
}`

func (c *OpenCodeClient) subprocessEnv(ctx context.Context, args []string, policy string) (*exec.Cmd, func(), error) {
	cmd, release, err := harnessCommand(ctx, c.binary, args, c.baseEnv(), harnessOpencode)
	if err != nil {
		return nil, nil, err
	}
	if err := configureOpenCodeIsolation(cmd, policy); err != nil {
		release()
		return nil, nil, err
	}
	return cmd, release, nil
}

func configureOpenCodeIsolation(cmd *exec.Cmd, policy string) error {
	if cmd.Dir == "" {
		return fmt.Errorf("opencode scratch directory is empty")
	}
	home := filepath.Join(cmd.Dir, "home")
	configDir := filepath.Join(cmd.Dir, "opencode-config")
	dataDir := filepath.Join(cmd.Dir, "opencode-data")
	cacheDir := filepath.Join(cmd.Dir, "opencode-cache")
	stateDir := filepath.Join(cmd.Dir, "opencode-state")
	runtimeDir := filepath.Join(cmd.Dir, "opencode-runtime")
	for _, dir := range []string{home, configDir, dataDir, cacheDir, stateDir, runtimeDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("opencode isolated dir %s: %w", dir, err)
		}
	}
	configPath := filepath.Join(configDir, "opencode.json")
	if err := os.WriteFile(configPath, []byte(policy), 0o600); err != nil {
		return fmt.Errorf("opencode isolated config: %w", err)
	}
	if err := copyOpenCodeAuth(cmd.Env, dataDir); err != nil {
		return err
	}

	env := cmd.Env
	for key, value := range map[string]string{
		"HOME":                            home,
		"USERPROFILE":                     home,
		"XDG_CONFIG_HOME":                 configDir,
		"XDG_DATA_HOME":                   dataDir,
		"XDG_CACHE_HOME":                  cacheDir,
		"XDG_STATE_HOME":                  stateDir,
		"XDG_RUNTIME_DIR":                 runtimeDir,
		"OPENCODE_CONFIG_DIR":             configDir,
		"OPENCODE_CONFIG":                 configPath,
		"OPENCODE_CONFIG_CONTENT":         policy,
		"OPENCODE_CLI_CONFIG_CONTENT":     policy,
		"OPENCODE_DISABLE_PROJECT_CONFIG": "1",
	} {
		env = setHarnessEnvValue(env, key, value)
	}
	cmd.Env = env
	return nil
}

func copyOpenCodeAuth(env []string, dataDir string) error {
	if harnessEnvValue(env, "OPENCODE_API_KEY") != "" {
		return nil
	}
	authDir := filepath.Join(dataDir, "opencode")
	if source := openCodeAuthSource(env); source != "" {
		contents, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("read opencode auth file: %w", err)
		}
		if err := os.MkdirAll(authDir, 0o700); err != nil {
			return fmt.Errorf("create opencode auth directory: %w", err)
		}
		if err := os.WriteFile(filepath.Join(authDir, "auth.json"), contents, 0o600); err != nil {
			return fmt.Errorf("copy opencode auth file: %w", err)
		}
	}
	if source := openCodeDBSource(env); source != "" {
		hadAuthTables, err := seedOpenCodeAuthDB(source, filepath.Join(authDir, "opencode.db"))
		if err != nil {
			if hadAuthTables {
				return err
			}
			fmt.Fprintf(os.Stderr, "opencode: skipped login database %s: %v (child will run without OpenCode v2 login)\n", source, err)
		}
	}
	return nil
}

// openCodeDataDirCandidates lists every directory an OpenCode install may
// keep its own data in, in the order the file login was always discovered:
// the XDG data home, then the home-relative roots, then the Windows roots.
func openCodeDataDirCandidates(env []string) []string {
	var dirs []string
	seen := make(map[string]bool)
	add := func(parts ...string) {
		if len(parts) == 0 || parts[0] == "" {
			return
		}
		path := filepath.Join(parts...)
		if !seen[path] {
			seen[path] = true
			dirs = append(dirs, path)
		}
	}

	if dataHome := harnessEnvValue(env, "XDG_DATA_HOME"); dataHome != "" {
		add(dataHome, "opencode")
	}
	for _, homeKey := range []string{"HOME", "USERPROFILE"} {
		if home := harnessEnvValue(env, homeKey); home != "" {
			add(home, ".local", "share", "opencode")
			add(home, ".config", "opencode")
			add(home, "Library", "Application Support", "opencode")
		}
	}
	for _, dataKey := range []string{"LOCALAPPDATA", "APPDATA"} {
		if dataHome := harnessEnvValue(env, dataKey); dataHome != "" {
			add(dataHome, "opencode")
		}
	}
	return dirs
}

func firstRegularFileIn(dirs []string, name string) string {
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func openCodeAuthSource(env []string) string {
	return firstRegularFileIn(openCodeDataDirCandidates(env), "auth.json")
}

func openCodeDBSource(env []string) string {
	return firstRegularFileIn(openCodeDataDirCandidates(env), "opencode.db")
}

// openCodeAuthTables lists the auth-table rows that cross into the isolated
// child: provider keys in credential and the account link in account,
// account_state and control_account. Session rows never cross.
var openCodeAuthTables = []string{"credential", "account", "account_state", "control_account"}

// openCodeBookkeepingTables lists tables whose rows are copied because OpenCode
// needs them to open a seeded database. No session rows are copied.
var openCodeBookkeepingTables = []string{"migration"}

// seedOpenCodeAuthDB creates a fresh database at dest from the source
// opencode.db, read read-only. It copies the schema of every source table,
// index, trigger and view (so the child sees the expected database shape), then
// copies rows only for auth tables and bookkeeping tables. Session rows never
// cross. A source that cannot be read is skipped. A source with no auth tables
// seeds nothing. On a seeding failure after auth tables are found, the partial
// database is removed.
func seedOpenCodeAuthDB(source, dest string) (bool, error) {
	src, err := sql.Open("sqlite", readOnlyAuthDBDSN(source))
	if err != nil {
		return false, fmt.Errorf("open opencode auth database: %w", err)
	}
	src.SetMaxOpenConns(1)
	defer func() { _ = src.Close() }()

	srcTx, err := src.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("read opencode auth database: %w", err)
	}
	defer func() { _ = srcTx.Rollback() }()

	present, err := authDBTablesPresent(srcTx)
	if err != nil {
		return false, fmt.Errorf("read opencode auth database: %w", err)
	}
	var carry []string
	for _, table := range openCodeAuthTables {
		if present[table] {
			carry = append(carry, table)
		}
	}
	hadAuthTables := len(carry) > 0
	if len(carry) == 0 {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return hadAuthTables, fmt.Errorf("create opencode auth directory: %w", err)
	}
	if info, err := os.Stat(dest); err == nil && info.IsDir() {
		return hadAuthTables, fmt.Errorf("seed opencode auth database: destination is a directory")
	}
	removeAuthDB(dest)
	cleanup := func() { removeAuthDB(dest) }

	dst, err := sql.Open("sqlite", writableAuthDBDSN(dest))
	if err != nil {
		return hadAuthTables, fmt.Errorf("create seeded opencode auth database: %w", err)
	}
	dst.SetMaxOpenConns(1)
	done := false
	defer func() {
		_ = dst.Close()
		if !done {
			cleanup()
		}
	}()

	tx, err := dst.Begin()
	if err != nil {
		return hadAuthTables, fmt.Errorf("begin seeded opencode auth database: %w", err)
	}
	if err := carrySourceSchemaObjects(srcTx, tx, "table"); err != nil {
		_ = tx.Rollback()
		return hadAuthTables, err
	}
	for _, table := range openCodeBookkeepingTables {
		if present[table] {
			if err := copyAuthTableRows(srcTx, tx, table, present["sqlite_sequence"]); err != nil {
				_ = tx.Rollback()
				return hadAuthTables, err
			}
		}
	}
	for _, table := range carry {
		if err := copyAuthTableRows(srcTx, tx, table, present["sqlite_sequence"]); err != nil {
			_ = tx.Rollback()
			return hadAuthTables, err
		}
	}
	if err := carrySourceSchemaObjects(srcTx, tx, "index", "trigger", "view"); err != nil {
		_ = tx.Rollback()
		return hadAuthTables, err
	}
	if err := tx.Commit(); err != nil {
		return hadAuthTables, fmt.Errorf("commit seeded opencode auth database: %w", err)
	}
	if err := dst.Close(); err != nil {
		return hadAuthTables, fmt.Errorf("close seeded opencode auth database: %w", err)
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		cleanup()
		return hadAuthTables, fmt.Errorf("set permissions on seeded opencode auth database: %w", err)
	}
	done = true
	return hadAuthTables, nil
}

func carrySourceSchemaObjects(src interface {
	Query(string, ...any) (*sql.Rows, error)
}, tx *sql.Tx, types ...string) error {
	for _, typ := range types {
		rows, err := src.Query(`SELECT name, sql FROM sqlite_master WHERE type = ? AND sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY name`, typ)
		if err != nil {
			return fmt.Errorf("read opencode %s schema: %w", typ, err)
		}
		var stmts []string
		for rows.Next() {
			var name, stmt string
			if err := rows.Scan(&name, &stmt); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan opencode %s schema: %w", typ, err)
			}
			stmts = append(stmts, name+"\x00"+stmt)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return fmt.Errorf("read opencode %s schema: %w", typ, err)
		}
		for _, entry := range stmts {
			parts := strings.SplitN(entry, "\x00", 2)
			name, stmt := parts[0], parts[1]
			if typ == "table" {
				var n int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil {
					return fmt.Errorf("check seeded opencode schema: %w", err)
				}
				if n > 0 {
					continue
				}
			}
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("create seeded opencode %s schema: %w", typ, err)
			}
		}
	}
	return nil
}

func copyAuthTableRows(src interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}, tx *sql.Tx, table string, hasSequence bool) error {
	cols, err := authDBColumns(src, table)
	if err != nil {
		return fmt.Errorf("read opencode %s columns: %w", table, err)
	}
	rows, err := readAuthDBRows(src, table, cols)
	if err != nil {
		return fmt.Errorf("read opencode %s rows: %w", table, err)
	}
	if err := insertAuthDBRows(tx, table, cols, rows); err != nil {
		return fmt.Errorf("seed opencode %s rows: %w", table, err)
	}
	if hasSequence {
		var seq int64
		err := src.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = ?`, table).Scan(&seq)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read opencode %s sequence: %w", table, err)
		}
		if _, err := tx.Exec(`DELETE FROM sqlite_sequence WHERE name = ?`, table); err != nil {
			return fmt.Errorf("seed opencode %s sequence: %w", table, err)
		}
		if _, err := tx.Exec(`INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)`, table, seq); err != nil {
			return fmt.Errorf("seed opencode %s sequence: %w", table, err)
		}
	}
	return nil
}

func authDBTablesPresent(src interface {
	Query(string, ...any) (*sql.Rows, error)
}) (map[string]bool, error) {
	rows, err := src.Query(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	present := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		present[name] = true
	}
	return present, rows.Err()
}

// authDBColumns returns the column names of table in declaration order.
func authDBColumns(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, table string) ([]string, error) {
	rows, err := db.Query(`PRAGMA table_info(` + quoteAuthDBIdent(table) + `)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols = append(cols, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("table has no columns")
	}
	return cols, nil
}

// readAuthDBRows reads every row of table as a slice of values in cols order.
func readAuthDBRows(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, table string, cols []string) ([][]any, error) {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteAuthDBIdent(c)
	}
	rows, err := db.Query(`SELECT ` + strings.Join(quoted, ", ") + ` FROM ` + quoteAuthDBIdent(table))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]any
	for rows.Next() {
		values := make([]any, len(cols))
		scan := make([]any, len(cols))
		for i := range values {
			scan[i] = &values[i]
		}
		if err := rows.Scan(scan...); err != nil {
			return nil, err
		}
		out = append(out, values)
	}
	return out, rows.Err()
}

// insertAuthDBRows writes rows into table inside tx.
func insertAuthDBRows(tx *sql.Tx, table string, cols []string, rows [][]any) error {
	quoted := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = quoteAuthDBIdent(c)
		placeholders[i] = "?"
	}
	stmt, err := tx.Prepare(`INSERT INTO ` + quoteAuthDBIdent(table) + ` (` + strings.Join(quoted, ", ") + `) VALUES (` + strings.Join(placeholders, ", ") + `)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, row := range rows {
		if _, err := stmt.Exec(row...); err != nil {
			return err
		}
	}
	return nil
}

// quoteAuthDBIdent quotes one identifier (a table or column name carried
// from the source schema) for interpolation into a statement.
func quoteAuthDBIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// removeAuthDB deletes the seeded database and its journal sidecars.
func removeAuthDB(dest string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(dest + suffix)
	}
}

// readOnlyAuthDBDSN opens source with mode=ro so seeding never writes to the
// user's database. The file: URI form is what makes modernc.org/sqlite
// honour the flag; the path is escaped so a '?' in it cannot corrupt the
// query.
func readOnlyAuthDBDSN(dbPath string) string {
	u := url.URL{
		Scheme:   "file",
		Opaque:   (&url.URL{Path: dbPath}).EscapedPath(),
		RawQuery: "mode=ro&_pragma=busy_timeout(1000)",
	}
	return u.String()
}

// writableAuthDBDSN is the file: URI for the seeded database Ghost creates.
func writableAuthDBDSN(dbPath string) string {
	u := url.URL{
		Scheme: "file",
		Opaque: (&url.URL{Path: dbPath}).EscapedPath(),
	}
	return u.String()
}

func harnessEnvValue(env []string, key string) string {
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(name, key) {
			return value
		}
	}
	return ""
}

func setHarnessEnvValue(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(name, key) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

var tempDirKeys = []string{"TMPDIR", "TMP", "TEMP"}

func isTempDirKey(kv string) bool {
	key, _, found := strings.Cut(kv, "=")
	if !found {
		return false
	}
	for _, candidate := range tempDirKeys {
		if strings.EqualFold(key, candidate) {
			return true
		}
	}
	return false
}

type opencodeEvent struct {
	Type string `json:"type"`
	Part struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"part"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

const openCodeNoToolsPreamble = "You have no tools in this session. Do not call any tool; answer directly in plain text. "

var maxOpencodeOutputLine = 64 << 20

func parseOpenCodeOutput(raw string) (string, error) {
	var sb strings.Builder
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), maxOpencodeOutputLine)
	for sc.Scan() {
		if len(strings.TrimSpace(string(sc.Bytes()))) == 0 {
			continue
		}
		var ev opencodeEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			return "", fmt.Errorf("opencode run: unparseable output line: %w", err)
		}
		if ev.Type == "error" {
			errType := ev.Error.Type
			if errType == "" {
				errType = "unknown"
			}
			if ev.Error.Message != "" {
				return "", fmt.Errorf("opencode run: error event %q: %s", errType, memory.RefusalArg("message", ev.Error.Message))
			}
			return "", fmt.Errorf("opencode run: error event %q", errType)
		}
		if ev.Type == "text" && ev.Part.Type == "text" {
			sb.WriteString(ev.Part.Text)
		}
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("opencode run: read output: %w", err)
	}
	return sb.String(), nil
}
