package memory

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenDBEnsuresProjectResolvedIndex verifies OpenDB creates the post-migration
// per-project resolved-row index on an existing v32 database without requiring a
// schema version bump, and that the capped union existence probe seeks it.
func TestOpenDBEnsuresProjectResolvedIndex(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ghost.db")
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	if _, err := raw.Exec(initSQL); err != nil {
		_ = raw.Close()
		t.Fatalf("initSQL: %v", err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 32; DROP INDEX IF EXISTS idx_memories_project_resolved`); err != nil {
		_ = raw.Close()
		t.Fatalf("drop index: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	db, err := OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var name string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_memories_project_resolved'`).Scan(&name); err != nil {
		t.Fatalf("idx_memories_project_resolved missing after OpenDB: %v", err)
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
