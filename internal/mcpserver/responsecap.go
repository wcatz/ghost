package mcpserver

import (
	"fmt"
	"strings"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

type responsePart struct {
	text     string
	cuttable bool
	pinned   bool
	// global marks a `_global` row. The render cap cuts in-cap pinned globals
	// after in-cap pinned project rows, but cuts out-of-cap pinned globals (beyond
	// memory.PinnedGlobalCap) before in-cap pinned project rows so per-bucket caps win.
	global  bool
	section int
	// cutNote follows the cut notice when this part is cut, and is measured
	// with it. While every cut part carries one, the caller's advice about
	// listing rows is left out.
	cutNote string
	// limitAdvice replaces that advice when this part would fit at the smallest
	// limit: beside lowerFloor, the bytes the caller measured the rest of that
	// answer to be. A lowerFloor of zero means not measured, and nothing is
	// offered.
	limitAdvice string
	lowerFloor  int
	// dropSole allows this part to be cut even when it is the only cuttable
	// row left. Without it a sole oversized row is kept whole so the caller
	// still receives the one row it asked for.
	dropSole bool
	// itemID identifies the memory row this part renders, when it is one, so a
	// render-level cut can be recorded as a response-fit drop.
	itemID string
}

func capResponseParts(parts []responsePart, budget int, advice string) (string, int) {
	text, cut, _ := capResponsePartsTracked(parts, budget, advice, 0, 0)
	return text, cut
}

// fitNotice returns the first candidate that fits in room bytes, or "" when
// none fits whole. It never returns a partial notice fragment.
func fitNotice(room int, candidates ...string) string {
	if room <= 0 {
		return ""
	}
	for _, c := range candidates {
		if c != "" && len(c) <= room {
			return c
		}
	}
	return ""
}

func cutNoticeVerb(cut int) string {
	if cut == 1 {
		return "row was"
	}
	return "rows were"
}

func pinnedCutVerb(pinned int) string {
	if pinned == 1 {
		return "was"
	}
	return "were"
}

func writeNoticeAdvice(b *strings.Builder, advice string) {
	if advice != "" {
		b.WriteString(". ")
		b.WriteString(advice)
	} else {
		b.WriteString(".")
	}
	b.WriteString(")\n")
}

func compactCutNotice(cut, pinnedCut, budget int, withBudget bool, cutNotes, advice string) string {
	var b strings.Builder
	if withBudget {
		fmt.Fprintf(&b, "\n(%d %s cut to stay within the %d-byte response budget", cut, cutNoticeVerb(cut), budget)
	} else {
		fmt.Fprintf(&b, "\n(%d %s cut", cut, cutNoticeVerb(cut))
	}
	writeNoticeAdvice(&b, advice)
	if pinnedCut > 0 {
		fmt.Fprintf(&b, "(%d of the cut rows %s pinned.)\n", pinnedCut, pinnedCutVerb(pinnedCut))
	}
	b.WriteString(cutNotes)
	return b.String()
}

func compactKeptRowNotice(cut, pinnedCut, budget int, withBudget bool, cutNotes, advice string) string {
	var b strings.Builder
	if withBudget {
		fmt.Fprintf(&b, "\n(%d %s cut; one row is kept within the %d-byte response budget", cut, cutNoticeVerb(cut), budget)
	} else {
		fmt.Fprintf(&b, "\n(%d %s cut; one row is kept", cut, cutNoticeVerb(cut))
	}
	writeNoticeAdvice(&b, advice)
	if pinnedCut > 0 {
		fmt.Fprintf(&b, "(%d of the cut rows %s pinned.)\n", pinnedCut, pinnedCutVerb(pinnedCut))
	}
	b.WriteString(cutNotes)
	return b.String()
}

func noticeCandidates(full string, compact func(withBudget bool, cutNotes, advice string) string, budget int, cutNotes, advice string) []string {
	return []string{
		full,
		compact(true, cutNotes, advice),
		compact(false, cutNotes, advice),
	}
}

func capResponsePartsTracked(parts []responsePart, budget int, advice string, extraCut, extraPinnedCut int) (string, int, []bool) {
	text, cut, cutSet, _ := capResponsePartsTrackedWithNotice(parts, budget, advice, extraCut, extraPinnedCut, 0)
	return text, cut, cutSet
}

func splitPinnedByCap(pinned []int, cap int) (inCap, outCap []int) {
	if len(pinned) > cap {
		return pinned[:cap], pinned[cap:]
	}
	return pinned, nil
}

// responseCapCutOrder returns cuttable part indices in the order they should be
// cut: unpinned, then out-of-cap project pins, then out-of-cap global pins, then
// in-cap project pins, then in-cap global pins. Each bucket is cut from the end
// so the highest-ranked/earliest rows survive.
func responseCapCutOrder(unpinned, inCapProject, outCapProject, inCapGlobal, outCapGlobal []int) []int {
	order := make([]int, 0, len(unpinned)+len(inCapProject)+len(outCapProject)+len(inCapGlobal)+len(outCapGlobal))
	for i := len(unpinned) - 1; i >= 0; i-- {
		order = append(order, unpinned[i])
	}
	for i := len(outCapProject) - 1; i >= 0; i-- {
		order = append(order, outCapProject[i])
	}
	for i := len(outCapGlobal) - 1; i >= 0; i-- {
		order = append(order, outCapGlobal[i])
	}
	for i := len(inCapProject) - 1; i >= 0; i-- {
		order = append(order, inCapProject[i])
	}
	for i := len(inCapGlobal) - 1; i >= 0; i-- {
		order = append(order, inCapGlobal[i])
	}
	return order
}

// asOfCutPick returns the index in rendered of the next row to drop when the
// as_of render-cap cut needs to be attributed. It uses the same cut order as
// capResponsePartsTrackedWithNotice: unpinned, then out-of-cap project pins,
// then out-of-cap global pins, then in-cap project pins, then in-cap global
// pins (each bucket from the end). "In-cap" is position within that bucket's
// pinned rows in rendered order, using memory.PinnedProjectCap /
// memory.PinnedGlobalCap, so out-of-cap status is stable across iterations.
func asOfCutPick(rendered []memory.AsOfRow, cutIDs map[string]bool) int {
	var unpinned, inCapProject, outCapProject, inCapGlobal, outCapGlobal []int
	projectPinnedSeen := 0
	globalPinnedSeen := 0
	for i, r := range rendered {
		if !r.Pinned {
			if cutIDs[r.ID] {
				unpinned = append(unpinned, i)
			}
			continue
		}
		isGlobal := r.ProjectID == memory.GlobalProjectID
		var inCap bool
		if isGlobal {
			inCap = globalPinnedSeen < memory.PinnedGlobalCap
			globalPinnedSeen++
		} else {
			inCap = projectPinnedSeen < memory.PinnedProjectCap
			projectPinnedSeen++
		}
		if !cutIDs[r.ID] {
			continue
		}
		if isGlobal {
			if inCap {
				inCapGlobal = append(inCapGlobal, i)
			} else {
				outCapGlobal = append(outCapGlobal, i)
			}
		} else {
			if inCap {
				inCapProject = append(inCapProject, i)
			} else {
				outCapProject = append(outCapProject, i)
			}
		}
	}
	order := responseCapCutOrder(unpinned, inCapProject, outCapProject, inCapGlobal, outCapGlobal)
	if len(order) == 0 {
		return -1
	}
	return order[0]
}

func capResponsePartsTrackedWithNotice(parts []responsePart, budget int, advice string, extraCut, extraPinnedCut, reserve int) (string, int, []bool, string) {
	total := 0
	framing := 0
	var unpinned, pinnedProject, pinnedGlobal []int
	for i, p := range parts {
		total += len(p.text)
		switch {
		case p.cuttable && p.pinned && p.global:
			pinnedGlobal = append(pinnedGlobal, i)
		case p.cuttable && p.pinned:
			pinnedProject = append(pinnedProject, i)
		case p.cuttable:
			unpinned = append(unpinned, i)
		default:
			framing += len(p.text)
		}
	}
	pinnedCount := len(pinnedProject) + len(pinnedGlobal)
	inCapProject, outCapProject := splitPinnedByCap(pinnedProject, memory.PinnedProjectCap)
	inCapGlobal, outCapGlobal := splitPinnedByCap(pinnedGlobal, memory.PinnedGlobalCap)
	if budget <= 0 {
		return joinResponseParts(parts), 0, nil, ""
	}
	limit := budget - reserve
	if reserve <= 0 || limit <= 0 {
		limit = budget - reserve
		if limit <= 0 {
			limit = 1
		}
	}
	order := responseCapCutOrder(unpinned, inCapProject, outCapProject, inCapGlobal, outCapGlobal)
	cutSet := make([]bool, len(parts))
	pinnedCut := 0
	cutNotes := ""
	rowsCut := extraCut > 0
	limitAdvice := ""
	mark := func(at int) {
		cutSet[at] = true
		p := parts[at]
		cutNotes += p.cutNote
		if p.cutNote == "" {
			rowsCut = true
		}
		if p.pinned {
			pinnedCut++
		}
		if p.limitAdvice != "" && p.lowerFloor > 0 && p.lowerFloor+len(p.text) <= budget {
			limitAdvice = p.limitAdvice
		}
	}
	adviceFor := func(n int) string {
		if !rowsCut && n+extraCut > 0 {
			return limitAdvice
		}
		return advice
	}
	cutNotice := func(n int) string {
		adv := adviceFor(n)
		totalN := n + extraCut
		if totalN == 0 {
			return ""
		}
		notice := responseCapNoticeFor(totalN, budget, adv, pinnedCount > 0)
		if adv == "" {
			notice = strings.TrimSuffix(notice, " )\n") + ")\n"
		}
		return notice + responseCapPinnedNotice(pinnedCut+extraPinnedCut, budget) + cutNotes
	}
	boundedCutNotice := func(n int) string {
		totalN := n + extraCut
		pinnedN := pinnedCut + extraPinnedCut
		full := cutNotice(n)
		cands := noticeCandidates(full, func(withBudget bool, notes, adv string) string {
			return compactCutNotice(totalN, pinnedN, budget, withBudget, notes, adv)
		}, budget, cutNotes, adviceFor(n))
		return fitNotice(limit-total, cands...)
	}
	// Fits fully and no assembler cuts to disclose.
	if total <= limit && extraCut == 0 {
		return joinResponseParts(parts), 0, nil, ""
	}
	// Fits fully but assembler cut rows: include the full notice. If it does
	// not fit, fall through to cut cuttable parts so the full notice fits
	// rather than degrading to a fragment.
	if total <= limit && extraCut > 0 {
		notice := cutNotice(0)
		if total+len(notice) <= limit {
			return joinResponseParts(parts) + notice, 0, nil, notice
		}
	}
	if framing >= limit {
		return joinResponseParts(parts), 0, nil, ""
	}
	if len(order) == 0 {
		notice := cutNotice(0)
		if extraCut > 0 && total+len(notice) > limit {
			if bounded := boundedCutNotice(0); bounded != "" {
				return joinResponseParts(parts) + bounded, 0, nil, bounded
			}
			return joinResponseParts(parts), 0, nil, ""
		}
		return joinResponseParts(parts) + notice, 0, nil, notice
	}
	for cut := 1; cut < len(order); cut++ {
		mark(order[cut-1])
		notice := cutNotice(cut)
		kept := trimmedParts(parts, cutSet)
		if textsLen(kept)+len(notice) <= limit {
			return strings.Join(kept, "") + notice, cut, cutSet, notice
		}
	}
	cut := len(order) - 1
	at := order[cut]
	if parts[at].dropSole {
		mark(at)
		n := cut + 1
		kept := strings.Join(trimmedParts(parts, cutSet), "")
		notice := cutNotice(n)
		if len(kept) <= limit && len(kept)+len(notice) > limit {
			totalN := n + extraCut
			pinnedN := pinnedCut + extraPinnedCut
			cands := noticeCandidates(notice, func(withBudget bool, notes, adv string) string {
				return compactCutNotice(totalN, pinnedN, budget, withBudget, notes, adv)
			}, budget, cutNotes, adviceFor(n))
			if bounded := fitNotice(limit-len(kept), cands...); bounded != "" {
				return kept + bounded, n, cutSet, bounded
			}
			return kept + notice, n, cutSet, notice
		}
		return kept + notice, n, cutSet, notice
	}
	kept := strings.Join(trimmedParts(parts, cutSet), "")
	rowAlone := len(parts[at].text) > budget
	notice := responseCapNoticeFirstKept(cut+extraCut, budget, pinnedCount > 0, rowAlone) + responseCapPinnedNotice(pinnedCut+extraPinnedCut, budget) + cutNotes
	if len(kept) <= limit && len(kept)+len(notice) > limit {
		totalN := cut + extraCut
		pinnedN := pinnedCut + extraPinnedCut
		cands := noticeCandidates(notice, func(withBudget bool, notes, adv string) string {
			return compactKeptRowNotice(totalN, pinnedN, budget, withBudget, notes, adv)
		}, budget, cutNotes, adviceFor(cut))
		if bounded := fitNotice(limit-len(kept), cands...); bounded != "" {
			return kept + bounded, cut, cutSet, bounded
		}
	}
	return kept + notice, cut, cutSet, notice
}

// cutResponseItemIDs returns the memory rows removed by a render-level cap.
func cutResponseItemIDs(parts []responsePart, cutSet []bool) map[string]bool {
	var ids map[string]bool
	for i, p := range parts {
		if i >= len(cutSet) || !cutSet[i] || p.itemID == "" {
			continue
		}
		if ids == nil {
			ids = map[string]bool{}
		}
		ids[p.itemID] = true
	}
	return ids
}

func trimmedParts(parts []responsePart, cutSet []bool) []string {
	out := make([]string, 0, len(parts))
	written := 0
	for i, p := range parts {
		if cutSet[i] {
			continue
		}
		text := p.text
		if p.section > 0 {
			end := min(i+1+p.section, len(parts))
			keep := false
			for j := i + 1; j < end; j++ {
				if !cutSet[j] {
					keep = true
					break
				}
			}
			if !keep {
				continue
			}
			if written == 0 {
				text = strings.TrimPrefix(text, "\n\n")
			}
		}
		out = append(out, text)
		written += len(text)
	}
	return out
}

func textsLen(texts []string) int {
	n := 0
	for _, t := range texts {
		n += len(t)
	}
	return n
}

func capRowsToResponseBudget(framing string, rows []string, budget int, advice string) (string, int) {
	parts := make([]responsePart, 0, len(rows))
	if framing != "" {
		parts = append(parts, responsePart{text: framing})
	}
	for _, r := range rows {
		parts = append(parts, responsePart{text: r, cuttable: true})
	}
	return capResponseParts(parts, budget, advice)
}

func responseCapNotice(cut, budget int, advice string) string {
	return "\n" + assemble.CutNotice(cut, budget, advice) + "\n"
}

func responseCapNoticeFor(cut, budget int, advice string, pinned bool) string {
	if !pinned {
		return responseCapNotice(cut, budget, advice)
	}
	verb := "rows were"
	if cut == 1 {
		verb = "row was"
	}
	return fmt.Sprintf("\n(%d %s cut from this answer, unpinned rows first, to stay within the %d-byte response "+
		"budget, which bounds the answer and not what is stored. %s)\n", cut, verb, budget, advice)
}

func responseCapNoticeFirstKept(cut, budget int, pinned, rowAlone bool) string {
	which := "first row"
	where := "from the end of this answer,"
	if pinned {
		which = "highest-priority pinned row"
		where = "from this answer, unpinned rows first,"
	}
	return "\n" + assemble.FirstKeptNotice(assemble.FirstKept{
		Cut: cut, Budget: budget, Which: which, Where: where, Tool: "listing", RowAlone: rowAlone,
	}) + "\n"
}

func responseCapPinnedNotice(pinnedCut, budget int) string {
	if pinnedCut <= 0 {
		return ""
	}
	verb := "were"
	if pinnedCut == 1 {
		verb = "was"
	}
	return fmt.Sprintf("(%d of the cut rows %s pinned: the pinned rows alone exceed the %d-byte response budget, "+
		"and the ones shown are those kept by priority, pinned global rows first. Call ghost_memories_list to see the rest.)\n",
		pinnedCut, verb, budget)
}
func responseSection(priorLen int, heading string, rows []string, pinned []bool, global bool, notes string) []responsePart {
	if len(rows) == 0 && notes == "" {
		return nil
	}
	var head strings.Builder
	if priorLen > 0 {
		head.WriteString("\n\n")
	}
	head.WriteString(heading)
	head.WriteString("\n\n")
	parts := make([]responsePart, 0, len(rows))
	parts = append(parts, responsePart{text: head.String()})
	for i, r := range rows {
		parts = append(parts, responsePart{text: r, cuttable: true, pinned: i < len(pinned) && pinned[i], global: global})
	}
	if notes != "" {
		parts = append(parts, responsePart{text: notes})
	}
	parts[0].section = len(parts) - 1
	return parts
}

// responseItemSection is responseSection for memory items, tagging each row
// part with its id so a render-level cut can be recorded against that row.
func responseItemSection(priorLen int, heading string, items []assemble.Item, notes string) []responsePart {
	parts := responseSection(priorLen, heading, itemLines(items), itemPins(items), false, notes)
	if len(items) > 0 && len(parts) > 0 {
		for i := range items {
			if i+1 < len(parts) {
				parts[i+1].itemID = items[i].ID
				parts[i+1].global = items[i].ProjectID == memory.GlobalProjectID
			}
		}
	}
	return parts
}

func itemPins(items []assemble.Item) []bool {
	pins := make([]bool, len(items))
	for i, it := range items {
		pins[i] = it.Pinned
	}
	return pins
}

func joinResponseParts(parts []responsePart) string {
	var b strings.Builder
	n := 0
	for _, p := range parts {
		n += len(p.text)
	}
	b.Grow(n)
	for _, p := range parts {
		b.WriteString(p.text)
	}
	return b.String()
}

func responsePartsLen(parts []responsePart) int {
	n := 0
	for _, p := range parts {
		n += len(p.text)
	}
	return n
}

const (
	memoriesListCutAdvice      = "Ask for fewer results (a lower `limit`) or narrow with `category` or `retention` to see the rest."
	searchAllCutAdvice         = "Ask for fewer results (a lower `limit`) or narrow the query to see the rest."
	taskListCutAdvice          = "Ask for fewer results (a lower `limit`) or narrow with `status` to see the rest."
	decisionsListCutAdvice     = "Ask for fewer results (a lower `limit`) or narrow with `status` to see the rest."
	taskResourceCutAdvice      = "Use ghost_task_list to browse the rest."
	decisionsResourceCutAdvice = "Use ghost_decisions_list to browse the rest."
	listProjectsCutAdvice      = "No argument pages this list: a project left out is still reachable by passing its id or path as `project_id` to the other tools."
	healthCutAdvice            = "Only the per-project lines are cut, last first; the Projects count above is the whole store, and every other line is shown in full. `ghost_list_projects` lists the same projects within the same budget."
	projectContextCutAdvice    = "Ask for fewer results (a lower `limit`) or use ghost_memories_list to browse the rest."
	projectLearnedCutNote      = "(The learned context summary is one of the cut rows; ghost_memories_list returns memory rows only and cannot show it.)\n"
	projectLearnedLimitAdvice  = "A lower `limit` can make room for the learned context summary."
)
