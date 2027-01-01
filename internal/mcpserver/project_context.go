package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/provider"
)

const (
	recallProjectPrefaceMaxBytes = 512

	projectContextMemoriesCap = 20
	projectContextGlobalsCap  = 15
)

const (
	memorySectionHeading  = "## Memories"
	globalSectionHeading  = "## Global (applies to all projects)"
	crossProjectEmptyText = "No memories found among the cross-project rows."
)

func projectContextBudget(projectID string, limit int) assemble.Budget {
	return projectContextSliceBudget(projectID, limit, projectID != memory.GlobalProjectID)
}

func projectContextOwnBudget(projectID string, limit int) assemble.Budget {
	return projectContextSliceBudget(projectID, limit, false)
}

func projectContextSliceBudget(projectID string, limit int, includeGlobal bool) assemble.Budget {
	if !includeGlobal || projectID == "" || projectID == memory.GlobalProjectID {
		b := assemble.Budget{
			KeepPinned:  true,
			KeepLastRow: true,
			Slices: []assemble.Slice{{
				Bucket:    projectID,
				MaxItems:  limit,
				OverFetch: limit * 2,
				Order:     memory.OrderDecay,
			}},
		}
		if projectID == memory.GlobalProjectID {
			b.ReservePinnedByProject = map[string]int{memory.GlobalProjectID: memory.PinnedGlobalCap}
		} else if projectID != "" {
			b.ReservePinnedByProject = map[string]int{projectID: memory.PinnedProjectCap}
		}
		return b
	}

	return assemble.Budget{
		KeepPinned:  true,
		KeepLastRow: true,
		MaxItems:    limit,
		Slices: []assemble.Slice{{
			Bucket:        projectID,
			IncludeGlobal: true,
			MaxItems:      limit,
			OverFetch:     limit * 2,
			Order:         memory.OrderDecay,
		}},
		ReservePinnedByProject: map[string]int{
			projectID:              memory.PinnedProjectCap,
			memory.GlobalProjectID: memory.PinnedGlobalCap, // caps: memory.Pinned*Cap
		},
	}
}

func projectContextGlobalBudget(limit int) assemble.Budget {
	return projectContextSliceBudget(memory.GlobalProjectID, limit, false)
}

func projectContextResourceBudget(projectID string, limit int) assemble.Budget {
	project := projectContextOwnBudget(projectID, limit)
	global := projectContextGlobalBudget(projectContextGlobalsCap)
	project.Slices = append(project.Slices, global.Slices...)
	project.ReserveByProject = map[string]int{memory.GlobalProjectID: 1}
	project.ReservePinnedByProject = map[string]int{
		projectID:              memory.PinnedProjectCap,
		memory.GlobalProjectID: memory.PinnedGlobalCap,
	}
	return project
}

func projectContextFitCap(budget int) int {
	if budget <= 0 {
		return 1
	}
	return budget
}

func assemblerBudgetCuts(trace *assemble.Trace) (cut, pinned int) {
	if trace == nil {
		return 0, 0
	}
	for _, d := range trace.Decisions {
		if d.Stage == assemble.StageResponseFit && d.Reason == assemble.ReasonBudgetDropped {
			cut++
			if d.Pinned {
				pinned++
			}
		}
	}
	return cut, pinned
}

func projectContextNoticeReserve(cut, pinned, budget int, items []assemble.Item, extraNotes string) int {
	if cut <= 0 {
		return 0
	}
	hasPinned := false
	for _, it := range items {
		if it.Pinned {
			hasPinned = true
			break
		}
	}
	notice := responseCapNoticeFor(cut, budget, projectContextCutAdvice, hasPinned) + responseCapPinnedNotice(pinned, budget) + extraNotes
	return len(notice)
}

func projectContextMemoryMeasure(projectID string, ownLimit, globalLimit, budget int, decisions []memory.Decision, learned string) func([]assemble.Item, *assemble.Trace) int {
	return func(items []assemble.Item, trace *assemble.Trace) int {
		ownM, globalsM := projectContextSplit(items)
		ownLineM, foldedOwnM, globalLineM := projectContextPinnedLines(assemble.Result{Trace: trace}, projectID, ownM, globalsM, ownLimit, globalLimit)
		var p []responsePart
		p = append(p, responseItemSection(responsePartsLen(p), memorySectionHeading, ownM, ownLineM)...)
		hasMemoryRows := len(items) > 0
		fixed := projectContextFixedParts(decisions, learned, hasMemoryRows)
		p = append(p, fixed...)
		p = append(p, responseItemSection(responsePartsLen(p), globalSectionHeading, globalsM, foldedOwnM+globalLineM)...)
		n := responsePartsLen(p)
		if hasMemoryRows {
			n += len(dataDelimiterFraming)
		}
		cut, pinned := assemblerBudgetCuts(trace)
		return n + projectContextNoticeReserve(cut, pinned, budget, items, "")
	}
}

