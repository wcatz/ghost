package mcpinit

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestShrinkSessionFramingRejectsGrowingNotice keeps give-way from dropping a
// short framing section when the omission notice it adds makes the block
// larger; dropping a long section still gives way.
func TestShrinkSessionFramingRejectsGrowingNotice(t *testing.T) {
	frameMeasure := func(frame *sessionFrame) int {
		return len(formatSessionContext("preserve", frame.project, nil, nil, frame.learned, frame.tasks, frame.decisions, frame.interactionCount, nil, sessionTally{cut: frame.cut}, frame.cwd))
	}

	short := &sessionFrame{project: "reserveproj", learned: "short"}
	if shrinkSessionFraming(short, func() int { return frameMeasure(short) }) {
		t.Fatal("shrinkSessionFraming dropped a short summary whose omission notice makes the block larger")
	}
	if short.learned != "short" || len(short.cut.omitted) != 0 {
		t.Fatalf("rejected give-way left frame changed: learned=%q omitted=%v", short.learned, short.cut.omitted)
	}

	long := &sessionFrame{project: "reserveproj", learned: strings.Repeat("long summary detail ", 20)}
	if !shrinkSessionFraming(long, func() int { return frameMeasure(long) }) {
		t.Fatal("shrinkSessionFraming kept a long summary that makes the block larger")
	}
	if long.learned != "" || len(long.cut.omitted) != 1 || long.cut.omitted[0] != "Summary" {
		t.Fatalf("long summary give-way left learned=%q omitted=%v", long.learned, long.cut.omitted)
	}
}

// TestHistoricalSessionFitBudgetReservesPinnedProjectBucket verifies the
// historical session-start fit reserves the resolved project bucket alongside
// the global bucket, while empty and _global project ids reserve global only.
func TestHistoricalSessionFitBudgetReservesPinnedProjectBucket(t *testing.T) {
	for _, tc := range []struct {
		projectID   string
		wantProject bool
	}{
		{"p1", true},
		{"_global", false},
		{"", false},
	} {
		b := historicalSessionFitBudget(tc.projectID)
		if b.ReserveByProject[memory.GlobalProjectID] != 1 {
			t.Errorf("%q: ReserveByProject = %v, want one global floor row", tc.projectID, b.ReserveByProject)
		}
		if b.ReservePinnedByProject[memory.GlobalProjectID] != globalsCap {
			t.Errorf("%q: global pinned reserve = %d, want %d", tc.projectID, b.ReservePinnedByProject[memory.GlobalProjectID], globalsCap)
		}
		if tc.wantProject {
			if got := b.ReservePinnedByProject[tc.projectID]; got != sessionMemoriesCap {
				t.Errorf("%q: project pinned reserve = %d, want %d", tc.projectID, got, sessionMemoriesCap)
			}
		} else if len(b.ReservePinnedByProject) != 1 {
			t.Errorf("%q: ReservePinnedByProject = %v, want global only", tc.projectID, b.ReservePinnedByProject)
		}
	}
}
