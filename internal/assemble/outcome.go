package assemble

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/wcatz/ghost/internal/memory"
)

const ftsRankFloor = 3

// The reason vocabulary. It is closed: a result that does not fit a reason here
// has a bug, not a new cause, and adding one is a contract change rather than a
// patch. The empty reasons name a stage; the non-empty ones name the state of
// the floor. It includes the exported ReasonHostInstructions, declared in
// pipeline.go because it is also a drop reason.
const (
	reasonNoMemories             = "no_memories"
	reasonNotApplicable          = "not_applicable"
	reasonNoCandidates           = "no_candidates"
	reasonRetrievalFailed        = "retrieval_failed"
	reasonVectorUnavailable      = "vector_backend_unavailable"
	reasonAllInvalid             = "all_invalid"
	reasonAllOutOfCategory       = "all_out_of_category"
	reasonAllOutOfRetention      = "all_out_of_retention"
	reasonAllOutOfScope          = "all_out_of_scope"
	reasonAllDedupDropped        = "all_dedup_dropped"
	reasonNearDuplicate          = "near_duplicate"
	reasonContradictionSeparated = "contradiction_separated"
	reasonDiversityDeferred      = "diversity_deferred"
	reasonDiversityBackfilled    = "diversity_backfilled"
	reasonAllDiversity           = "all_diversity_capped"
	reasonAllOverBudget          = "all_over_budget"
	reasonBelowFloor             = "below_floor"
	reasonFloorMet               = "floor_met"
	reasonNoFloorArm             = "no_floor_arm"
	reasonBudgetDropped          = "response_budget"
	reasonSliceBudget            = "slice_budget"
	reasonRelevanceCutoff        = "relevance_cutoff"
	reasonLegConsensus           = "leg_consensus"
	reasonNothingClearedBar      = "nothing_cleared_the_bar"
	reasonRetrievalPartial       = "retrieval_partial"
)

func floorsOf(req Request) Floors {
	return Floors{
		FTSRankMax:   ftsRankFloor,
		VectorCosine: req.AbstainCosine,
		VectorArmOn:  req.AbstainCosine > 0,
	}
}

func (p *pipeline) satisfiesFloor(id string, f Floors) bool {
	sig, ok := p.trace.Signals[id]
	if !ok {
		return false
	}
	if sig.FTSRank >= 0 && sig.FTSRank <= f.FTSRankMax {
		return true
	}
	if !f.VectorArmOn {
		return false
	}
	c, ok := p.rowByID(id)
	if !ok {
		return false
	}
	cos, has := p.rowCosine(c)
	return has && cos >= float64(f.VectorCosine)
}

func (p *pipeline) rowByID(id string) (memory.Candidate, bool) {
	for _, c := range p.rows {
		if c.ID == id {
			return c, true
		}
	}
	return memory.Candidate{}, false
}

func (p *pipeline) legInPlay(name string) bool {
	leg := p.set.Legs[name]
	return leg.Applicable && leg.Attempted && leg.Available
}

func (p *pipeline) vectorLegInPlay() bool { return p.legInPlay("vector") }

func (p *pipeline) legFailed(name string) bool {
	leg := p.set.Legs[name]
	return leg.Applicable && leg.Attempted && !leg.Available
}

func (p *pipeline) legNeverRan(name string) bool {
	leg := p.set.Legs[name]
	return leg.Applicable && !leg.Attempted
}

func (p *pipeline) retrievalPartial() bool {
	return p.legFailed("fts") || p.legFailed("vector")
}

func (p *pipeline) emptyReason() string {
	if len(p.set.Rows) > 0 {
		if p.droppedBy[stageResponseFit] > 0 {
			return reasonAllOverBudget
		}
		return p.removalReason()
	}
	if p.set.ValidityExcluded > 0 {
		return reasonAllInvalid
	}
	if p.set.ScopeExcluded > 0 {
		return reasonAllOutOfScope
	}
	if p.legNeverRan("vector") && !p.legFailed("fts") &&
		(p.passive || memory.HasFTSTerm(p.req.Query)) {
		return reasonVectorUnavailable
	}
	if p.legFailed("fts") || p.legFailed("vector") {
		return reasonRetrievalFailed
	}
	if p.passive {
		return reasonNoMemories
	}
	return reasonNoCandidates
}

