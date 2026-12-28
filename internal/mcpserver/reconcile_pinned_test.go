package mcpserver

import (
	"testing"

	"github.com/wcatz/ghost/internal/assemble"
)

func TestReconcileProjectContextPinnedLinesUpdatesPostCapCount(t *testing.T) {
	before := assemble.Result{
		Items: []assemble.Item{
			{ID: "a", ProjectID: "vproj", Pinned: true},
			{ID: "b", ProjectID: "vproj", Pinned: true},
		},
		Trace: &assemble.Trace{PinnedCut: map[string]int{"vproj": 2}},
	}
	text := "(2 pinned memories cut: the pinned rows alone exceed the cap, and the ones shown are the best-ranked of them. Call ghost_memories_list to see the rest.)\n"
	got := reconcileProjectContextPinnedLines(text, "vproj", before, map[string]bool{"a": true})
	want := "(3 pinned memories cut: the pinned rows alone exceed the cap, and the ones shown are the best-ranked of them. Call ghost_memories_list to see the rest.)\n"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
