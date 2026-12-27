package mcpserver

import (
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

func TestAsOfMemoryLinesKeepsSupersededBy(t *testing.T) {
	asOf := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	rows := []memory.AsOfRow{
		{
			Memory: memory.Memory{
				ID:        "old1",
				ProjectID: "proj",
				Category:  "fact",
				Content:   "old fact",
				Scope:     map[string]string{},
				CreatedAt: "2026-09-01T00:00:00Z",
			},
			SupersededBy: "new1",
		},
	}
	lines := asOfMemoryLines(rows, &asOf)
	if len(lines) != 1 {
		t.Fatalf("len(lines) = %d, want 1", len(lines))
	}
	if !strings.Contains(lines[0], "superseded_by=`new1`") {
		t.Fatalf("line = %q, want superseded_by marker", lines[0])
	}
	if !strings.Contains(lines[0], assemble.SupersededMarker) {
		t.Fatalf("line = %q, want superseded marker text", lines[0])
	}
}