func (s *Server) projectContextResourceMemories(ctx context.Context, projectID string, limit, maxBytes int, decisions []memory.Decision, learned string) (assemble.Result, error) {
	var b assemble.Budget
	if projectID == memory.GlobalProjectID {
		b = projectContextOwnBudget(projectID, limit)
	} else {
		b = projectContextResourceBudget(projectID, limit)
	}
	globalLimit := projectContextGlobalsCap
	if projectID == memory.GlobalProjectID {
		globalLimit = limit
	}
	b.MaxBytes = projectContextFitCap(maxBytes)
	b.Measure = projectContextMemoryMeasure(projectID, limit, globalLimit, b.MaxBytes, decisions, learned)
	return assembleProjectContextTo(ctx, s, assemble.Request{ProjectID: projectID, Budget: b})
}

func asOfLimitCutDecisions(live []memory.AsOfRow, limit int) ([]memory.AsOfRow, []assemble.Decision, map[string]int) {
	pinnedCut := map[string]int{}
	if len(live) <= limit {
		return live, nil, pinnedCut
	}
	decisions := make([]assemble.Decision, 0, len(live)-limit)
	for _, r := range live[limit:] {
		decisions = append(decisions, assemble.Decision{
			ID: r.ID, ProjectID: r.ProjectID, Stage: assemble.StageBudget, Reason: assemble.ReasonSliceBudget, Pinned: r.Pinned,
		})
		if r.Pinned {
			pinnedCut[r.ProjectID]++
		}
	}
	return live[:limit], decisions, pinnedCut
}

// recordAsOfProjectContext writes the retrieval record for the historical
// project-context listing, which reads the change log directly rather than
// through assemble.Run. rendered holds the rows the listing still carries after
// the response byte cap (its Items, so record() keeps them); decisions holds
// the rows withheld for validity at the instant, the rows the limit cut and the
// rows the response cap cut. The cap keeps a sole first row, so a non-empty
// live set cannot normally arrive here with no rendered rows; if a response-fit
// cut did empty it, that outcome is all_over_budget rather than all_invalid.
func (s *Server) recordAsOfProjectContext(ctx context.Context, projectID string, asOf time.Time, inScope int, rendered []memory.AsOfRow, decisions []assemble.Decision, pinnedCut map[string]int) {
	res := assemble.Result{
		Items:   make([]assemble.Item, 0, len(rendered)),
		Outcome: assemble.OutcomeAnswerable,
		Reason:  assemble.ReasonNotApplicable,
		Trace: &assemble.Trace{
			ProjectID: projectID,
			AsOf:      memory.FormatAsOfInstant(asOf),
			Decisions: decisions,
			PinnedCut: pinnedCut,
		},
	}
	if len(rendered) == 0 {
		res.Outcome = assemble.OutcomeEmpty
		res.Reason = assemble.ReasonNoMemories
		if inScope > 0 {
			res.Reason = assemble.ReasonAllInvalid
		}
		for _, d := range decisions {
			if d.Stage == assemble.StageResponseFit && d.Reason == assemble.ReasonBudgetDropped {
				res.Reason = assemble.ReasonAllOverBudget
				break
			}
		}
	}
	for _, r := range rendered {
		res.Items = append(res.Items, assemble.Item{ID: r.ID, ProjectID: r.ProjectID})
	}
	assemble.RecordResult(ctx, assemble.Request{
		ProjectID: projectID,
		Source:    assemble.SourceProjectCtx,
		AsOf:      &asOf,
		SessionID: s.hostSessionID,
		Record:    s.recordSink(),
		Logger:    s.logger,
	}, res)
}

// projectContextRecordRequest builds the record request for a project-context
// read. Each rendering surface must call assemble.RecordResult with it after
// applying the response cap; the assembler step writes no record, so a new
// surface that forgets the call records nothing.
func projectContextRecordRequest(s *Server, projectID string) assemble.Request {
	return assemble.Request{
		ProjectID: projectID,
		Source:    assemble.SourceProjectCtx,
		SessionID: s.hostSessionID,
		Record:    s.recordSink(),
		Logger:    s.logger,
	}
}

// projectContextBucketResult narrows one passive request's combined result to
// the rows and decisions of a single bucket, so its retrieval record is
// attributed to the bucket that produced those verdicts.
func projectContextBucketResult(res assemble.Result, bucket string) assemble.Result {
	return assemble.BucketResult(res, bucket)
}

// narrowProjectContextResult records the rows a render-level response cap
// removed as dropped at the response-fit stage, keeping only the rows the
// caller received. A read whose every row the cap removed reports the
// assembler's empty outcome rather than an answer.
func narrowProjectContextResult(res assemble.Result, cutIDs map[string]bool) assemble.Result {
	if len(cutIDs) == 0 || len(res.Items) == 0 {
		return res
	}
	kept := make([]assemble.Item, 0, len(res.Items))
	var dropped []assemble.Item
	for _, it := range res.Items {
		if cutIDs[it.ID] {
			dropped = append(dropped, it)
			continue
		}
		kept = append(kept, it)
	}
	if len(dropped) == 0 {
		return res
	}
	res.Items = kept
	if len(kept) == 0 {
		res.Outcome = assemble.OutcomeEmpty
		res.Reason = assemble.ReasonAllOverBudget
	}
	if res.Trace != nil {
		for _, it := range dropped {
			res.Trace.Decisions = append(res.Trace.Decisions, assemble.Decision{
				ID: it.ID, ProjectID: it.ProjectID, Stage: assemble.StageResponseFit, Reason: assemble.ReasonBudgetDropped, Pinned: it.Pinned,
			})
			if it.Pinned {
				if res.Trace.PinnedCut == nil {
					res.Trace.PinnedCut = map[string]int{}
				}
				res.Trace.PinnedCut[it.ProjectID]++
			}
		}
	}
	return res
}

