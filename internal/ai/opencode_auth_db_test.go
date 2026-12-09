package ai

import (
	"bytes"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// writeV2AuthDB creates a fake OpenCode v2 store at path with the four auth
// tables plus session-side tables whose rows must never cross into the
// isolated child. The schema is deliberately minimal: the seeder is
// schema-agnostic, so any shape proves the boundary.
func writeV2AuthDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("create source auth db: %v", err)
	}
	stmts := []string{
		`CREATE TABLE credential (provider TEXT PRIMARY KEY, key TEXT NOT NULL, kind TEXT)`,
		`INSERT INTO credential VALUES ('opencode-go', 'sentinel-credential-key', 'api')`,
		`CREATE TABLE account (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO account VALUES ('account-1', 'sentinel-account')`,
		`CREATE TABLE account_state (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO account_state VALUES ('state-1', 'sentinel-state')`,
		`CREATE TABLE control_account (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO control_account VALUES ('ctl-1', 'sentinel-control')`,
		`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT, data TEXT)`,
		`INSERT INTO session VALUES ('ses-user', '[user session]', 'session-body-must-not-cross')`,
		`CREATE TABLE message (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO message VALUES ('msg-1', 'message-body-must-not-cross')`,
		`CREATE TABLE migration (name TEXT PRIMARY KEY, applied_at TEXT)`,
		`INSERT INTO migration VALUES ('0001_init', '2026-01-01')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			t.Fatalf("source db exec %q: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close source auth db: %v", err)
	}
}

// readDestTables lists every table name in a database file (excluding sqlite
// internals), sorted.
func readDestTables(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatalf("list seeded tables: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}
	return tables
}

func readDestScalar(t *testing.T, path, query string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	defer func() { _ = db.Close() }()
	var v string
	if err := db.QueryRow(query).Scan(&v); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return v
}

func readDestScalarCount(t *testing.T, path, query string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	defer func() { _ = db.Close() }()
	var v int
	if err := db.QueryRow(query).Scan(&v); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return v
}

// TestConfigureOpenCodeIsolationSeedsV2AuthDB pins the v2 login boundary:
// auth and migration rows cross, session rows do not, and the source database
// is read read-only.
func TestConfigureOpenCodeIsolationSeedsV2AuthDB(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sourceDB := filepath.Join(opencodeDir, "opencode.db")
	writeV2AuthDB(t, sourceDB)
	before, err := os.ReadFile(sourceDB)
	if err != nil {
		t.Fatalf("read source db before: %v", err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	seeded := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")
	if _, err := os.Stat(seeded); err != nil {
		t.Fatalf("seeded child opencode.db missing: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(seeded)
		if err != nil {
			t.Fatalf("stat seeded db: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("seeded db mode = %o, want 600", info.Mode().Perm())
		}
	}
	// Auth tables and their rows cross; session schema may exist for bootstrap
	// but session rows must not cross.
	gotTables := readDestTables(t, seeded)
	for _, need := range []string{"account", "account_state", "control_account", "credential"} {
		found := false
		for _, g := range gotTables {
			if g == need {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("seeded tables missing %q: %v", need, gotTables)
		}
	}
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM session`); got != 0 {
		t.Errorf("session rows = %d, want 0 (schema may cross, rows must not)", got)
	}
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM message`); got != 0 {
		t.Errorf("message rows = %d, want 0", got)
	}
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM migration`); got != 1 {
		t.Errorf("migration rows = %d, want 1", got)
	}
	if got := readDestScalar(t, seeded, `SELECT key FROM credential WHERE provider='opencode-go'`); got != "sentinel-credential-key" {
		t.Errorf("seeded credential key = %q, want the source row", got)
	}
	if got := readDestScalar(t, seeded, `SELECT data FROM account WHERE id='account-1'`); got != "sentinel-account" {
		t.Errorf("seeded account data = %q, want the source row", got)
	}
	if got := readDestScalar(t, seeded, `SELECT data FROM account_state WHERE id='state-1'`); got != "sentinel-state" {
		t.Errorf("seeded account_state data = %q, want the source row", got)
	}
	if got := readDestScalar(t, seeded, `SELECT data FROM control_account WHERE id='ctl-1'`); got != "sentinel-control" {
		t.Errorf("seeded control_account data = %q, want the source row", got)
	}
	after, err := os.ReadFile(sourceDB)
	if err != nil {
		t.Fatalf("read source db after: %v", err)
	}
	if string(after) != string(before) {
		t.Error("source opencode.db changed while seeding; the source must be read read-only")
	}
	// No auth.json was invented for a database-only login.
	if _, err := os.Stat(filepath.Join(dir, "opencode-data", "opencode", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("auth.json must not be synthesised from the v2 database (stat err=%v)", err)
	}
}

