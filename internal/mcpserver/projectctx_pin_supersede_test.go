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
	insertPinRow(t, db, "old-pinned", "vproj", "deploy target is alpha cluster", 0.9, true)
	insertPinRow(t, db, "new-row", "vproj", "deploy target is beta cluster", 0.1, false)
	insertPinRow(t, db, "pin-c", "vproj", "another standing rule", 0.95, true)
	insertPinRow(t, db, "pin-d", "vproj", "one more standing rule", 0.94, true)
	insertPinRow(t, db, "pin-e", "vproj", "third standing rule", 0.93, true)
	if err := st.CreateLink(context.Background(), "new-row", "old-pinned", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 4, pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if !strings.Contains(out, "new-row") {
		t.Errorf("unpinned superseder new-row was dropped:\n%s", out)
	}
	if strings.Contains(out, "old-pinned") && !strings.Contains(out, "[superseded by a newer note]") && !strings.Contains(out, "superseded_by=") {
		t.Errorf("old-pinned is shown as current while its superseder is present:\n%s", out)
	}
	if !strings.Contains(out, "cut by the limit") {
		t.Errorf("cut superseded pin was not reported:\n%s", out)
	}
}
