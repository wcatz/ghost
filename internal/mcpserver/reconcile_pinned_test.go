package mcpserver

import (
	"strings"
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

func TestReconcileInsertsPinnedLineWhenRenderCapCutsPinnedRow(t *testing.T) {
	before := assemble.Result{
		Items: []assemble.Item{
			{ID: "a", ProjectID: "vproj", Pinned: true},
			{ID: "b", ProjectID: "vproj", Pinned: true},
		},
		Trace: &assemble.Trace{},
	}
	text := "## Memories\n\n- row a\n- row b\n"
	got := reconcileProjectContextPinnedLines(text, "vproj", before, map[string]bool{"a": true})
	if !strings.Contains(got, "(1 pinned memories cut: the pinned rows alone exceed the cap") {
		t.Fatalf("missing inserted pinned-cut line:\n%s", got)
	}
}

func TestReconcileReplacesOwnPinnedLineWithFoldedLine(t *testing.T) {
	before := assemble.Result{
		Items: []assemble.Item{
			{ID: "a", ProjectID: "vproj", Pinned: true},
			{ID: "g", ProjectID: "_global"},
		},
		Trace: &assemble.Trace{PinnedCut: map[string]int{"vproj": 1}},
	}
	text := "## Memories\n\n- row a\n(1 pinned memories cut: the pinned rows alone exceed the cap, and the ones shown are the best-ranked of them. Call ghost_memories_list to see the rest.)\n\n## Global (applies to all projects)\n\n- row g\n"
	got := reconcileProjectContextPinnedLines(text, "vproj", before, map[string]bool{"a": true})
	if strings.Contains(got, "the ones shown are the best-ranked of them") {
		t.Fatalf("old own pinned line survived:\n%s", got)
	}
	if !strings.Contains(got, "(2 pinned memories cut: none of them is in the block above.") {
		t.Fatalf("folded pinned line missing:\n%s", got)
	}
}

func TestNarrowProjectContextResultMarksPinnedDecision(t *testing.T) {
	res := assemble.Result{
		Items: []assemble.Item{{ID: "a", ProjectID: "vproj", Pinned: true}},
		Trace: &assemble.Trace{},
	}
	got := narrowProjectContextResult(res, map[string]bool{"a": true})
	if len(got.Trace.Decisions) != 1 {
		t.Fatalf("decisions=%d want 1", len(got.Trace.Decisions))
	}
	if !got.Trace.Decisions[0].Pinned {
		t.Fatalf("pinned dropped decision not marked Pinned: %+v", got.Trace.Decisions[0])
	}
}

func TestFitNoticeOmitsPartialFragment(t *testing.T) {
	if got := fitNotice(1, "10 cut"); got != "" {
		t.Fatalf("fitNotice returned partial fragment %q", got)
	}
}