func (p *pipeline) removalReason() string {
	if p.noAnswer != nil && p.droppedBy[stageBudget] == 0 {
		return reasonNothingClearedBar
	}
	stage, reason := p.dominantRemoval()
	if stage == "" {
		return reasonNoCandidates
	}
	return reason
}

type removalCounts struct {
	validity, predicates, conflicts, dedup, diversity, budget, responseFit int
	category, retention, scope, hostInstructions                           int
}

func (p *pipeline) removalCounts() removalCounts {
	return removalCounts{
		validity:         p.droppedBy[stageValidity],
		predicates:       p.droppedBy[stagePredicates],
		conflicts:        p.droppedBy[stageConflicts],
		dedup:            p.droppedBy[stageDedup],
		diversity:        p.droppedBy[stageDiversity],
		budget:           p.droppedBy[stageBudget],
		responseFit:      p.droppedBy[stageResponseFit],
		category:         p.droppedBy[dropCategory],
		retention:        p.droppedBy[dropRetention],
		scope:            p.droppedBy[dropScope],
		hostInstructions: p.droppedBy[dropHostInstructions],
	}
}

func (p *pipeline) dominantRemoval() (string, string) {
	return p.removalCounts().dominantRemoval()
}

func (c removalCounts) dominantRemoval() (string, string) {
	type cause struct {
		stage, reason string
		count         int
	}
	candidates := []cause{
		{stage: stageValidity, reason: reasonAllInvalid, count: c.validity},
		{stage: stagePredicates, reason: c.predicateReason(), count: c.predicates},
		{stage: stageDedup, reason: reasonAllDedupDropped, count: c.dedup},
		{stage: stageDiversity, reason: reasonAllDiversity, count: c.diversity},
		{stage: stageBudget, reason: reasonAllOverBudget, count: c.budget},
		{stage: stageConflicts, reason: reasonContradictionSeparated, count: c.conflicts},
	}
	best := cause{}
	for _, candidate := range candidates {
		if candidate.count > best.count {
			best = candidate
		}
	}
	if best.reason == "" {
		return "", ""
	}
	return best.stage, best.reason
}

func (c removalCounts) predicateReason() string {
	cause, _ := dominantPredicate(map[string]int{
		causeCategory:          c.category,
		causeRetention:         c.retention,
		causeScope:             c.scope,
		ReasonHostInstructions: c.hostInstructions,
	})
	switch cause {
	case causeCategory:
		return reasonAllOutOfCategory
	case causeRetention:
		return reasonAllOutOfRetention
	case causeScope:
		return reasonAllOutOfScope
	}
	return cause
}

// dominantPredicate picks the predicate cause a withholding sentence names, from
// removals counted by decision reason, and returns it with the removals of all
// predicate causes together. The verdict and BucketTally both select through it,
// so they make the same choice among the predicate causes; which stage wins
// overall is decided by each reader (see dominantCause). A tie goes to the host
// instructions: "some candidates restate the loaded rules" stays true of a mixed
// window, where "nothing matched the requested scope" would not.
func dominantPredicate(counts map[string]int) (string, int) {
	best, bestN, total := "", 0, 0
	for _, cause := range []string{ReasonHostInstructions, causeCategory, causeRetention, causeScope} {
		n := counts[cause]
		total += n
		if n > bestN {
			best, bestN = cause, n
		}
	}
	return best, total
}

// hostInstructionsAccountForAllRemovals reports whether every removed
// candidate was dropped because it restates the host's loaded instruction
// files, so a sentence about every candidate remains true. A query read counts
// expired rows only for a leg that returned nothing, so it cannot rule them out
// and never claims every candidate. A passive census that stopped at its cap
// cannot rule them out either.
func (p *pipeline) hostInstructionsAccountForAllRemovals() bool {
	host := p.droppedBy[dropHostInstructions]
	if !p.passive || host == 0 || p.set.ValidityCensusCapped {
		return false
	}
	total := p.set.ValidityExcluded
	for _, stage := range removalStages {
		total += p.droppedBy[stage]
	}
	return host == total
}

func (p *pipeline) armValues() (ftsApplied, vectorApplied bool) {
	for _, it := range p.items {
		sig, ok := p.trace.Signals[it.ID]
		if !ok {
			continue
		}
		if sig.FTSRank >= 0 {
			ftsApplied = true
		}
		if c, ok := p.rowByID(it.ID); ok {
			if _, has := p.rowCosine(c); has {
				vectorApplied = true
			}
		}
	}
	return ftsApplied, vectorApplied
}

