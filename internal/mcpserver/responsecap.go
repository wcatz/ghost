package mcpserver

import (
	"fmt"
	"strings"

	"github.com/wcatz/ghost/internal/assemble"
)

type responsePart struct {
	text     string
	cuttable bool
	pinned   bool
	section  int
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

func capResponsePartsTracked(parts []responsePart, budget int, advice string, extraCut, extraPinnedCut int) (string, int, []bool) {
	total := 0
	framing := 0
	var unpinned, pinned []int
	for i, p := range parts {
		total += len(p.text)
		switch {
		case p.cuttable && p.pinned:
			pinned = append(pinned, i)
		case p.cuttable:
			unpinned = append(unpinned, i)
		default:
			framing += len(p.text)
		}
	}
	if budget <= 0 {
		return joinResponseParts(parts), 0, nil
	}
	order := make([]int, 0, len(parts))
	for i := len(unpinned) - 1; i >= 0; i-- {
		order = append(order, unpinned[i])
	}
	for i := len(pinned) - 1; i >= 0; i-- {
		order = append(order, pinned[i])
	}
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
	cutNotice := func(n int) string {
		adv := advice
		if !rowsCut && n+extraCut > 0 {
			adv = limitAdvice
		}
		totalN := n + extraCut
		if totalN == 0 {
			return ""
		}
		notice := responseCapNoticeFor(totalN, budget, adv, len(pinned) > 0)
		if adv == "" {
			notice = strings.TrimSuffix(notice, " )\n") + ")\n"
		}
		return notice + responseCapPinnedNotice(pinnedCut+extraPinnedCut, budget) + cutNotes
	}
	// Fits fully and no assembler cuts to disclose.
	if total <= budget && extraCut == 0 {
		return joinResponseParts(parts), 0, nil
	}
	// Fits fully but assembler cut rows: include notice. If it does not
	// fit, fall through and cut parts so the disclosure is never dropped.
	if total <= budget && extraCut > 0 {
		notice := cutNotice(0)
		if total+len(notice) <= budget {
			return joinResponseParts(parts) + notice, 0, nil
		}
		// fall through to cut parts for notice space
	}
	if framing >= budget {
		notice := cutNotice(0)
		return joinResponseParts(parts) + notice, 0, nil
	}
	if len(order) == 0 {
		notice := cutNotice(0)
		return joinResponseParts(parts) + notice, 0, nil
	}
	for cut := 1; cut < len(order); cut++ {
		mark(order[cut-1])
		notice := cutNotice(cut)
		kept := trimmedParts(parts, cutSet)
		if textsLen(kept)+len(notice) <= budget {
			return strings.Join(kept, "") + notice, cut, cutSet
		}
	}
	cut := len(order) - 1
	at := order[cut]
	if parts[at].dropSole {
		mark(at)
		n := cut + 1
		notice := cutNotice(n)
		return strings.Join(trimmedParts(parts, cutSet), "") + notice, n, cutSet
	}
	rowAlone := len(parts[at].text) > budget
	notice := responseCapNoticeFirstKept(cut+extraCut, budget, len(pinned) > 0, rowAlone) + responseCapPinnedNotice(pinnedCut+extraPinnedCut, budget) + cutNotes
	return strings.Join(trimmedParts(parts, cutSet), "") + notice, cut, cutSet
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
		which = "first pinned row"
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
		"and the ones shown are the first of them. Call ghost_memories_list to see the rest.)\n",
		pinnedCut, verb, budget)
}
func responseSection(priorLen int, heading string, rows []string, pinned []bool, notes string) []responsePart {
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
		parts = append(parts, responsePart{text: r, cuttable: true, pinned: i < len(pinned) && pinned[i]})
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
	parts := responseSection(priorLen, heading, itemLines(items), itemPins(items), notes)
	if len(items) > 0 && len(parts) > 0 {
		for i := range items {
			if i+1 < len(parts) {
				parts[i+1].itemID = items[i].ID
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
