package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestProjectContextBudgetsCarryPinnedReserves(t *testing.T) {
	if got := projectContextGlobalBudget(projectContextGlobalsCap).ReservePinnedByProject[memory.GlobalProjectID]; got != memory.PinnedGlobalCap {
		t.Errorf("global budget pinned reserve = %d, want %d", got, memory.PinnedGlobalCap)
	}
	if got := projectContextOwnBudget("vproj", 20).ReservePinnedByProject["vproj"]; got != memory.PinnedProjectCap {
		t.Errorf("own budget pinned reserve = %d, want %d", got, memory.PinnedProjectCap)
	}
	union := projectContextBudget("vproj", 20)
	if len(union.ReserveByProject) != 0 {
		t.Errorf("tool union should not carry a global floor reserve: %v", union.ReserveByProject)
	}
	resource := projectContextResourceBudget("vproj", 20)
	for proj, want := range map[string]int{"vproj": memory.PinnedProjectCap, memory.GlobalProjectID: memory.PinnedGlobalCap} {
		if got := resource.ReservePinnedByProject[proj]; got != want {
			t.Errorf("resource pinned reserve for %s = %d, want %d", proj, got, want)
		}
	}
	if resource.ReserveByProject[memory.GlobalProjectID] == 0 {
		t.Errorf("resource global floor reserve is missing: %v", resource.ReserveByProject)
	}
}

func TestProjectContextUnionPinnedRowBeatsUnpinnedGlobal(t *testing.T) {
	t.Run("limit one", func(t *testing.T) {
		st, db := newPinStore(t)
		insertPinRow(t, db, "only-pin", "vproj", "only pinned project rule", 0.9, true)
		insertPinRow(t, db, "global-low", "_global", "unpinned global row", 0.1, false)
		out, err := ProjectContextAt(context.Background(), st, "vproj", 1, pinCtxNow)
		if err != nil {
			t.Fatalf("ProjectContextAt: %v", err)
		}
		if !strings.Contains(out, "only-pin") {
			t.Errorf("limit 1 dropped the pinned project row for an unpinned global:\n%s", out)
		}
		if strings.Contains(out, "global-low") {
			t.Errorf("limit 1 kept the unpinned global over the pin:\n%s", out)
		}
	})
	t.Run("limit equals project cap", func(t *testing.T) {
		st, db := newPinStore(t)
		for i := 0; i < memory.PinnedProjectCap; i++ {
			insertPinRow(t, db, fmt.Sprintf("proj-pin-%02d", i), "vproj", fmt.Sprintf("project pin %02d", i), 0.9-float64(i)*0.01, true)
		}
		insertPinRow(t, db, "global-low", "_global", "unpinned global row", 0.1, false)
		out, err := ProjectContextAt(context.Background(), st, "vproj", memory.PinnedProjectCap, pinCtxNow)
		if err != nil {
			t.Fatalf("ProjectContextAt: %v", err)
		}
		shown := parseIDs(out)
		for i := 0; i < memory.PinnedProjectCap; i++ {
			id := fmt.Sprintf("proj-pin-%02d", i)
			if !shown[id] {
				t.Errorf("limit %d dropped project pin %s for an unpinned global:\n%s", memory.PinnedProjectCap, id, out)
			}
		}
		if strings.Contains(out, "global-low") {
			t.Errorf("limit %d kept the unpinned global over a project pin:\n%s", memory.PinnedProjectCap, out)
		}
	})
}
