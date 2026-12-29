package memory

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// seedScopedPassiveBucket writes n rows in one project, all carrying the same
// scope JSON, so a scope filter that excludes them must skip the bucket without
// reading its rows.
func seedScopedPassiveBucket(t *testing.T, n int, scope string) *Store {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "scope-passive.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "p0", "/p0", "p0"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	if _, err := db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at, scope)
		WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
		SELECT printf('bulk%06d', i), 'p0', 'fact', 'scoped row', 'manual', 0.5,
		       '2026-01-02 00:00:00', '2026-01-02 00:00:00', ?
		FROM seq`, n, scope); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	return st
}

// TestPassiveScopeExclusionDoesNotScanTheBucket pins that a scope which
// excludes every stored scope in the bucket stops both passive statements
// before the bucket scan: the key scan sees no rows and the engine's page reads
// do not grow with the bucket.
func TestPassiveScopeExclusionDoesNotScanTheBucket(t *testing.T) {
	const rows = 20000
	st := seedScopedPassiveBucket(t, rows, `{"environment":"dev"}`)
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	pol := SlicePolicy{Bucket: "p0", Order: OrderDecay, OverFetch: 45, ItemCap: 15}
	scope := map[string]string{"environment": "prod"}
	cols, err := passiveColumnsFor(st)
	if err != nil {
		t.Fatalf("passiveColumnsFor: %v", err)
	}

	req := passiveRequest("p0", pol)
	req.Now = now
	req.Scope = scope
	pagerReads(t, st.db, true)
	resetPassiveKeyScan()
	window, err := st.passiveWindow(context.Background(), req, pol, cols)
	if err != nil {
		t.Fatalf("passiveWindow: %v", err)
	}
	if len(window) != 0 {
		t.Fatalf("window = %d rows, want 0", len(window))
	}
	if visited := passiveKeyScanReads(); visited != 0 {
		t.Errorf("key scan visited %d rows, want 0", visited)
	}
	if pages := pagerReads(t, st.db, false); pages > 64 {
		t.Errorf("passiveWindow read %d pages over a %d-row excluded bucket; want <= 64", pages, rows)
	}

	pagerReads(t, st.db, true)
	eligible, excluded, capped, err := st.PassiveEligibleCount(context.Background(), pol, now, scope)
	if err != nil {
		t.Fatalf("PassiveEligibleCount: %v", err)
	}
	if eligible != 0 || excluded != 0 || capped {
		t.Errorf("PassiveEligibleCount = %d/%d capped=%v, want 0/0 capped=false", eligible, excluded, capped)
	}
	if pages := pagerReads(t, st.db, false); pages > 64 {
		t.Errorf("PassiveEligibleCount read %d pages over a %d-row excluded bucket; want <= 64", pages, rows)
	}
}

// TestPassiveScopeSummaryTracksWrites proves the scope summary is maintained by
// writes: an excluded bucket stays bounded-scan after writes, and a write that
// makes a row compatible makes it visible without scanning the excluded rows.
func TestPassiveScopeSummaryTracksWrites(t *testing.T) {
	const rows = 20000
	st := seedScopedPassiveBucket(t, rows, `{"environment":"dev"}`)
	ctx := context.Background()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	pol := SlicePolicy{Bucket: "p0", Order: OrderDecay, OverFetch: 45, ItemCap: 15}
	want := map[string]string{"environment": "prod"}
	cols, err := passiveColumnsFor(st)
	if err != nil {
		t.Fatalf("passiveColumnsFor: %v", err)
	}
	assertExcludedBounded := func() {
		t.Helper()
		req := passiveRequest("p0", pol)
		req.Now = now
		req.Scope = want
		pagerReads(t, st.db, true)
		resetPassiveKeyScan()
		window, err := st.passiveWindow(ctx, req, pol, cols)
		if err != nil {
			t.Fatalf("passiveWindow: %v", err)
		}
		if len(window) != 0 {
			t.Fatalf("window = %v, want none", idsOfMemories(window))
		}
		if visited := passiveKeyScanReads(); visited != 0 {
			t.Errorf("key scan visited %d rows, want 0", visited)
		}
		if pages := pagerReads(t, st.db, false); pages > 64 {
			t.Errorf("passiveWindow read %d pages over a %d-row excluded bucket; want <= 64", pages, rows)
		}
	}
	windowIDs := func(scope map[string]string) []string {
		t.Helper()
		req := passiveRequest("p0", pol)
		req.Now = now
		req.Scope = scope
		window, err := st.passiveWindow(ctx, req, pol, cols)
		if err != nil {
			t.Fatalf("passiveWindow: %v", err)
		}
		return idsOfMemories(window)
	}

	// Every stored scope is dev, so prod is excluded without scanning the bucket.
	assertExcludedBounded()

	// A scope update makes one row compatible and must be reflected immediately.
	if _, err := st.db.Exec(`UPDATE memories SET scope = '{"environment":"prod"}' WHERE id = 'bulk000001'`); err != nil {
		t.Fatalf("update scope: %v", err)
	}
	if got := windowIDs(want); fmt.Sprint(got) != "[bulk000001]" {
		t.Fatalf("after scope update window = %v, want [bulk000001]", got)
	}

	// Moving it back to dev makes the bucket excluded again; the summary must
	// drop the prod entry so the scan stays bounded.
	if _, err := st.db.Exec(`UPDATE memories SET scope = '{"environment":"dev"}' WHERE id = 'bulk000001'`); err != nil {
		t.Fatalf("revert scope: %v", err)
	}
	assertExcludedBounded()

	// An unscoped row matches every request and must become visible.
	if _, err := st.db.Exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
		VALUES ('plain', 'p0', 'fact', 'unscoped', 'manual', 0.6, '2026-01-02 00:00:00', '2026-01-02 00:00:00')`); err != nil {
		t.Fatalf("insert unscoped row: %v", err)
	}
	if got := windowIDs(want); fmt.Sprint(got) != "[plain]" {
		t.Fatalf("after unscoped insert window = %v, want [plain]", got)
	}

	// Moving the matching row to another project removes it from p0's window.
	if err := st.EnsureProject(ctx, "p1", "/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject p1: %v", err)
	}
	if _, err := st.db.Exec(`UPDATE memories SET project_id = 'p1' WHERE id = 'plain'`); err != nil {
		t.Fatalf("move project: %v", err)
	}
	assertExcludedBounded()

	// A fresh matching row that is then deleted must not leave a stale summary.
	if _, err := st.db.Exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at, scope)
		VALUES ('tmp', 'p0', 'fact', 'tmp', 'manual', 0.6, '2026-01-02 00:00:00', '2026-01-02 00:00:00', '{"environment":"prod"}')`); err != nil {
		t.Fatalf("insert matching row: %v", err)
	}
	if got := windowIDs(want); fmt.Sprint(got) != "[tmp]" {
		t.Fatalf("after matching insert window = %v, want [tmp]", got)
	}
	if _, err := st.db.Exec(`DELETE FROM memories WHERE id = 'tmp'`); err != nil {
		t.Fatalf("delete matching row: %v", err)
	}
	assertExcludedBounded()
}

// TestMigrateV33BackfillsScopeSummary upgrades a v32 store whose summary table
// and triggers are missing, and checks both the backfill and a later write.
func TestMigrateV33BackfillsScopeSummary(t *testing.T) {
	const rows = 20000
	dbPath := filepath.Join(t.TempDir(), "v32.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	if _, err := db.Exec(initSQL); err != nil {
		_ = db.Close()
		t.Fatalf("initSQL: %v", err)
	}
	stmts := []string{
		`INSERT INTO projects (id, path, name) VALUES ('p0', '/p0', 'p0')`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at, scope)
		WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
		SELECT printf('bulk%06d', i), 'p0', 'fact', 'scoped row', 'manual', 0.5,
		       '2026-01-02 00:00:00', '2026-01-02 00:00:00', '{"environment":"dev"}'
		FROM seq`, rows); err != nil {
		_ = db.Close()
		t.Fatalf("seed rows: %v", err)
	}
	for _, stmt := range []string{
		`DROP TRIGGER IF EXISTS memory_scope_counts_ai`,
		`DROP TRIGGER IF EXISTS memory_scope_counts_ad`,
		`DROP TRIGGER IF EXISTS memory_scope_counts_au`,
		`DROP TABLE IF EXISTS memory_scope_counts`,
		`PRAGMA user_version = 32`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	opened, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB v32: %v", err)
	}
	defer opened.Close() //nolint:errcheck

	st := NewStore(opened, nil)
	ctx := context.Background()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	pol := SlicePolicy{Bucket: "p0", Order: OrderDecay, OverFetch: 45, ItemCap: 15}
	req := passiveRequest("p0", pol)
	req.Now = now
	req.Scope = map[string]string{"environment": "prod"}
	cols, err := passiveColumnsFor(st)
	if err != nil {
		t.Fatalf("passiveColumnsFor: %v", err)
	}

	// The migrated/backfilled summary must rule the excluded bucket out before
	// scanning it.
	pagerReads(t, st.db, true)
	resetPassiveKeyScan()
	window, err := st.passiveWindow(ctx, req, pol, cols)
	if err != nil {
		t.Fatalf("passiveWindow: %v", err)
	}
	if len(window) != 0 {
		t.Fatalf("window = %v, want none", idsOfMemories(window))
	}
	if visited := passiveKeyScanReads(); visited != 0 {
		t.Errorf("key scan visited %d rows, want 0", visited)
	}
	if pages := pagerReads(t, st.db, false); pages > 64 {
		t.Errorf("passiveWindow read %d pages over a %d-row excluded bucket; want <= 64", pages, rows)
	}

	// A post-migration write must be tracked by the installed triggers.
	if _, err := opened.Exec(`UPDATE memories SET scope = '{"environment":"prod"}' WHERE id = 'bulk000001'`); err != nil {
		t.Fatalf("update scope after upgrade: %v", err)
	}
	window, err = st.passiveWindow(ctx, req, pol, cols)
	if err != nil {
		t.Fatalf("passiveWindow after update: %v", err)
	}
	if got := idsOfMemories(window); fmt.Sprint(got) != "[bulk000001]" {
		t.Fatalf("after upgrade update window = %v, want [bulk000001]", got)
	}
}