// assembleProjectContextTo runs the assembler for a project-context read and
// writes no retrieval record: each rendering surface records through
// projectContextRecordRequest and assemble.RecordResult after applying its
// render-level response cap.
func assembleProjectContextTo(ctx context.Context, s *Server, req assemble.Request) (assemble.Result, error) {
	candidates, ok := s.store.(assembleCapableStore)
	if !ok {
		return assemble.Result{}, fmt.Errorf("this store does not support candidate retrieval, so the project context " +
			"cannot be assembled")
	}
	req.Source = assemble.SourceProjectCtx
	req.Condition = assemble.CondHybrid
	if req.Now.IsZero() {
		req.Now = s.now()
	}
	return assemble.Run(ctx, candidates, req)
}

func recallProjectPrefaceName(rawID string) string {
	if len(rawID) <= recallProjectPrefaceMaxBytes {
		return memory.ProjectArg("project_id", rawID)
	}
	return memory.RefusalArg("project_id", rawID)
}

func itemLines(items []assemble.Item) []string {
	lines := make([]string, 0, len(items))
	for _, it := range items {
		lines = append(lines, it.Line()+"\n")
	}
	return lines
}

func pinnedMemoryLabel(n int, whose string) string {
	memories := "memories"
	if n == 1 {
		memories = "memory"
	}
	return fmt.Sprintf("%d pinned %s%s", n, whose, memories)
}

func projectContextPinnedLine(n int, whose string, shown int) string {
	if n <= 0 {
		return ""
	}
	label := pinnedMemoryLabel(n, whose)
	if shown == 0 {
		return fmt.Sprintf("(%s cut: the pinned rows alone exceed the cap, and none of them is shown in this block. Call ghost_memories_list to see the rest.)\n", label)
	}
	return fmt.Sprintf("(%s cut: the pinned rows alone exceed the cap, and the ones shown are the "+
		"best-ranked of them. Call ghost_memories_list to see the rest.)\n", label)
}

// pinnedByteCut reports whether the response byte fit cut any row of the
// bucket, which means the section cannot blame a pinned cut on the cap alone.
func pinnedByteCut(trace *assemble.Trace, bucket string) bool {
	if trace == nil {
		return false
	}
	for _, d := range trace.Decisions {
		if d.ProjectID == bucket && d.Stage == assemble.StageResponseFit && d.Reason == assemble.ReasonBudgetDropped {
			return true
		}
	}
	return false
}

// projectContextPinnedCutLine reports pinned rows a section cut. The
// present-tense pinned-cap sentence claims pinned rows alone exceed the cap and
// that the shown rows are pinned, so it is used only when no byte cut touched
// the bucket, the bucket holds more pinned rows than the limit, and every shown
// row of its section is pinned. A byte cut gets neutral size wording, and a
// limit cut states only that the limit cut pinned rows.
func projectContextPinnedCutLine(cut int, whose string, shown, shownPinned, totalPinned, limit int, byteCut bool) string {
	if cut <= 0 {
		return ""
	}
	if !byteCut && totalPinned > limit && (shown == 0 || shownPinned == shown) {
		return projectContextPinnedLine(cut, whose, shown)
	}
	label := pinnedMemoryLabel(cut, whose)
	if byteCut {
		if shown == 0 {
			return fmt.Sprintf("(%s cut to fit the block's limits, and none of them is shown in this block. Call ghost_memories_list to see the rest.)\n", label)
		}
		return fmt.Sprintf("(%s cut to fit the block's limits. Call ghost_memories_list to see the rest.)\n", label)
	}
	if shown == 0 {
		return fmt.Sprintf("(%s cut by the limit, and none of them is in this block. Call ghost_memories_list to see them.)\n", label)
	}
	return fmt.Sprintf("(%s cut by the limit. Call ghost_memories_list to see the rest.)\n", label)
}

func projectContextPinnedFoldedLine(n int) string {
	return fmt.Sprintf("(%s cut: none of them is in the block above. Call ghost_memories_list to see them.)\n",
		pinnedMemoryLabel(n, ""))
}

func projectContextGlobalNoneLine(n int) string {
	return fmt.Sprintf("(%s cut: none of them is in the block above. Call ghost_memories_list to see them.)\n",
		pinnedMemoryLabel(n, "global "))
}

func countItemPins(items []assemble.Item) int {
	n := 0
	for _, it := range items {
		if it.Pinned {
			n++
		}
	}
	return n
}

func projectContextPinnedLines(res assemble.Result, projectID string, own, globals []assemble.Item, ownLimit, globalLimit int) (ownLine, foldedOwn, globalLine string) {
	if res.Trace == nil {
		return "", "", ""
	}
	ownCut := res.Trace.PinnedCut[projectID]
	if projectID == memory.GlobalProjectID {
		ownCut = 0
	}
	globalCut := res.Trace.PinnedCut[memory.GlobalProjectID]
	ownShown := countItemPins(own)
	globalShown := countItemPins(globals)
	ownLine = projectContextPinnedCutLine(ownCut, "", len(own), ownShown, ownShown+ownCut, ownLimit,
		pinnedByteCut(res.Trace, projectID))
	globalLine = projectContextPinnedCutLine(globalCut, "global ", len(globals), globalShown, globalShown+globalCut, globalLimit,
		pinnedByteCut(res.Trace, memory.GlobalProjectID))
	if len(own) == 0 {
		foldedOwn, ownLine = "", ""
		if ownCut > 0 {
			foldedOwn = projectContextPinnedFoldedLine(ownCut)
		}
	}
	return ownLine, foldedOwn, globalLine
}

