package mcpserver

import (
	"strings"
	"testing"
	"time"
)

func TestSearchAsOfMarksSupersededRow(t *testing.T) {
	srv, session := newCapSession(t)
	oldID := saveMemoryID(t, session, "test-project", "old deploy note zebra", 0.8)
	newID := saveMemoryID(t, session, "test-project", "new deploy note zebra", 0.7)
	linkSupersedes(t, srv, newID, oldID)

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_memory_search", map[string]any{
		"project_id": "test-project",
		"query":      "zebra",
		"as_of":      asOf,
		"limit":      10,
	}))

	oldLine := lineForID(out, oldID)
	if oldLine == "" {
		t.Fatalf("old row missing from search answer:\n%s", out)
	}
	newLine := lineForID(out, newID)
	if newLine == "" {
		t.Fatalf("new row missing from search answer:\n%s", out)
	}
	if !strings.Contains(oldLine, "[superseded by a newer note]") {
		t.Fatalf("old row missing superseded marker:\n%s", out)
	}
	if !strings.Contains(oldLine, "superseded_by=`"+newID+"`") {
		t.Fatalf("old row missing superseded_by:\n%s", out)
	}
	if strings.Contains(newLine, "superseded_by=") || strings.Contains(newLine, "[superseded by a newer note]") {
		t.Fatalf("new row should not be marked superseded:\n%s", out)
	}
	if strings.Index(out, newLine) > strings.Index(out, oldLine) {
		t.Fatalf("superseder should appear before superseded row:\n%s", out)
	}
}
