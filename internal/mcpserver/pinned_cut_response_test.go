package mcpserver

import (
	"testing"

	assemble "github.com/wcatz/ghost/internal/assemble"
)

func TestPinnedCutCountedInNarrowProjectContextResult(t *testing.T) {
	res := assemble.Result{
		Items: []assemble.Item{
			{ID: "pin-00000", ProjectID: "vproj", Pinned: true},
			{ID: "pin-00001", ProjectID: "vproj", Pinned: true},
			{ID: "pin-00002", ProjectID: "vproj", Pinned: true},
			{ID: "pin-00003", ProjectID: "vproj", Pinned: true},
			{ID: "pin-00004", ProjectID: "vproj", Pinned: true},
		},
		Trace: &assemble.Trace{
			ProjectID: "vproj",
			PinnedCut: map[string]int{"vproj": 0},
		},
	}

	cutIDs := map[string]bool{"pin-00000": true, "pin-00001": true}
	narrowed := narrowProjectContextResult(res, cutIDs)

	if narrowed.Trace == nil {
		t.Fatal("expected trace to be non-nil after narrowing")
	}
	if narrowed.Trace.PinnedCut == nil {
		t.Fatal("expected PinnedCut to be non-nil")
	}
	if narrowed.Trace.PinnedCut["vproj"] != 2 {
		t.Errorf("expected PinnedCut[vproj] = 2, got %d", narrowed.Trace.PinnedCut["vproj"])
	}
	if len(narrowed.Trace.Decisions) != 2 {
		t.Errorf("expected 2 decisions, got %d: %v", len(narrowed.Trace.Decisions), narrowed.Trace.Decisions)
	}
	for _, d := range narrowed.Trace.Decisions {
		if d.Stage != assemble.StageResponseFit || d.Reason != assemble.ReasonBudgetDropped {
			t.Errorf("unexpected decision: stage=%s reason=%s", d.Stage, d.Reason)
		}
	}
}