// TestConfigureOpenCodeIsolationCarriesAuthFileAndDB pins that carrying the
// database does not regress the file login: when both an auth.json and a v2
// database are present, both reach the isolated child byte for byte / row
// for row.
func TestConfigureOpenCodeIsolationCarriesAuthFileAndDB(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	auth := []byte(`{"opencode":{"type":"api","key":"test-only"}}`)
	if err := os.WriteFile(filepath.Join(opencodeDir, "auth.json"), auth, 0o600); err != nil {
		t.Fatal(err)
	}
	writeV2AuthDB(t, filepath.Join(opencodeDir, "opencode.db"))

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	gotAuth, err := os.ReadFile(filepath.Join(dir, "opencode-data", "opencode", "auth.json"))
	if err != nil {
		t.Fatalf("isolated auth file missing: %v", err)
	}
	if string(gotAuth) != string(auth) {
		t.Fatalf("isolated auth file = %q, want seeded auth", gotAuth)
	}
	seeded := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")
	if got := readDestScalar(t, seeded, `SELECT key FROM credential WHERE provider='opencode-go'`); got != "sentinel-credential-key" {
		t.Errorf("seeded credential key = %q, want the source row", got)
	}
}

// TestConfigureOpenCodeIsolationSkipsDBWhenAPIKeySet pins that an exported
// OPENCODE_API_KEY still short-circuits every file/database carry: the child
// authenticates from the variable and needs neither.
func TestConfigureOpenCodeIsolationSkipsDBWhenAPIKeySet(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeV2AuthDB(t, filepath.Join(opencodeDir, "opencode.db"))

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=opencode-key",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode-data", "opencode", "opencode.db")); !os.IsNotExist(err) {
		t.Errorf("child opencode.db must not be seeded when OPENCODE_API_KEY is set (stat err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode-data", "opencode", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("child auth.json must not be carried when OPENCODE_API_KEY is set (stat err=%v)", err)
	}
}

// TestConfigureOpenCodeIsolationSeedsSessionSchemaWithoutRows pins the v2
// bootstrap shape: session table schema may cross so a seeded non-empty DB is
// openable, but session rows must not cross.
func TestConfigureOpenCodeIsolationSeedsSessionSchemaWithoutRows(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(opencodeDir, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("create source db: %v", err)
	}
	stmts := []string{
		`CREATE TABLE credential (provider TEXT PRIMARY KEY, key TEXT NOT NULL)`,
		`INSERT INTO credential VALUES ('opencode-go', 'sentinel-credential-key')`,
		`CREATE TABLE account (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO account VALUES ('account-1', 'sentinel-account')`,
		`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT)`,
		`INSERT INTO session VALUES ('ses-user', 'private session title')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			t.Fatalf("source db exec %q: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close source db: %v", err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	seeded := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM session`); got != 0 {
		t.Errorf("session rows = %d, want 0", got)
	}
	if got := readDestScalar(t, seeded, `SELECT key FROM credential WHERE provider='opencode-go'`); got != "sentinel-credential-key" {
		t.Errorf("seeded credential key = %q, want source row", got)
	}
}

