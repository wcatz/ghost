package memory

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// TestMigrateV33AddsProjectResolvedIndex runs the frozen v33 step directly so
// the index it adds is the one the capped union existence probe can seek, not
// one initSQL happened to create first.
func TestMigrateV33AddsProjectResolvedIndex(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "ghost.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(initSQL); err != nil {
		t.Fatalf("initSQL: %v", err)
	}
	if _, err := db.Exec(`DROP INDEX IF EXISTS idx_memories_project_resolved`); err != nil {
		t.Fatalf("drop index: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateV33(tx); err != nil {
		_ = tx.Rollback()
		t.Fatalf("migrateV33: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_memories_project_resolved'`).Scan(&name); err != nil {
		t.Fatalf("idx_memories_project_resolved missing after migrateV33: %v", err)
	}
	rows, err := db.Query(`EXPLAIN QUERY PLAN SELECT 1 FROM memories WHERE project_id = ? AND resolved_at IS NULL LIMIT 1`, "p")
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(plan, "\n"), "idx_memories_project_resolved") {
		t.Fatalf("existence probe does not seek idx_memories_project_resolved:\n%s", strings.Join(plan, "\n"))
	}
}