// asOfPinnedCutLine reports pinned rows the historical limit cut through the
// shared truthful pinned-cut sentence, which uses the present-tense pinned-cap
// claim only when the bucket holds more pinned rows than the limit and every
// shown row of its section is pinned.
func asOfPinnedCutLine(cut int, whose string, shown, shownPinned, totalPinned, limit int) string {
	return projectContextPinnedCutLine(cut, whose, shown, shownPinned, totalPinned, limit, false)
}

func asOfPinnedCutLines(projectID string, pinnedCut, totalPinned map[string]int, own, globals []memory.AsOfRow, limit int) (ownLine, foldedOwn, globalLine string) {
	ownCut := pinnedCut[projectID]
	if projectID == memory.GlobalProjectID {
		ownCut = 0
	}
	ownLine = asOfPinnedCutLine(ownCut, "", len(own), countAsOfPins(own), totalPinned[projectID], limit)
	globalLine = asOfPinnedCutLine(pinnedCut[memory.GlobalProjectID], "global ", len(globals), countAsOfPins(globals), totalPinned[memory.GlobalProjectID], limit)
	if len(own) == 0 {
		foldedOwn, ownLine = "", ""
		if ownCut > 0 {
			foldedOwn = asOfPinnedCutLine(ownCut, "", 0, 0, totalPinned[projectID], limit)
		}
	}
	return ownLine, foldedOwn, globalLine
}

func projectContextSplit(items []assemble.Item) (own, globals []assemble.Item) {
	for _, it := range items {
		if it.ProjectID == memory.GlobalProjectID {
			globals = append(globals, it)
		} else {
			own = append(own, it)
		}
	}
	return own, globals
}

func splitAsOfRowsByProject(rows []memory.AsOfRow) (own, globals []memory.AsOfRow) {
	for _, r := range rows {
		if r.ProjectID == memory.GlobalProjectID {
			globals = append(globals, r)
		} else {
			own = append(own, r)
		}
	}
	return own, globals
}

func demoteAsOfSupersededRows(rows []memory.AsOfRow) []memory.AsOfRow {
	if len(rows) < 2 {
		return rows
	}
	out := append([]memory.AsOfRow(nil), rows...)
	order := make([]string, len(out))
	for i := range out {
		order[i] = out[i].ID
	}
	changed := false
	for _, targetID := range order {
		targetAt := -1
		for i := range out {
			if out[i].ID == targetID {
				targetAt = i
				break
			}
		}
		if targetAt < 0 {
			continue
		}
		superseders := out[targetAt].SupersededByAll
		if len(superseders) == 0 && out[targetAt].SupersededBy != "" {
			superseders = []string{out[targetAt].SupersededBy}
		}
		if len(superseders) == 0 {
			continue
		}
		sources := make(map[string]bool, len(superseders))
		for _, source := range superseders {
			if source != targetID {
				sources[source] = true
			}
		}
		var moved []memory.AsOfRow
		for i := targetAt + 1; i < len(out); i++ {
			if sources[out[i].ID] {
				moved = append(moved, out[i])
			}
		}
		if len(moved) == 0 {
			continue
		}
		next := make([]memory.AsOfRow, 0, len(out))
		next = append(next, out[:targetAt]...)
		next = append(next, moved...)
		next = append(next, out[targetAt])
		for i := targetAt + 1; i < len(out); i++ {
			if sources[out[i].ID] {
				continue
			}
			next = append(next, out[i])
		}
		out = next
		changed = true
	}
	if !changed {
		return rows
	}
	return out
}

func asOfPins(rows []memory.AsOfRow) []bool {
	pins := make([]bool, len(rows))
	for i, r := range rows {
		pins[i] = r.Pinned
	}
	return pins
}

func countAsOfPins(rows []memory.AsOfRow) int {
	n := 0
	for _, r := range rows {
		if r.Pinned {
			n++
		}
	}
	return n
}

func projectContextSection(sb *strings.Builder, heading, body string) {
	if body == "" {
		return
	}
	if sb.Len() > 0 {
		sb.WriteString("\n\n")
	}
	sb.WriteString(heading)
	sb.WriteString("\n\n")
	sb.WriteString(body)
}

func projectNotRegistered(rendered string) string {
	return fmt.Sprintf("Project %s is not registered with Ghost yet — nothing has ever been saved for it. "+
		"Call ghost_memory_save to create it.", rendered)
}

func projectNotRegisteredAsOf(asked string, asOf time.Time) string {
	return fmt.Sprintf("Project %s is not registered with Ghost yet, so it has no memories of its own as of %s: "+
		"Ghost has never held a row for it, at any instant. Call ghost_memory_save to create it.",
		recallProjectPrefaceName(asked), memory.FormatAsOfInstant(asOf))
}

