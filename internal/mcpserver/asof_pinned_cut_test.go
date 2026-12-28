package mcpserver

import (
	"fmt"
	"strings"
	"testing"
)

func TestProjectContextAsOfPinnedCutReported(t *testing.T) {
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	// Seed enough long pinned rows to overflow the response cap.
	for i := 0; i < 20; i++ {
		content := fmt.Sprintf("pinned row %02d %s", i, strings.Repeat(fmt.Sprintf("p%02d ", i), 220))
		id := saveValidityRow(t, session, content, map[string]any{"importance": 0.2})
		pin := callTool(t, session, "ghost_memory_pin", map[string]any{"project_id": "vproj", "memory_id": id, "pinned": true})
		if pin.IsError {
			t.Fatalf("pin %s: %s", id, resultText(pin))
		}
	}
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	// The as-of path must mark pinned rows so the response cap reports pinned cuts.
	if !strings.Contains(out, "unpinned rows first") && !strings.Contains(out, "cut rows was pinned") && !strings.Contains(out, "cut rows were pinned") {
		t.Fatalf("expected pinned cut notice in as-of response, got:\n%s", out)
	}
}
