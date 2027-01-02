package mcpserver

import (
	"strings"
	"testing"
	"time"
)

func TestProjectContextAsOfReportsUnparseableValidityStamp(t *testing.T) {
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	session, db := backdatedSession(t)
	bad := "not-a-date"
	insertHistoricalRow(t, db, "U1", "an unparseable validity row", nil, &bad, at)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      at.Add(24 * time.Hour).Format(time.RFC3339),
	}))
	if !strings.Contains(out, "an unparseable validity row") {
		t.Fatalf("the row with the unreadable stamp was not kept:\n%s", out)
	}
	want := "validity_unparseable: row U1 has a validity value Ghost cannot read"
	if !strings.Contains(out, want) {
		t.Fatalf("expected validity_unparseable note, got none:\n%s", out)
	}
	if !strings.Contains(out, "not-a-date") {
		t.Fatalf("the unreadable stamp value is missing:\n%s", out)
	}
}