func projectContextFixedParts(decisions []memory.Decision, learned string, noted bool) []responsePart {
	var parts []responsePart
	note := func() string {
		if noted {
			return ""
		}
		noted = true
		return dataDelimiterFraming
	}
	if len(decisions) > 0 {
		head := "\n\n## Recent Decisions\n\n" + note()
		parts = append(parts, responsePart{text: head})
		headIdx := len(parts) - 1
		for _, d := range decisions {
			line := fmt.Sprintf("- `%s` **%s**%s: %s\n",
				assemble.Token(d.ID), quoteData(d.Title), decisionRevisitMarker(d.Status), quoteData(d.Decision))
			parts = append(parts, responsePart{text: line, cuttable: true})
		}
		parts[headIdx].section = len(parts) - 1 - headIdx
	}
	if learned != "" {
		head := "\n\n## Learned Context\n\n" + note()
		parts = append(parts, responsePart{text: head})
		headIdx := len(parts) - 1
		parts = append(parts, responsePart{text: quoteData(learned), cuttable: true})
		parts[headIdx].section = len(parts) - 1 - headIdx
	}
	return parts
}

func (s *Server) projectContextGlobalRows(ctx context.Context, limit, maxBytes int) (rows []assemble.Item, line string, res assemble.Result, err error) {
	globals, err := s.projectContextGlobals(ctx, limit, maxBytes, globalSectionHeading)
	if err != nil {
		return nil, "", assemble.Result{}, err
	}
	cut := 0
	if globals.Trace != nil {
		cut = globals.Trace.PinnedCut[memory.GlobalProjectID]
	}
	shownPins := countItemPins(globals.Items)
	line = projectContextPinnedCutLine(cut, "global ", len(globals.Items), shownPins, shownPins+cut, limit,
		pinnedByteCut(globals.Trace, memory.GlobalProjectID))
	return globals.Items, line, globals, nil
}

func projectContextEmptyNote(res assemble.Result) string {
	return assemble.EmptyNote(res)
}

func (s *Server) projectWindowRowCount(ctx context.Context, projectID string) (int, error) {
	counter, ok := s.store.(windowCountCapableStore)
	if !ok {
		return 0, nil
	}
	return counter.CountActiveMemories(ctx, projectID)
}

func (s *Server) projectContextOwnRowsNote(ctx context.Context, projectID string, res assemble.Result) string {
	if projectID == "" || projectID == memory.GlobalProjectID {
		return ""
	}
	n, err := s.store.CountMemories(ctx, projectID)
	if err != nil {
		return ""
	}
	if len(res.Items) == 0 {
		if n == 0 {
			return "" // the project holds nothing at all, so there is nothing to report
		}
		if inWindow, err := s.projectWindowRowCount(ctx, projectID); err == nil && inWindow > 0 {
			if note := projectContextEmptyNote(res); note != "" {
				return note
			}
		}
	}
	for _, it := range res.Items {
		if it.ProjectID == projectID {
			return "" // a row of the project's own is in the block, so there is no gap to report
		}
	}
	if n == 0 {
		return "Ghost holds no memories for this project; the memory rows above are the cross-project ones."
	}
	if n == 1 {
		return "Ghost holds 1 memory for this project and none of it is in the block above. Call " +
			"ghost_memories_list to browse it: a browse is not capped at what fits in a context block, and it " +
			"shows each row's validity window."
	}
	return fmt.Sprintf("Ghost holds %d memories for this project and none of them is in the block above. Call "+
		"ghost_memories_list to browse them: a browse is not capped at what fits in a context block, and it "+
		"shows each row's validity window.", n)
}