// TestConfigureOpenCodeIsolationRefusesSeedFailureWhenDBHasAuthTables pins
// that an auth.json does not suppress a seeding failure when the source
// database contains auth tables.
func TestConfigureOpenCodeIsolationRefusesSeedFailureWhenDBHasAuthTables(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	auth := []byte(`{"opencode":{"type":"api","key":"test-only"}}`)
	if err := os.WriteFile(filepath.Join(opencodeDir, "auth.json"), auth, 0o600); err != nil {
		t.Fatal(err)
	}
	writeV2AuthDB(t, filepath.Join(opencodeDir, "opencode.db"))

	dir := t.TempDir()
	// Pre-create the destination opencode.db path as a directory so seeding
	// fails inside seedOpenCodeAuthDB after isolation created its dirs.
	destDB := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")
	if err := os.MkdirAll(destDB, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	err := configureOpenCodeIsolation(cmd, openCodeAskConfig)
	if err == nil {
		t.Fatal("expected error when auth tables exist but seeding fails")
	}
	if runtime.GOOS == "windows" {
		t.Fatalf("expected seeding error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "begin seeded opencode auth database") && !strings.Contains(err.Error(), "commit seeded opencode auth database") && !strings.Contains(err.Error(), "create seeded opencode") && !strings.Contains(err.Error(), "seed opencode") && !strings.Contains(err.Error(), "opencode") {
		t.Fatalf("expected seeding error, got: %v", err)
	}
	// The MkdirAll failure from an early isolated-dir error would mention a different prefix; ensure it came from seeding / copyOpenCodeAuth.
	if strings.Contains(err.Error(), "opencode isolated dir") {
		t.Fatalf("error came from MkdirAll, not seeding: %v", err)
	}
}

// TestConfigureOpenCodeIsolationIgnoresStrayDBWhenAuthFilePresent pins the
// failure policy: a file at the database path that is not a database must
// not fail a call that already carries a working auth.json. Such a file can
// be left by another process (the version probe in the session-store test
// writes one), and the v1 file login stays valid regardless of it.
func TestConfigureOpenCodeIsolationIgnoresStrayDBWhenAuthFilePresent(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	auth := []byte(`{"opencode":{"type":"api","key":"test-only"}}`)
	if err := os.WriteFile(filepath.Join(opencodeDir, "auth.json"), auth, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opencodeDir, "opencode.db"), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation with a stray db: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "opencode-data", "opencode", "auth.json"))
	if err != nil {
		t.Fatalf("isolated auth file missing: %v", err)
	}
	if string(got) != string(auth) {
		t.Fatalf("isolated auth file = %q, want seeded auth", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode-data", "opencode", "opencode.db")); !os.IsNotExist(err) {
		t.Errorf("a stray non-database file must not be seeded (stat err=%v)", err)
	}
}

// TestConfigureOpenCodeIsolationSkipsStrayDBWithoutAuthFile pins that an
// unreadable/non-SQLite file at the database path is skipped and does not
// block isolation.
func TestConfigureOpenCodeIsolationSkipsStrayDBWithoutAuthFile(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opencodeDir, "opencode.db"), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = oldStderr }()
	cfgErr := configureOpenCodeIsolation(cmd, openCodeAskConfig)
	_ = w.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	_ = r.Close()
	if cfgErr != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", cfgErr)
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode-data", "opencode", "opencode.db")); !os.IsNotExist(err) {
		t.Fatalf("expected no seeded opencode.db, stat err=%v", err)
	}
	if !strings.Contains(buf.String(), "skipped login database") {
		t.Fatalf("expected warning, got %q", buf.String())
	}
}