func (p *pipeline) verdict() (Outcome, string) {
	if len(p.items) == 0 {
		p.trace.Floors.FTSApplied = false
		return OutcomeEmpty, p.emptyReason()
	}
	if p.retrievalPartial() {
		return OutcomeAnswerable, reasonRetrievalPartial
	}
	ftsApplied, vectorValue := p.armValues()
	p.trace.Floors.FTSApplied = ftsApplied
	if p.passive {
		p.trace.Floors.FTSApplied = false
		p.trace.Floors.VectorApplied = false
		return OutcomeAnswerable, reasonNotApplicable
	}
	if !ftsApplied && (!p.trace.Floors.VectorArmOn || !vectorValue) {
		return OutcomeAnswerable, reasonNoFloorArm
	}
	for _, it := range p.items {
		if p.satisfiesFloor(it.ID, p.trace.Floors) {
			return OutcomeAnswerable, reasonFloorMet
		}
	}
	return OutcomeWeak, reasonBelowFloor
}

func (p *pipeline) absenceNote() string {
	var advice []string
	if p.req.Budget.MaxItems > 0 {
		advice = append(advice, "widen the limit")
	}
	if len(p.req.Scope) > 0 {
		advice = append(advice, "drop the scope filter")
	}
	if p.req.Category != "" {
		advice = append(advice, "drop the category filter")
	}
	if p.req.Retention != "" {
		advice = append(advice, "drop the retention filter")
	}
	note := "Ghost memory: no match within the searched window"
	if len(advice) > 0 {
		note += " \u2014 " + strings.Join(advice, " or ")
	}
	return note + ". This is not evidence that nothing exists."
}

func (p *pipeline) coverageComplete() bool {
	for _, name := range []string{"fts", "vector"} {
		leg := p.set.Legs[name]
		if !leg.Applicable {
			continue
		}
		if name == "vector" && !leg.Attempted && !p.passive &&
			!memory.HasFTSTerm(p.req.Query) {
			continue
		}
		if !leg.Attempted || !leg.Available || leg.Truncated || !leg.CoverageComplete {
			return false
		}
	}
	return true
}

const perStageNote = "The note below breaks the removals down per stage."

func (p *pipeline) breakdownNote() string {
	if !p.breakdownLeads() {
		return ""
	}
	return formatNote("%d candidate rows were removed and none reached the answer: %s",
		len(p.dropped), p.removalBreakdown())
}

func (p *pipeline) stageNote() string {
	if !p.breakdownLeads() {
		return ""
	}
	notes := p.notes()
	if len(notes) == 0 || notes[0] != p.breakdownNote() {
		return ""
	}
	return " " + perStageNote
}