// projectContextParts composes the memory sections and the learned context of
// the block at limit. summaryAt indexes a learned summary large enough to be
// cut, and is -1 when there is none.
func (s *Server) projectContextParts(ctx context.Context, projectID string, limit int, learned string) (parts []responsePart, memories assemble.Result, summaryAt int, err error) {
	summaryAt = -1
	hasRows := false
	if projectID != "" {
		budget := projectContextBudget(projectID, limit)
		budget.MaxBytes = projectContextFitCap(s.searchResponseCap())
		budget.Measure = func(items []assemble.Item, trace *assemble.Trace) int {
			own, globals := projectContextSplit(items)
			ownLine, foldedOwn, globalLine := projectContextPinnedLines(assemble.Result{Trace: trace}, projectID, own, globals, limit, limit)
			if len(globals) == 0 && globalLine != "" {
				cut := 0
				if trace != nil && trace.PinnedCut != nil {
					cut = trace.PinnedCut[memory.GlobalProjectID]
				}
				ownLine += projectContextGlobalNoneLine(cut)
				globalLine = ""
			}
			var p []responsePart
			hasRows := len(own) > 0 || len(globals) > 0
			if hasRows {
				p = append(p, responsePart{text: dataDelimiterNote})
			}
			p = append(p, responseItemSection(responsePartsLen(p), memorySectionHeading, own, ownLine)...)
			p = append(p, responseItemSection(responsePartsLen(p), globalSectionHeading, globals, foldedOwn+globalLine)...)
			var extraNotes string
			if learned != "" {
				head := "\n\n## Learned Context\n\n"
				if !hasRows {
					head += dataDelimiterFraming
				}
				body := quoteData(learned)
				if len(body) > s.searchResponseCap()/projectLearnedCutShare {
					extraNotes = projectLearnedCutNote
				} else {
					p = append(p, responsePart{text: head + body})
				}
			}
			cut, pinned := assemblerBudgetCuts(trace)
			return responsePartsLen(p) + projectContextNoticeReserve(cut, pinned, s.searchResponseCap(), items, extraNotes)
		}
		memories, err = assembleProjectContextTo(ctx, s, assemble.Request{
			ProjectID: projectID,
			Budget:    budget,
		})
		if err != nil {
			return nil, memories, summaryAt, err
		}
		own, globals := projectContextSplit(memories.Items)
		ownLine, foldedOwn, globalLine := projectContextPinnedLines(memories, projectID, own, globals, limit, limit)
		if len(globals) == 0 && globalLine != "" {
			ownLine += projectContextGlobalNoneLine(memories.Trace.PinnedCut[memory.GlobalProjectID])
			globalLine = ""
		}
		if len(own) > 0 || len(globals) > 0 {
			parts = append(parts, responsePart{text: dataDelimiterNote})
			hasRows = true
		}
		parts = append(parts, responseItemSection(responsePartsLen(parts), memorySectionHeading, own, ownLine)...)
		parts = append(parts, responseItemSection(responsePartsLen(parts), globalSectionHeading, globals, foldedOwn+globalLine)...)
	}

	if learned != "" {
		head := "\n\n## Learned Context\n\n"
		if !hasRows {
			head += dataDelimiterFraming
		}
		body := quoteData(learned)
		if len(body) > s.searchResponseCap()/projectLearnedCutShare {
			summaryAt = len(parts) + 1
			parts = append(parts,
				responsePart{text: head, section: 1},
				responsePart{text: body, cuttable: true, dropSole: true, cutNote: projectLearnedCutNote, limitAdvice: projectLearnedLimitAdvice})
		} else {
			parts = append(parts, responsePart{text: head + body})
		}
	}
	return parts, memories, summaryAt, nil
}

// projectContextNotes appends the notes that follow a block with something in it.
func (s *Server) projectContextNotes(ctx context.Context, projectID string, parts []responsePart, memories assemble.Result, refused, failed, notRegular []string) []responsePart {
	if note := s.projectContextOwnRowsNote(ctx, projectID, memories); note != "" {
		parts = append(parts, responsePart{text: "\n\n" + note})
	}
	if sn := s.skippedImportNote(refused, failed, notRegular); sn != "" {
		parts = append(parts, responsePart{text: sn})
	}
	return parts
}

func replaceOnce(text, old, new string) string {
	if old == "" || old == new {
		return text
	}
	return strings.Replace(text, old, new, 1)
}