// TestPassiveScopeExclusionNarrowsMixedBucket proves an IncludeGlobal policy
// skips only the incompatible side: a project bucket whose stored scopes are all
// excluded must not be scanned, while compatible _global rows still return.
func TestPassiveScopeExclusionNarrowsMixedBucket(t *testing.T) {
	const projectRows = 20000
	st := seedScopedPassiveBucket(t, projectRows, `{"environment":"dev"}`)
	ctx := context.Background()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if err := st.EnsureProject(ctx, GlobalProjectID, GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	if _, err := st.db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at, scope)
		VALUES ('g1', '_global', 'fact', 'global prod', 'manual', 0.9, '2026-01-02 00:00:00', '2026-01-02 00:00:00', '{"environment":"prod"}')`); err != nil {
		t.Fatalf("insert global row: %v", err)
	}

	pol := SlicePolicy{Bucket: "p0", Order: OrderDecay, OverFetch: 45, ItemCap: 15, IncludeGlobal: true}
	scope := map[string]string{"environment": "prod"}
	cols, err := passiveColumnsFor(st)
	if err != nil {
		t.Fatalf("passiveColumnsFor: %v", err)
	}
	req := passiveRequest("p0", pol)
	req.Now = now
	req.Scope = scope

	pagerReads(t, st.db, true)
	resetPassiveKeyScan()
	window, err := st.passiveWindow(ctx, req, pol, cols)
	if err != nil {
		t.Fatalf("passiveWindow: %v", err)
	}
	if got := idsOfMemories(window); fmt.Sprint(got) != "[g1]" {
		t.Fatalf("window = %v, want [g1]", got)
	}
	if pages := pagerReads(t, st.db, false); pages > 128 {
		t.Errorf("passiveWindow read %d pages over a %d-row excluded project bucket; want <= 128", pages, projectRows)
	}

	pagerReads(t, st.db, true)
	eligible, excluded, capped, err := st.PassiveEligibleCount(ctx, pol, now, scope)
	if err != nil {
		t.Fatalf("PassiveEligibleCount: %v", err)
	}
	if eligible != 1 || excluded != 0 || capped {
		t.Errorf("PassiveEligibleCount = %d/%d capped=%v, want 1/0 capped=false", eligible, excluded, capped)
	}
	if pages := pagerReads(t, st.db, false); pages > 128 {
		t.Errorf("PassiveEligibleCount read %d pages over a %d-row excluded project bucket; want <= 128", pages, projectRows)
	}
}