func (p *pipeline) abstention(outcome Outcome, reason string) string {
	switch outcome {
	case OutcomeWeak:
		return "These matches are weak: no returned row cleared the relevance floor, so do not rely on them for " +
			"this question — verify against the source before acting."
	case OutcomeEmpty:
		switch reason {
		case reasonNoCandidates:
			if !p.coverageComplete() {
				return p.absenceNote()
			}
			return "No matching memories found."
		case reasonRetrievalFailed:
			return "This search is incomplete: a retrieval leg failed, so it is unknown whether anything matches. " +
				"The answer is not an absence — retry, or read the log."
		case reasonVectorUnavailable:
			return "This search is incomplete: the vector leg could not run, so only the keyword leg ran and " +
				"it may be less complete than a hybrid one. The query was not wrong — the answer is " +
				"incomplete, not absent."
		case reasonNoMemories:
			return "No memories in the over-fetched window: the rows this block was assembled from came back empty, " +
				"so nothing is injected. That describes the window, not the store — a store with memories behind a " +
				"narrower scope, an expired validity window or a category this session did not read would look the same."
		case reasonAllInvalid:
			if p.passive {
				return passiveAllInvalidSentence
			}
			return "No sufficiently trustworthy memory found: the candidates this search found were withheld as out " +
				"of date, their validity windows having closed or not yet opened." + p.stageNote() + " The query was " +
				"not wrong — the answer is withheld, not absent."
		case reasonNothingClearedBar:
			return fmt.Sprintf("No memory answers this: nothing cleared the bar. The best vector match scored cosine "+
				"%.3f, below the %.3f no-answer bar (context.no_answer_cosine), so the %d candidate(s) found "+
				"were withheld rather than shown. The query was not wrong \u2014 the store holds nothing close "+
				"enough to answer it; set the bar to 0 to see the rows anyway.%s",
				p.noAnswer.top, p.noAnswer.bar, p.noAnswer.withheld, p.stageNote())
		case reasonAllOutOfCategory:
			return "No sufficiently trustworthy memory found: nothing found passed the category filter." +
				p.stageNote()
		case reasonAllOutOfRetention:
			return "No sufficiently trustworthy memory found: nothing found was in the requested retention tier " +
				"(" + p.req.Retention + ")." + p.stageNote()
		case reasonAllOutOfScope:
			if p.passive {
				return "No sufficiently trustworthy memory found: nothing found matched the requested scope."
			}
			if p.coverageComplete() {
				return "No sufficiently trustworthy memory found: nothing found matched the requested scope." +
					p.stageNote()
			}
			return "No sufficiently trustworthy memory found in the searched window: nothing found matched the requested scope (incomplete search)." +
				p.stageNote()
		case ReasonHostInstructions:
			if p.hostInstructionsAccountForAllRemovals() {
				return hostInstructionsWithheldSentence
			}
			return hostInstructionsMixedSentence
		case reasonAllOverBudget:
			if p.droppedBy[stageResponseFit] > 0 {
				return fmt.Sprintf("No sufficiently trustworthy memory found: the candidates this search found "+
					"were cut by the response budget of %d bytes, which no search argument changes \u2014 ask for "+
					"fewer results.%s", p.req.Budget.MaxBytes, p.stageNote())
			}
			if p.dominantBudgetBound() == boundSliceBytes {
				return "No sufficiently trustworthy memory found: a per-bucket CONTENT byte cap cut the " +
					"candidates this search found. Raising the row limit would not help \u2014 it admits rows this " +
					"cap cuts again \u2014 so raise the bucket's byte cap, or ask for shorter memories." +
					p.stageNote()
			}
			return "No sufficiently trustworthy memory found: the item budget cut the candidates this search " +
				"found. Raise the limit to see them." + p.stageNote()
		}
		return "No sufficiently trustworthy memory found: every candidate this search found was removed before the " +
			"answer was assembled. " + p.removalBreakdown() + "."
	}
	return ""
}

func (p *pipeline) dominantBudgetBound() string {
	best, bestN := "", 0
	for _, bound := range []string{boundSliceItems, boundSliceBytes, boundTotalItems} {
		if n := p.droppedByBound[bound]; n > bestN || (n == bestN && n > 0 && bound == boundSliceBytes) {
			best, bestN = bound, n
		}
	}
	return best
}

func (p *pipeline) qualifierBlock() string {
	if len(p.qualifiers) == 0 {
		return ""
	}
	return strings.Join(p.qualifiers, "\n") + "\n\n"
}

func cosineField(v float32) string {
	if fixed := strconv.FormatFloat(float64(v), 'f', 3, 32); fixed != "0.000" || v == 0 {
		return fixed
	}
	return strconv.FormatFloat(float64(v), 'g', -1, 32)
}