// TestConfigureOpenCodeIsolationSeedsAutoIncrementSequence pins the carried
// sqlite_sequence state: a table declared AUTOINCREMENT already has its
// counter row in the child, and sqlite_sequence has no unique constraint, so
// seeding must UPDATE the existing row rather than INSERT a duplicate. A
// duplicate row would leave the child's next id off by the source's high
// watermark.
func TestConfigureOpenCodeIsolationTriggerDoesNotCopySessionRows(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(opencodeDir, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("create source db: %v", err)
	}
	stmts := []string{
		`CREATE TABLE credential (provider TEXT PRIMARY KEY, key TEXT NOT NULL)`,
		`CREATE TABLE account (id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE account_state (id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE control_account (id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT)`,
		`CREATE TRIGGER credential_ai AFTER INSERT ON credential BEGIN INSERT INTO session(id,title) VALUES(new.provider,'from-trigger'); END`,
		`INSERT INTO credential VALUES ('opencode-go', 'sentinel-credential-key')`,
		`INSERT INTO account VALUES ('account-1', 'sentinel-account')`,
		`INSERT INTO account_state VALUES ('state-1', 'sentinel-state')`,
		`INSERT INTO control_account VALUES ('ctl-1', 'sentinel-control')`,
		`DELETE FROM session`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			t.Fatalf("source db exec %q: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close source db: %v", err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	seeded := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM session`); got != 0 {
		t.Errorf("session rows = %d, want 0", got)
	}
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name='credential_ai'`); got != 1 {
		t.Errorf("trigger copied = %d, want 1", got)
	}
}

func TestConfigureOpenCodeIsolationSeedsFTS5SchemaWithoutRows(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(opencodeDir, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("create source db: %v", err)
	}
	stmts := []string{
		`CREATE VIRTUAL TABLE note_search USING fts5(title, body)`,
		`INSERT INTO note_search(title, body) VALUES ('hello', 'should not cross')`,
		`CREATE TABLE credential (provider TEXT PRIMARY KEY, key TEXT NOT NULL)`,
		`INSERT INTO credential VALUES ('opencode-go', 'sentinel-credential-key')`,
		`CREATE TABLE account (id TEXT PRIMARY KEY, data TEXT)`,
		`INSERT INTO account VALUES ('account-1', 'sentinel-account')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			t.Fatalf("source db exec %q: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close source db: %v", err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	seeded := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM note_search`); got != 0 {
		t.Errorf("fts rows = %d, want 0", got)
	}
	if got := readDestScalarCount(t, seeded, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='note_search'`); got != 1 {
		t.Errorf("virtual table present = %d, want 1", got)
	}
	if got := readDestScalar(t, seeded, `SELECT key FROM credential WHERE provider='opencode-go'`); got != "sentinel-credential-key" {
		t.Errorf("seeded credential = %q", got)
	}
}

func TestConfigureOpenCodeIsolationSeedsAutoIncrementSequence(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(opencodeDir, "opencode.db"))
	if err != nil {
		t.Fatalf("create source db: %v", err)
	}
	stmts := []string{
		`CREATE TABLE credential (id INTEGER PRIMARY KEY AUTOINCREMENT, provider TEXT, key TEXT)`,
		`INSERT INTO credential (provider, key) VALUES ('opencode-go', 'sentinel-credential-key')`,
		`INSERT INTO credential (provider, key) VALUES ('other', 'other-key')`,
		`DELETE FROM credential WHERE provider = 'other'`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			t.Fatalf("source db exec %q: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close source db: %v", err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	seeded := filepath.Join(dir, "opencode-data", "opencode", "opencode.db")

	// One counter row for the carried table, carrying the source's value.
	db2, err := sql.Open("sqlite", "file:"+seeded+"?mode=ro")
	if err != nil {
		t.Fatalf("open seeded db: %v", err)
	}
	defer func() { _ = db2.Close() }()
	var count int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM sqlite_sequence WHERE name = 'credential'`).Scan(&count); err != nil {
		t.Fatalf("count seeded sequence rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("sqlite_sequence rows for credential = %d, want exactly 1 (no duplicate from seeding)", count)
	}
	var seq int64
	if err := db2.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'credential'`).Scan(&seq); err != nil {
		t.Fatalf("read seeded sequence: %v", err)
	}
	if seq != 2 {
		t.Errorf("seeded sequence for credential = %d, want 2 (the source's AUTOINCREMENT high watermark)", seq)
	}
	if got := readDestScalar(t, seeded, `SELECT key FROM credential WHERE provider='opencode-go'`); got != "sentinel-credential-key" {
		t.Errorf("seeded credential key = %q, want the source row", got)
	}
}

// TestConfigureOpenCodeIsolationIgnoresSessionOnlyDB pins the V1 shape: a
// database with no auth tables (only the session store) seeds nothing, so the
// child creates its own store as before.
func TestConfigureOpenCodeIsolationIgnoresSessionOnlyDB(t *testing.T) {
	sourceRoot := t.TempDir()
	opencodeDir := filepath.Join(sourceRoot, "opencode")
	if err := os.MkdirAll(opencodeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(opencodeDir, "opencode.db"))
	if err != nil {
		t.Fatalf("create session-only db: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT)`); err != nil {
		_ = db.Close()
		t.Fatalf("create session table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close session-only db: %v", err)
	}

	dir := t.TempDir()
	cmd := &exec.Cmd{Dir: dir, Env: []string{
		"XDG_DATA_HOME=" + sourceRoot,
		"HOME=" + filepath.Join(sourceRoot, "home"),
		"OPENCODE_API_KEY=",
	}}
	if err := configureOpenCodeIsolation(cmd, openCodeAskConfig); err != nil {
		t.Fatalf("configureOpenCodeIsolation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode-data", "opencode", "opencode.db")); !os.IsNotExist(err) {
		t.Errorf("child opencode.db must not be seeded from a session-only database (stat err=%v)", err)
	}
}
