package mcpinit

import (
	"fmt"
	"strings"

	"github.com/wcatz/ghost/internal/assemble"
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
	return fmt.Sprintf("(%s omitted to keep this block under the host's output limit; use ghost_project_context to read them.)\n",
		strings.Join(c.omitted, ", "))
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

// fitFraming shrinks the frame's fixed text for a block that follows a handoff.
// A long name is clamped when the framing would leave no room for rows; whole
// sections go only when the framing alone would break the host's limit.
func fitFraming(projectID string, frame *sessionFrame) {
	if frame.budgetReserve == 0 {
		return
	}
	worst := assemble.BucketTally{Withheld: 99999, RankedOut: 99999, ByteCut: 99999, PinnedCut: 99999}
	framing := func() int {
		tally := sessionTally{project: worst, globals: worst, cut: frame.cut}
		return framingSlackBytes + len(formatSessionContext(projectID, frame.project, nil, nil, frame.learned, frame.tasks, frame.decisions, frame.interactionCount, nil, tally, frame.cwd))
	}
	if len(frame.project) > clampedNameBytes && framing() > sessionStartByteCap-frame.budgetReserve {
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
