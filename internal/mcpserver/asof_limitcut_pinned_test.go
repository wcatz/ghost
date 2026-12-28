package mcpserver

import (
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