func splitNoticeLines(note string) []string {
	if note == "" {
		return nil
	}
	parts := strings.SplitAfter(note, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

// insertSectionNote inserts note after the memory rows of the named section.
// If the section heading is absent it appends the note so it is not lost.
func insertSectionNote(text, heading, note string) string {
	if note == "" {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	idx := -1
	for i, l := range lines {
		if strings.TrimSuffix(l, "\n") == heading {
			idx = i
			break
		}
	}
	parts := splitNoticeLines(note)
	if idx == -1 {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return text + note
	}
	j := idx + 1
	for j < len(lines) && strings.TrimSuffix(lines[j], "\n") == "" {
		j++
	}
	for j < len(lines) {
		line := strings.TrimSuffix(lines[j], "\n")
		if strings.HasPrefix(line, "- [") || isPinnedCutNoteLine(line) {
			j++
			continue
		}
		break
	}
	var out []string
	out = append(out, lines[:j]...)
	out = append(out, parts...)
	out = append(out, lines[j:]...)
	return strings.Join(out, "")
}

func isPinnedCutNoteLine(line string) bool {
	if !strings.HasPrefix(line, "(") {
		return false
	}
	return strings.Contains(line, " pinned memory cut") ||
		strings.Contains(line, " pinned memories cut") ||
		strings.Contains(line, " pinned global memory cut") ||
		strings.Contains(line, " pinned global memories cut")
}

// reconcileProjectContextPinnedLines rewrites section pinned-cut lines to
// reflect post-cap cuts. The lines are baked from the assembler trace; when a
// render-level cap removes rows, the rendered lines must match the final count.
func reconcileProjectContextPinnedLines(text, projectID string, before assemble.Result, cutIDs map[string]bool, ownLimit, globalLimit int) string {
	if before.Trace == nil || len(cutIDs) == 0 {
		return text
	}
	cp := before
	cp.Items = append([]assemble.Item(nil), before.Items...)
	tr := *before.Trace
	if tr.PinnedCut != nil {
		tr.PinnedCut = make(map[string]int, len(before.Trace.PinnedCut))
		for k, v := range before.Trace.PinnedCut {
			tr.PinnedCut[k] = v
		}
	}
	tr.Decisions = append([]assemble.Decision(nil), before.Trace.Decisions...)
	cp.Trace = &tr
	after := narrowProjectContextResult(cp, cutIDs)
	beforeOwn, beforeGlobals := projectContextSplit(before.Items)
	afterOwn, afterGlobals := projectContextSplit(after.Items)
	oldOwn, oldFolded, oldGlobal := projectContextPinnedLines(before, projectID, beforeOwn, beforeGlobals, ownLimit, globalLimit)
	newOwn, newFolded, newGlobal := projectContextPinnedLines(after, projectID, afterOwn, afterGlobals, ownLimit, globalLimit)
	text = replaceOnce(text, oldOwn, newOwn)
	text = replaceOnce(text, oldFolded, newFolded)
	text = replaceOnce(text, oldGlobal, newGlobal)
	if oldOwn == "" && newOwn != "" {
		text = insertSectionNote(text, memorySectionHeading, newOwn)
	}
	if oldFolded == "" && newFolded != "" {
		text = insertSectionNote(text, globalSectionHeading, newFolded)
	}
	if oldGlobal == "" && newGlobal != "" {
		text = insertSectionNote(text, globalSectionHeading, newGlobal)
	}
	// projectContextParts adds a manual global-pinned line when globals were
	// present in trace but none survived to render.
	if len(beforeGlobals) == 0 && before.Trace != nil && before.Trace.PinnedCut[memory.GlobalProjectID] > 0 && len(afterGlobals) == 0 {
		oldN := before.Trace.PinnedCut[memory.GlobalProjectID]
		newN := after.Trace.PinnedCut[memory.GlobalProjectID]
		if newN != oldN {
			oldLine := projectContextGlobalNoneLine(oldN)
			newLine := projectContextGlobalNoneLine(newN)
			text = replaceOnce(text, oldLine, newLine)
		}
	}
	return text
}

// capProjectContextParts applies the response byte cap and keeps the own-rows
// note truthful when the cap removed the only row of the requested project: the
// note is decided before the cap, so a cut can leave no own row in the block
// while the note says nothing about it. The note is re-evaluated against the
// rows that survived the cap and, when it becomes necessary, appended as
// framing and the cap is applied again.
func responsePartsFramingLen(parts []responsePart) int {
	n := 0
	for _, p := range parts {
		if !p.cuttable {
			n += len(p.text)
		}
	}
	return n
}

func (s *Server) capProjectContextParts(ctx context.Context, projectID string, memories assemble.Result, parts []responsePart, budget, ownLimit, globalLimit int) (string, int, map[string]bool) {
	asmCut, asmPinnedCut := assemblerBudgetCuts(memories.Trace)
	capOnce := func(reserve int) (string, int, map[string]bool, bool, int, bool) {
		work := append([]responsePart(nil), parts...)
		capWork := func(w []responsePart) (string, int, []bool, bool) {
			if reserve > 0 && budget-reserve <= responsePartsFramingLen(w) {
				return "", 0, nil, false
			}
			text, cut, cutSet, _ := capResponsePartsTrackedWithNotice(w, budget, projectContextCutAdvice, asmCut, asmPinnedCut, reserve)
			return text, cut, cutSet, true
		}
		raw, cut, cutSet, ok := capWork(work)
		if !ok {
			return "", 0, nil, false, 0, false
		}
		cutIDs := cutResponseItemIDs(work, cutSet)
		finish := func(raw string, cutIDs map[string]bool) (string, int, map[string]bool, bool, int, bool) {
			text := reconcileProjectContextPinnedLines(raw, projectID, memories, cutIDs, ownLimit, globalLimit)
			return text, cut, cutIDs, text != raw, len(text) - len(raw), true
		}
		probe := memories
		probe.Trace = nil
		post := s.projectContextOwnRowsNote(ctx, projectID, narrowProjectContextResult(probe, cutIDs))
		if post == "" {
			return finish(raw, cutIDs)
		}
		if pre := s.projectContextOwnRowsNote(ctx, projectID, memories); pre != "" {
			return finish(raw, cutIDs)
		}
		work = append(work, responsePart{text: "\n\n" + post})
		raw, cut, cutSet, ok = capWork(work)
		if !ok {
			return "", 0, nil, false, 0, false
		}
		cutIDs = cutResponseItemIDs(work, cutSet)
		return finish(raw, cutIDs)
	}
	firstText, firstCut, firstCutIDs, changed, added, ok := capOnce(0)
	if !ok || !changed || len(firstText) <= budget {
		return firstText, firstCut, firstCutIDs
	}
	text, cut, cutIDs := firstText, firstCut, firstCutIDs
	reserve := 0
	for i := 0; i < 8 && changed && len(text) > budget; i++ {
		step := len(text) - budget
		if added > step {
			step = added
		}
		reserve += step
		if reserve >= budget {
			return firstText, firstCut, firstCutIDs
		}
		nextText, nextCut, nextCutIDs, nextChanged, nextAdded, nextOK := capOnce(reserve)
		if !nextOK {
			return firstText, firstCut, firstCutIDs
		}
		text, cut, cutIDs, changed, added = nextText, nextCut, nextCutIDs, nextChanged, nextAdded
	}
	if len(text) > budget {
		return firstText, firstCut, firstCutIDs
	}
	return text, cut, cutIDs
}

func (s *Server) projectContextBlock(ctx context.Context, projectID, asked string, limit int, refused, failed, notRegular []string) (string, error) {
	learned, err := s.store.GetLearnedContext(ctx, projectID)
	if err != nil {
		return "", fmt.Errorf("get learned context: %w", err)
	}
	var memories assemble.Result
	var cutIDs map[string]bool
	defer func() {
		if memories.Trace == nil {
			return
		}
		if projectID != "" && projectID != memory.GlobalProjectID {
			assemble.RecordResult(ctx, projectContextRecordRequest(s, projectID),
				narrowProjectContextResult(projectContextBucketResult(memories, projectID), cutIDs))
			assemble.RecordResult(ctx, projectContextRecordRequest(s, memory.GlobalProjectID),
				narrowProjectContextResult(projectContextBucketResult(memories, memory.GlobalProjectID), cutIDs))
		} else {
			rid := projectID
			if rid == "" {
				rid = memory.GlobalProjectID
			}
			assemble.RecordResult(ctx, projectContextRecordRequest(s, rid), narrowProjectContextResult(memories, cutIDs))
		}
	}()
	var summaryAt int
	var parts []responsePart
	parts, memories, summaryAt, err = s.projectContextParts(ctx, projectID, limit, learned)
	if err != nil {
		return "", err
	}

	text := joinResponseParts(parts)
	if text == "" {
		if note := s.projectContextOwnRowsNote(ctx, projectID, memories); note != "" {
			return note + s.skippedImportNote(refused, failed, notRegular), nil
		}
		if projectID == memory.GlobalProjectID {
			if note := projectContextEmptyNote(memories); note != "" {
				return note + s.skippedImportNote(refused, failed, notRegular), nil
			}
			return crossProjectEmptyText + s.skippedImportNote(refused, failed, notRegular), nil
		}
		exists, existsErr := s.projectExists(ctx, projectID)
		switch {
		case existsErr != nil:
			text = "Project lookup failed — unable to determine whether it is registered. Try again or call ghost_memory_save to create it."
		case exists:
			text = "Project is registered but has no memories or learned context yet — nothing has been saved for it."
		default:
			text = projectNotRegistered(recallProjectPrefaceName(asked))
		}
		return text + s.skippedImportNote(refused, failed, notRegular), nil
	}
	parts = s.projectContextNotes(ctx, projectID, parts, memories, refused, failed, notRegular)
	text, cut, cutIDs := s.capProjectContextParts(ctx, projectID, memories, parts, s.searchResponseCap(), limit, limit)
	// A large summary is cut before any row, so a count of one means it alone
	// was cut. Whether limit 1 would bring it back is measured on that answer:
	// its one row and the lines that only appear there.
	if summaryAt >= 0 && cut == 1 && limit > 1 && !strings.Contains(text, parts[summaryAt].text) {
		lower, lowerMemories, lowerAt, err := s.projectContextParts(ctx, projectID, 1, learned)
		if err != nil {
			s.logger.Warn("cannot compose the limit 1 answer; no lower limit is offered", "error", err)
			return text, nil
		}
		lower = s.projectContextNotes(ctx, projectID, lower, lowerMemories, refused, failed, notRegular)
		parts[summaryAt].lowerFloor = responsePartsLen(lower) - len(lower[lowerAt].text)
		text, _, cutIDs = s.capProjectContextParts(ctx, projectID, memories, parts, s.searchResponseCap(), limit, limit)
	}
	return text, nil
}

func (s *Server) now() time.Time {
	if s.clock != nil {
		return s.clock().UTC()
	}
	return time.Now().UTC()
}

// ProjectContextAt returns what ghost_project_context answers for projectID at
// the given limit, reading the store at the instant now.
func ProjectContextAt(ctx context.Context, store provider.MemoryStore, projectID string, limit int, now time.Time) (string, error) {
	s := newMeasuredServer(store, now)
	return s.projectContextBlock(ctx, projectID, projectID, limit, nil, nil, nil)
}

// ProjectResourceAt is ProjectContextAt for the `ghost://project/{id}/context`
// resource, which the recall_project prompt shares: the same memory read at the
// resource's fixed caps, one passive request carrying the project-only and
// `_global`-only slices.
func ProjectResourceAt(ctx context.Context, store provider.MemoryStore, projectID string, now time.Time) (string, error) {
	s := newMeasuredServer(store, now)
	return s.buildProjectContext(ctx, projectID, "", s.searchResponseCap())
}

func newMeasuredServer(store provider.MemoryStore, now time.Time) *Server {
	return &Server{
		store:          store,
		logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		searchMaxBytes: searchResponseMaxBytes,
		clock:          func() time.Time { return now },
	}
}

func (s *Server) skippedImportNote(refused, failed, notRegular []string) string {
	if len(refused) == 0 && len(failed) == 0 && len(notRegular) == 0 {
		return ""
	}
	var out string
	if len(refused) > 0 {
		out += "\n\nClaude memory import skipped files (refused by the token guard): " + renderSkippedImportFiles(refused)
	}
	if len(failed) > 0 {
		out += "\n\nClaude memory import could not store (failed; a later ghost mcp init run retries): " + renderSkippedImportFiles(failed)
	}
	if len(notRegular) > 0 {
		out += "\n\nClaude memory import skipped files (not a regular file; never read): " + renderSkippedImportFiles(notRegular)
	}
	return out
}

func renderSkippedImportFiles(skipped []string) string {
	const maxNames = 10
	names := skipped
	more := 0
	if len(names) > maxNames {
		more = len(names) - maxNames
		names = names[:maxNames]
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = quoteData(name)
	}
	out := strings.Join(quoted, ", ")
	if more > 0 {
		out += fmt.Sprintf(" (+%d more)", more)
	}
	return out
}
