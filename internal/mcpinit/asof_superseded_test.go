package mcpinit

import (
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

func TestHistoricalSessionItemsKeepsSupersededBy(t *testing.T) {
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
		{
			Memory: memory.Memory{
				ID:        "new1",
				ProjectID: "proj",
				Category:  "fact",
				Content:   "new fact",
				Scope:     map[string]string{},
				CreatedAt: "2026-09-02T00:00:00Z",
			},
		},
	}
	items, _, _ := historicalSessionItems(rows, "proj", nil, 10, asOf)
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if len(items[0].SupersededBy) != 1 || items[0].SupersededBy[0] != "new1" {
		t.Fatalf("SupersededBy = %v, want [new1]", items[0].SupersededBy)
	}
	if !strings.Contains(items[0].Line(), "superseded_by=`new1`") {
		t.Fatalf("Line() = %q, want superseded marker", items[0].Line())
	}
	if len(items[1].SupersededBy) != 0 {
		t.Fatalf("new row SupersededBy = %v, want empty", items[1].SupersededBy)
	}
}

func TestHistoricalSessionItemsOmitsOffPageSuperseder(t *testing.T) {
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
	items, _, _ := historicalSessionItems(rows, "proj", nil, 10, asOf)
	if len(items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(items))
	}
	if len(items[0].SupersededBy) != 0 {
		t.Fatalf("SupersededBy = %v, want empty when superseder is not in answer", items[0].SupersededBy)
	}
	if strings.Contains(items[0].Line(), "superseded_by=") || strings.Contains(items[0].Line(), "[superseded by a newer note]") {
		t.Fatalf("Line() = %q, want no superseded marker", items[0].Line())
	}
}
