package mcpserver

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

func insertPinRow(t *testing.T, db *sql.DB, id, project, content string, importance float64, pinned bool) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
		VALUES (?, ?, 'fact', ?, 'mcp', ?, ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
		id, project, content, importance, pinned); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}

func TestProjectContextSupersededPinKeepsItsMarker(t *testing.T) {
	st, db := newPinStore(t)
	insertPinRow(t, db, "pin-a", "vproj", "standing rule a", 0.99, true)
	insertPinRow(t, db, "pin-b", "vproj", "standing rule b", 0.98, true)
	insertPinRow(t, db, "pin-c", "vproj", "standing rule c", 0.97, true)
	insertPinRow(t, db, "pin-d", "vproj", "standing rule d", 0.96, true)
	insertPinRow(t, db, "old-pinned", "vproj", "deploy target is alpha cluster", 0.5, true)
	insertPinRow(t, db, "new-row", "vproj", "deploy target is beta cluster", 0.1, false)
	if err := st.CreateLink(context.Background(), "new-row", "old-pinned", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 4, pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if !strings.Contains(out, "new-row") {
		t.Errorf("superseder new-row was dropped:\n%s", out)
	}
	if strings.Contains(out, "old-pinned") && !strings.Contains(out, "[superseded by a newer note]") && !strings.Contains(out, "superseded_by=") {
		t.Errorf("old-pinned is shown as current while its superseder is present:\n%s", out)
	}
}
