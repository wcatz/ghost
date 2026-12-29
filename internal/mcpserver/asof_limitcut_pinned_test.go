package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

func TestAsOfLimitCutDecisionsCountsPinned(t *testing.T) {
	live := []memory.AsOfRow{
		{Memory: memory.Memory{ID: "a", ProjectID: "vproj", Pinned: true}},
		{Memory: memory.Memory{ID: "b", ProjectID: "vproj", Pinned: true}},
		{Memory: memory.Memory{ID: "c", ProjectID: "vproj", Pinned: false}},
	}
	kept, decisions, pinnedCut := asOfLimitCutDecisions(live, 1)
	if len(kept) != 1 || kept[0].ID != "a" {
		t.Fatalf("kept=%v", kept)
	}
	if len(decisions) != 2 {
		t.Fatalf("decisions=%d", len(decisions))
	}
	if pinnedCut["vproj"] != 1 {
		t.Fatalf("pinnedCut=%v want vproj=1", pinnedCut)
	}
	for _, d := range decisions {
		if d.Stage != assemble.StageBudget || d.Reason != assemble.ReasonSliceBudget {
			t.Fatalf("decision=%+v", d)
		}
		if d.ID == "c" && d.Pinned {
			t.Fatalf("unpinned row marked pinned: %+v", d)
		}
		if d.ID == "b" && !d.Pinned {
			t.Fatalf("pinned row not marked pinned: %+v", d)
		}
		if d.ID != "b" && d.ID != "c" {
			t.Fatalf("unexpected id %s", d.ID)
		}
	}
}

func TestProjectContextAsOfLimitCutReportsPinnedCut(t *testing.T) {
	_, session := newValiditySession(t)
	for i := 0; i < 3; i++ {
		content := fmt.Sprintf("pinned rule %02d %s", i, strings.Repeat("x", 3000))
		id := saveValidityRow(t, session, content, map[string]any{"importance": 0.9})
		pin := callTool(t, session, "ghost_memory_pin", map[string]any{
			"project_id": "vproj", "memory_id": id, "pinned": true,
		})
		if pin.IsError {
			t.Fatalf("pin %s: %s", id, resultText(pin))
		}
	}
	const want = "(2 pinned memories cut: the pinned rows alone exceed the cap, and the ones shown are the best-ranked of them. Call ghost_memories_list to see the rest.)"
	regular := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"limit":      1,
	}))
	if !strings.Contains(regular, want) {
		t.Fatalf("present-tense answer does not report the pinned cut:\n%s", regular)
	}
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"limit":      1,
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	if !strings.Contains(out, want) {
		t.Fatalf("as_of answer does not report the pinned cut by limit:\n%s", out)
	}
	if got := countMemoryLines(out); got != 1 {
		t.Fatalf("as_of answer rendered %d memory rows, want 1:\n%s", got, out)
	}
}

func TestProjectContextAsOfLimitCutReportsGlobalPinnedCut(t *testing.T) {
	_, session := newValiditySession(t)
	for i := 0; i < 3; i++ {
		content := fmt.Sprintf("global pinned rule %02d %s", i, strings.Repeat("y", 3000))
		saved := callTool(t, session, "ghost_save_global", map[string]any{
			"content": content, "category": "fact", "importance": 0.9,
		})
		if saved.IsError {
			t.Fatalf("save global %d: %s", i, resultText(saved))
		}
		id, ok := extractID(resultText(saved))
		if !ok {
			t.Fatalf("save global %d carried no id: %q", i, resultText(saved))
		}
		pin := callTool(t, session, "ghost_memory_pin", map[string]any{
			"project_id": memory.GlobalProjectID, "memory_id": id, "pinned": true,
		})
		if pin.IsError {
			t.Fatalf("pin %s: %s", id, resultText(pin))
		}
	}
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"limit":      1,
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	const want = "(2 pinned global memories cut: the pinned rows alone exceed the cap, and the ones shown are the best-ranked of them. Call ghost_memories_list to see the rest.)"
	if !strings.Contains(out, want) {
		t.Fatalf("as_of answer does not report the global pinned cut by limit:\n%s", out)
	}
	if got := countMemoryLines(out); got != 1 {
		t.Fatalf("as_of answer rendered %d memory rows, want 1:\n%s", got, out)
	}
}

func TestProjectContextAsOfLimitCutDoesNotReportUnpinnedCut(t *testing.T) {
	_, session := newValiditySession(t)
	saveValidityRow(t, session, "plain rule 00", map[string]any{"importance": 0.9})
	saveValidityRow(t, session, "plain rule 01", map[string]any{"importance": 0.8})
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"limit":      1,
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	if strings.Contains(out, "pinned memories cut") || strings.Contains(out, "pinned global memories cut") {
		t.Fatalf("as_of answer reports a pinned cut when none was pinned:\n%s", out)
	}
}

func TestProjectContextAsOfLimitCutReportsMixedPinnedCutTruthfully(t *testing.T) {
	_, session := newValiditySession(t)
	unpinnedID := saveValidityRow(t, session, "unpinned preference "+strings.Repeat("z", 3000), map[string]any{
		"category":   "preference",
		"importance": 1.0,
	})
	pinnedID := saveValidityRow(t, session, "pinned fact "+strings.Repeat("w", 3000), map[string]any{
		"importance": 0.1,
	})
	pin := callTool(t, session, "ghost_memory_pin", map[string]any{
		"project_id": "vproj", "memory_id": pinnedID, "pinned": true,
	})
	if pin.IsError {
		t.Fatalf("pin %s: %s", pinnedID, resultText(pin))
	}
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"limit":      1,
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	if !strings.Contains(out, unpinnedID) {
		t.Fatalf("the higher-ranked unpinned row is not shown:\n%s", out)
	}
	if strings.Contains(out, pinnedID) {
		t.Fatalf("the lower-ranked pinned row was shown despite limit 1:\n%s", out)
	}
	if !strings.Contains(out, "1 pinned memories cut by the limit") {
		t.Fatalf("as_of answer does not report the pinned cut by the limit:\n%s", out)
	}
	if strings.Contains(out, "the pinned rows alone exceed the cap") ||
		strings.Contains(out, "the ones shown are the best-ranked of them") {
		t.Fatalf("as_of answer makes the present-tense pinned-cap claim:\n%s", out)
	}
}
