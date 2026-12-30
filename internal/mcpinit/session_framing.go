package mcpinit

import (
	"fmt"
	"strings"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

const (
	// clampedNameBytes is what an oversized project name is cut to, and
	// clampedHandleBytes the longest project_id handle printed in its place.
	clampedNameBytes   = 200
	clampedHandleBytes = 600

	// framingSlackBytes covers the Global header and its origin guidance, which
	// depend on rows that are not selected yet when the framing is measured.
	framingSlackBytes = 600
)

const sessionProjectArgTooLong = "No usable project_id is printed for this project: its stored name is too long to print here and no other handle for it can be printed. Ask the user which project_id to use."

// framingCut is what a compact block gives up so that its fixed text leaves
// room for the handoff. It works on whole fields and sections, never on the
// rendered bytes, so every «...» block stays closed.
type framingCut struct {
	clampName bool
	omitted   []string
}

func (c framingCut) notice() string {
	if len(c.omitted) == 0 {
		return ""
	}
	parts := make([]string, 0, len(c.omitted))
	for _, section := range c.omitted {
		tool := "ghost_project_context"
		switch section {
		case "Recent Decisions":
			tool = "ghost_decisions_list"
		case "Open Tasks":
			tool = "ghost_task_list"
		}
		parts = append(parts, fmt.Sprintf("%s omitted to keep this block under the host's output limit; use %s to read them", section, tool))
	}
	return fmt.Sprintf("(%s.)\n", strings.Join(parts, "; "))
}

// clampedProjectHeading is the heading name and project_id handle for a name
// too long to print. An empty handle means none is short enough.
func clampedProjectHeading(projectID, project, cwd string) (name, arg string) {
	name = assemble.Label(truncateUTF8(project, clampedNameBytes))
	for _, id := range []string{projectID, ""} {
		if arg = sessionProjectArg(id, cwd); arg != "" && len(arg) <= clampedHandleBytes {
			return name, arg
		}
	}
	return name, ""
}

// fitFraming shrinks the frame's fixed text on every session-start block,
// including one with no handoff. A long name or printed handle is clamped when
// the framing would leave no room for rows; whole sections go only when the
// framing alone would break the host's limit.
func fitFraming(projectID string, frame *sessionFrame) {
	worst := assemble.BucketTally{Withheld: 99999, RankedOut: 99999, ByteCut: 99999, PinnedCut: 99999}
	framing := func() int {
		tally := sessionTally{project: worst, globals: worst, cut: frame.cut}
		return framingSlackBytes + len(formatSessionContext(projectID, frame.project, nil, nil, frame.learned, frame.tasks, frame.decisions, frame.interactionCount, nil, tally, frame.cwd))
	}
	handleTooLong := false
	if _, withheld := memory.TokenGuardPlaceholder("project", frame.project); withheld {
		handleTooLong = len(sessionProjectArg(projectID, frame.cwd)) > clampedHandleBytes
	}
	oversized := len(frame.project) > clampedNameBytes || handleTooLong
	if oversized && (handleTooLong || framing() > sessionStartByteCap-frame.budgetReserve) {
		frame.cut.clampName = true
	}
	limit := SessionHostLimit - frame.budgetReserve
	if framing() > limit && frame.learned != "" {
		frame.learned = ""
		frame.cut.omitted = append(frame.cut.omitted, "Summary")
	}
	if framing() > limit && len(frame.decisions) > 0 {
		frame.decisions = nil
		frame.cut.omitted = append(frame.cut.omitted, "Recent Decisions")
	}
	if framing() > limit && len(frame.tasks) > 0 {
		frame.tasks = nil
		frame.cut.omitted = append(frame.cut.omitted, "Open Tasks")
	}
}

// shrinkSessionFraming drops one framing section so pinned memory rows can fit.
// It is used during response-fit give-way before cutting a reserved pinned row.
// A section is dropped only when doing so makes the measured block smaller; an
// omission notice can cost more than a short section it replaces.
func shrinkSessionFraming(frame *sessionFrame, measure func() int) bool {
	before := measure()
	try := func(apply func()) bool {
		saved := *frame
		savedOmitted := append([]string(nil), frame.cut.omitted...)
		apply()
		if measure() < before {
			return true
		}
		*frame = saved
		frame.cut.omitted = savedOmitted
		return false
	}
	if frame.learned != "" {
		if try(func() {
			frame.learned = ""
			frame.cut.omitted = append(frame.cut.omitted, "Summary")
		}) {
			return true
		}
	}
	if len(frame.decisions) > 0 {
		if try(func() {
			frame.decisions = nil
			frame.cut.omitted = append(frame.cut.omitted, "Recent Decisions")
		}) {
			return true
		}
	}
	if len(frame.tasks) > 0 {
		if try(func() {
			frame.tasks = nil
			frame.cut.omitted = append(frame.cut.omitted, "Open Tasks")
		}) {
			return true
		}
	}
	return false
}