func (p *pipeline) machineLine(outcome Outcome, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[ghost:outcome=%s reason=%s", outcome, reason)
	if p.trace.Floors.FTSApplied {
		fmt.Fprintf(&b, " floor_fts_rank=%d", p.trace.Floors.FTSRankMax)
	} else {
		b.WriteString(" floor_fts_rank=not_applied")
	}
	switch {
	case p.passive:
		b.WriteString(" abstain_cosine=not_applied")
	case p.trace.Floors.VectorApplied:
		fmt.Fprintf(&b, " abstain_cosine=%s", cosineField(p.trace.Floors.VectorCosine))
	case p.trace.Floors.VectorArmOn:
		b.WriteString(" abstain_cosine=not_applied")
	default:
		b.WriteString(" abstain_cosine=off")
	}
	fmt.Fprintf(&b, " candidates=%d admitted=%d legs=%s tokens_est=%d",
		len(p.set.Rows), len(p.items), p.legSummary(), totalTokens(p.items))
	if p.retrievalPartial() {
		b.WriteString(" retrieval_partial")
	}
	b.WriteString("]")
	return b.String()
}

func (p *pipeline) legSummary() string {
	parts := make([]string, 0, 2)
	for _, name := range []string{"fts", "vector"} {
		leg := p.set.Legs[name]
		state := "absent"
		switch {
		case leg.Applicable && leg.Attempted && leg.Available:
			state = "ok"
		case leg.Applicable && leg.Attempted:
			state = "failed"
		case leg.Applicable:
			state = "not_run"
		}
		parts = append(parts, name+":"+state)
	}
	return strings.Join(parts, ",")
}

func totalTokens(items []Item) int {
	n := 0
	for _, it := range items {
		n += it.Tokens
	}
	return n
}

func filterCaveat(category, retention string, scope map[string]string) string {
	var filters []string
	if category != "" {
		filters = append(filters, "category")
	}
	if retention != "" {
		filters = append(filters, "retention")
	}
	if len(scope) > 0 {
		filters = append(filters, "scope")
	}
	if len(filters) == 0 {
		return ""
	}

	which := "the " + filters[0] + " filter"
	verb := "was"
	if len(filters) > 1 {
		which = "the " + strings.Join(filters, " and ") + " filters"
		verb = "were"
	}
	next := "raise the limit"
	if category != "" || retention != "" {
		next += " or use ghost_memories_list for exhaustive browsing"
	}
	return "(Note: " + which + " " + verb + " applied to a finite search window, so further matches may exist beyond the retrieved candidates — " + next + ".)"
}

func assemblerNotes(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	var b strings.Builder
	for _, note := range notes {
		b.WriteString("\n(Note: ")
		b.WriteString(note)
		b.WriteString(")")
	}
	return b.String()
}

func (p *pipeline) failedLegs() string {
	var failed []string
	for _, name := range []string{"fts", "vector"} {
		if p.legFailed(name) {
			failed = append(failed, name+" leg: "+p.set.Legs[name].Err)
		}
	}
	return strings.Join(failed, "; ")
}

func (p *pipeline) response(res Result) string {
	var b strings.Builder
	b.WriteString(p.qualifierBlock())
	switch {
	case len(res.Items) == 0:
		b.WriteString(res.Abstention)
		b.WriteString(p.filterCaveat(res.Reason))
		b.WriteString(assemblerNotes(res.Notes))
	case res.Outcome == OutcomeWeak:
		for _, it := range res.Items {
			b.WriteString(it.Line())
			b.WriteString("\n")
		}
		b.WriteString("\n")
		b.WriteString(res.Abstention)
		b.WriteString(p.filterCaveat(res.Reason))
	default:
		for _, it := range res.Items {
			b.WriteString(it.Line())
			b.WriteString("\n")
		}
		if legs := p.failedLegs(); legs != "" {
			b.WriteString("\nWarning: this answer is incomplete — one retrieval leg failed, so matches it would have found are missing (")
			b.WriteString(legs)
			b.WriteString(").\n")
		}
		b.WriteString(p.filterCaveat(res.Reason))
	}
	b.WriteString(p.responseCutNotice())
	if res.Machine != "" {
		b.WriteString("\n" + res.Machine + "\n")
	}
	return b.String()
}

// CutNotice is the parenthesised sentence every response the byte budget cuts
// ends its body with — the last line of a listing, and for a search answer the
// line just above the machine-readable verdict line, which stays last. It names
// how many WHOLE rows went, the budget they were fitted to and the caller's own
// advice for reaching the rest. It is exported because two renderers emit the
// same cut: the assembler's response-fit post-pass trims a query answer, and
// `capResponseParts` trims the five row-rendering listing tools, and one
// sentence built in one place is how the two cannot spell the same cut two ways.
func CutNotice(cut, budget int, advice string) string {
	verb := "rows were"
	if cut == 1 {
		verb = "row was"
	}
	return fmt.Sprintf("(%d %s cut from the end of this answer to stay within the %d-byte response "+
		"budget, which bounds the answer and not what is stored. %s)", cut, verb, budget, advice)
}

const searchFitAdvice = "Ask for fewer results (a lower `limit`) or narrow the query to see the rest."

func (p *pipeline) responseCutNotice() string {
	if p.passive || len(p.items) == 0 {
		return ""
	}
	cut := p.droppedBy[stageResponseFit]
	if p.firstKept {
		return "\n\n" + p.firstKeptNotice()
	}
	if cut <= 0 {
		return ""
	}
	return "\n\n" + CutNotice(cut, p.req.Budget.MaxBytes, searchFitAdvice)
}

// FirstKept describes the one over-budget answer a byte budget still returns:
// its protected row — the first row, or the first pinned row — is kept whole
// rather than dropped, so the caller has something to read.
type FirstKept struct {
	Cut      int    // rows cut before the protected one
	Budget   int    // the response budget the answer was fitted to
	Which    string // "first row" or "first pinned row"
	Where    string // where the cut rows came from, e.g. "from the end of this answer,"
	Tool     string // the kind of call, e.g. "search" or "listing"
	RowAlone bool
}

// FirstKeptNotice is the parenthesised sentence for a FirstKept answer. It is
// exported for the reason CutNotice is: the assembler's response-fit post-pass
// and `capResponseParts` both keep a protected row whole, and one sentence built
// in one place is how the two cannot describe the same case two ways. It names
// no advice, because the usual lever — fewer results — cannot shrink a single
// row and naming it would send the caller to a call that comes back the same.
func FirstKeptNotice(k FirstKept) string {
	lead := "The " + k.Which
	if k.Cut > 0 {
		verb := "rows were"
		if k.Cut == 1 {
			verb = "row was"
		}
		lead = fmt.Sprintf("%d %s cut %s and the %s", k.Cut, verb, k.Where, k.Which)
	}
	if k.RowAlone {
		return fmt.Sprintf("(%s alone is larger than the %d-byte response budget, so it is shown in full "+
			"rather than dropped; no %s argument makes one row smaller.)", lead, k.Budget, k.Tool)
	}
	return fmt.Sprintf("(%s fits the %d-byte response budget, but not with the rest of this answer around "+
		"it, so it is shown in full over the budget rather than dropped.)", lead, k.Budget)
}

func (p *pipeline) firstKeptNotice() string {
	return FirstKeptNotice(FirstKept{
		Cut:      p.droppedBy[stageResponseFit],
		Budget:   p.req.Budget.MaxBytes,
		Which:    "first row",
		Where:    "from the end of this answer,",
		Tool:     "search",
		RowAlone: len(p.items) > 0 && len(p.items[0].Line()) > p.req.Budget.MaxBytes,
	})
}

func (p *pipeline) filterCaveat(reason string) string {
	if reason == reasonAllOutOfScope && p.coverageComplete() {
		return ""
	}
	if len(p.items) > 0 && (p.req.Budget.MaxItems <= 0 || len(p.items) >= p.req.Budget.MaxItems) {
		return ""
	}
	if p.droppedBy[stageResponseFit] > 0 {
		return ""
	}
	caveat := filterCaveat(p.req.Category, p.req.Retention, p.req.Scope)
	if caveat == "" {
		return ""
	}
	return "\n\n" + caveat
}

// stranded is the position of the lowest row that names a replacement while the
// block carries none that keeps it marked, or -1. It applies only when the category caps
// changed the selection or held a note past a cap. A row stays where
// shown, the rows of the block fitted without caps, holds it and not the note:
// the caps are not what left it unmarked. An exempt row keeps its slot.
func (p *pipeline) stranded(shown map[string]bool) int {
	if p.uncapped == nil || len(p.rows) != len(p.items) {
		return -1
	}
	present := map[string]bool{}
	for _, c := range p.rows {
		present[c.ID] = true
	}
	for i := len(p.rows) - 1; i >= 0; i-- {
		c := p.rows[i]
		if capExempt(c) || !unmarked(c, present) {
			continue
		}
		if !shown[c.ID] || slices.ContainsFunc(markersOf(c), func(id string) bool { return shown[id] }) {
			return i
		}
	}
	return -1
}

// capsCost reports that the block fitted under category caps lacks a row that
// without, the same block fitted without them, shows within its cap. A block
// that meets a reserve better than without does costs nothing: the reserve is
// what took the room.
func (p *pipeline) capsCost(without *pipeline) bool {
	budget := p.req.Budget
	if meetsMore(p.items, without.items, budget.ReserveByProject, false) ||
		meetsMore(p.items, without.items, budget.ReservePinnedByProject, true) {
		return false
	}
	carried := map[string]bool{}
	for _, c := range p.rows {
		carried[c.ID] = true
	}

	// Exempt rows fill their cap first, but only the ones that block shows.
	type bucketCategory struct{ bucket, category string }
	count := map[bucketCategory]int{}
	for i, c := range without.rows {
		if capExempt(c) {
			count[bucketCategory{without.capBucket(i), c.Category}]++
		}
	}
	for i, c := range without.rows {
		bucket := without.capBucket(i)
		capN, capped := nonBehaviorCategoryCap(without.sliceFor(bucket), c.Category)
		overCap := false
		if capped && !capExempt(c) {
			key := bucketCategory{bucket, c.Category}
			overCap = count[key] >= capN
			count[key]++
		}
		if !overCap && !carried[c.ID] {
			return true
		}
	}
	return false
}

// meetsMore reports that a holds more of some project's reserve than b does.
func meetsMore(a, b []Item, reserve map[string]int, pinnedOnly bool) bool {
	inA, inB := reserveCounts(a, reserve, pinnedOnly), reserveCounts(b, reserve, pinnedOnly)
	for project, n := range reserve {
		if min(inA[project], n) > min(inB[project], n) {
			return true
		}
	}
	return false
}

// unnamedBeyondCap is the position of the lowest held note that is past its
// category cap and that no remaining row names any more, or -1.
func (p *pipeline) unnamedBeyondCap() int {
	if len(p.held) == 0 || len(p.rows) != len(p.items) {
		return -1
	}
	carried := map[string]bool{}
	for _, c := range p.rows {
		carried[c.ID] = true
	}
	unnamed := unnamedHeld(p.rows, carried, p.held)
	for i := len(p.rows) - 1; i >= 0; i-- {
		if !unnamed[p.rows[i].ID] {
			continue
		}
		bucket, category := p.capBucket(i), p.rows[i].Category
		capN, capped := nonBehaviorCategoryCap(p.sliceFor(bucket), category)
		if !capped {
			continue
		}
		n := 0
		for j, c := range p.rows {
			if c.Category == category && p.capBucket(j) == bucket {
				n++
			}
		}
		if n > capN {
			return i
		}
	}
	return -1
}

// fitResponse fits the block to the response budget. Where category caps changed
// what the block carries, it fits the block without them first, and answers with
// that one if the caps would cost a row it shows.
func (p *pipeline) fitResponse(base Result) (Result, error) {
	without := p.uncapped
	if without == nil {
		return p.fitBytes(base, nil)
	}
	var saveFrame func() func()
	var restoreOriginal func()
	if p.req.Budget.SaveFrame != nil {
		saveFrame = p.req.Budget.SaveFrame
		restoreOriginal = saveFrame()
	}
	plainBase := base
	plainBase.Items, plainBase.Trace, plainBase.Notes = without.items, without.trace, without.notes()
	plain, plainErr := without.fitBytes(plainBase, nil)
	var restorePlain func()
	if saveFrame != nil {
		restorePlain = saveFrame()
		restoreOriginal()
	}
	// An error means that block cannot be built, so it shows no row.
	shown := map[string]bool{}
	if plainErr == nil {
		for _, it := range without.items {
			shown[it.ID] = true
		}
	}
	res, err := p.fitBytes(base, shown)
	if plainErr == nil && (err != nil || p.capsCost(without)) {
		if restorePlain != nil {
			restorePlain()
		}
		*p = *without
		return plain, nil
	}
	return res, err
}

// fitBytes is the byte fit of one block. shown is the rows of the block fitted
// without category caps, and is nil where this is that block or there is none.
func (p *pipeline) fitBytes(base Result, shown map[string]bool) (Result, error) {
	p.trace.Floors.VectorApplied = p.trace.Floors.VectorArmOn && p.vectorLegInPlay()

	in := len(p.items)
	res := base
	dropped := []string(nil)
	var fitNotes []string
	prev := p.notes()
	var impossible bool

	measure := func(items []Item) int {
		p.markConflicts()
		p.markSuperseded()
		p.markMaybeReplaced()
		res.Items = p.items
		res.Notes = p.notes()
		res.Tokens = totalTokens(p.items)
		res.Outcome, res.Reason = p.verdict()
		res.Abstention = p.abstention(res.Outcome, res.Reason)
		res.Machine = p.machineLine(res.Outcome, res.Reason)
		res.Response = p.response(res)
		res.Bytes = len(res.Response)

		fitNotes = append(fitNotes, vanished(prev, res.Notes)...)
		prev = res.Notes
		measured := res.Bytes
		if p.req.Budget.Measure != nil {
			measured = p.req.Budget.Measure(items, p.trace)
		}
		return measured
	}

	remove := func(at int) {
		lowest := p.items[at]
		p.items = append(p.items[:at:at], p.items[at+1:]...)
		if len(p.rows) > at {
			p.rows = append(p.rows[:at:at], p.rows[at+1:]...)
		}
		p.dropped[lowest.ID] = reasonBudgetDropped
		p.droppedBy[stageResponseFit]++
		p.trace.decide(lowest.ID, lowest.ProjectID, stageResponseFit, reasonBudgetDropped, lowest.Score)
		if lowest.Pinned {
			if n := len(p.trace.Decisions); n > 0 {
				p.trace.Decisions[n-1].Pinned = true
			}
			if p.passive {
				// A byte-cap cut ends the pin's slot guarantee like a row-cap cut.
				p.trace.addPinnedCut(lowest.ProjectID, 1)
			}
		}
		dropped = append(dropped, lowest.ID)
	}

	// settle removes, one at a time, the rows the last removal left stranded and
	// the held notes it left unnamed.
	settle := func() {
		for {
			at := p.stranded(shown)
			if at < 0 {
				at = p.unnamedBeyondCap()
			}
			if at < 0 {
				return
			}
			remove(at)
		}
	}

	cut := func(items []Item, at int) []Item {
		remove(at)
		settle()
		return p.items
	}

	giveWay := func() bool {
		if p.req.Budget.GiveWay != nil && p.req.Budget.GiveWay() {
			return true
		}
		switch {
		case p.req.Budget.Measure != nil:
			return false
		case len(res.Notes) > 0:
			p.noteCut++
			return true
		default:
			impossible = true
			return false
		}
	}

	// A row can be stranded before any byte cut: the slice bounds already cut its
	// note, and the block without caps drops the row only in its own fit.
	settle()

	kept, outcome := FitItems(p.items, p.req.Budget, measure, p.allCutFraming, cut, giveWay, p.req.Budget.Measure == nil || p.req.Budget.KeepLastRow)
	p.items = kept

	switch outcome {
	case FitFramingIsTheExcess:
		p.trace.record(stageResponseFit, in, len(p.items), dropped, fitNotes...)
		p.trace.Notes = res.Notes
		return res, nil
	case FitLastRowKept:
		p.firstKept = true
		res.Response = p.response(res)
		res.Bytes = len(res.Response)
		p.trace.record(stageResponseFit, in, len(p.items), dropped, fitNotes...)
		p.trace.Notes = res.Notes
		return res, nil
	case FitNoRowsLeft:
		if impossible {
			return Result{}, ErrResponseBudgetExceeded
		}
		p.trace.record(stageResponseFit, in, len(p.items), dropped, fitNotes...)
		p.trace.Notes = res.Notes
		return res, nil
	}

	p.trace.record(stageResponseFit, in, len(p.items), dropped, fitNotes...)
	p.trace.Notes = res.Notes
	return res, nil
}

func (p *pipeline) allCutFraming() int {
	if p.req.Budget.Measure == nil || p.req.Budget.FramingCeiling <= 0 || len(p.items) == 0 {
		return 0
	}
	return p.req.Budget.Measure(nil, p.allCutTrace())
}

func (p *pipeline) allCutTrace() *Trace {
	t := *p.trace
	t.Decisions = append(make([]Decision, 0, len(p.trace.Decisions)+len(p.items)), p.trace.Decisions...)
	// Cloned because t shares the map with the real trace.
	t.PinnedCut = maps.Clone(p.trace.PinnedCut)
	for _, it := range p.items {
		t.decide(it.ID, it.ProjectID, stageResponseFit, reasonBudgetDropped, it.Score)
		if p.passive && it.Pinned {
			t.addPinnedCut(it.ProjectID, 1)
		}
	}
	return &t
}

func vanished(before, after []string) []string {
	if len(before) == 0 {
		return nil
	}
	kept := make(map[string]bool, len(after))
	for _, n := range after {
		kept[n] = true
	}
	var gone []string
	for _, n := range before {
		if !kept[n] {
			gone = append(gone, n)
		}
	}
	return gone
}
