package assemble

const passiveAllInvalidSentence = "No sufficiently trustworthy memory found: the candidates this block was assembled from were " +
	"withheld as out of date, their validity windows having closed or not yet opened." +
	" The block was not empty before that — the answer is withheld, not absent."

// WithheldPointer is the instruction appended to a withholding note.
const WithheldPointer = " Call ghost_memories_list to see them, still marked with the window they carry."

const (
	hostInstructionsWithheldSentence = "Every candidate in this block restates a rule from the instruction files " +
		"this host already loaded, so none is repeated here."
	hostInstructionsMixedSentence = "Some candidates in this block restate a rule from the instruction files " +
		"this host already loaded, so they are not repeated here."
	hostInstructionsPointer = " Call ghost_memories_list to see them."
)

// BucketTally summarizes one bucket's fate in the assembled block.
type BucketTally struct {
	Shown       int
	RankedOut   int
	Withheld    int
	Beyond      int
	Deduped     int
	Excluded    int
	PinnedCut   int
	ByteCut     int
	Reason      string
	ReasonMixed bool
	AtLeast     bool
}

// Window returns the number of rows in the retrieval window for this bucket.
func (t BucketTally) Window() int {
	return t.Shown + t.RankedOut + t.Withheld + t.Deduped - t.Beyond - t.Excluded
}

// Total returns the total eligible rows for this bucket.
func (t BucketTally) Total() int {
	return t.Shown + t.RankedOut + t.Withheld + t.Deduped
}

// CountedAgainst folds store counts into the tally.
func (t BucketTally) CountedAgainst(eligible, excluded, overFetch int) BucketTally {
	got, _ := t.countedAgainst(eligible, excluded, overFetch)
	return got
}

// CountedAtLeast folds capped store counts into the tally and marks it as a lower bound.
func (t BucketTally) CountedAtLeast(eligible, excluded, overFetch int) BucketTally {
	got, ok := t.countedAgainst(eligible, excluded, overFetch)
	got.AtLeast = ok
	return got
}

func (t BucketTally) countedAgainst(eligible, excluded, overFetch int) (BucketTally, bool) {
	if eligible < 0 || excluded < 0 || excluded > eligible || eligible < t.Total() {
		t.ReasonMixed = true
		return t, false
	}
	inWindow := eligible - excluded
	fetched := inWindow
	if overFetch > 0 && overFetch < inWindow {
		fetched = overFetch
	}
	if beyond := inWindow - fetched; beyond > 0 {
		t.RankedOut += beyond
		t.Beyond += beyond
	}
	if excluded > 0 {
		if t.Withheld > 0 && t.Reason != validityExpired {
			t.ReasonMixed = true
		}
		t.Withheld += excluded
		t.Excluded += excluded
		if t.Reason == "" {
			t.Reason = validityExpired
		}
	}
	return t, true
}

// CountsFor tallies one bucket's fate from a trace.
func CountsFor(trace *Trace, bucket string, shown int) BucketTally {
	t := BucketTally{Shown: shown}
	if trace == nil {
		return t
	}
	t.PinnedCut = trace.PinnedCut[bucket]
	counts := make(map[string]int)
	order := make([]string, 0, 4)
	for _, d := range trace.Decisions {
		if d.ProjectID != bucket || d.Kept {
			continue
		}
		switch d.Stage {
		case stageDedup:
			t.Deduped++
		case stageBudget, stageResponseFit:
			t.RankedOut++
			if d.Stage == stageResponseFit {
				t.ByteCut++
			}
		default:
			t.Withheld++
			if _, seen := counts[d.Reason]; !seen {
				order = append(order, d.Reason)
			}
			counts[d.Reason]++
		}
	}
	t.Reason = dominantCause(counts, order)
	// A near-duplicate drop is not a withholding cause, but the row was never
	// checked against any of them, so no cause accounts for every candidate.
	t.ReasonMixed = len(counts) > 1 || t.Deduped > 0
	return t
}

// dominantCause picks a tally's reason: the two validity states are one cause,
// the predicates are compared as one stage and then among themselves, and a tie
// goes to the earlier stage. Near-duplicate drops have no vote here, unlike in
// the verdict, so when they outnumber every other cause the verdict is
// all_dedup_dropped while the tally names the largest of the others. order
// holds the causes in the order the trace first recorded them.
func dominantCause(counts map[string]int, order []string) string {
	best, bestN := validityExpired, counts[validityExpired]+counts[validityFuture]
	if counts[validityExpired] == 0 {
		best = validityFuture
	}
	predicate, predicates := dominantPredicate(counts)
	if predicates > bestN {
		best, bestN = predicate, predicates
	}
	for _, r := range order {
		switch r {
		case validityExpired, validityFuture, causeCategory, causeRetention, causeScope, ReasonHostInstructions:
			continue
		}
		if counts[r] > bestN {
			best, bestN = r, counts[r]
		}
	}
	if bestN == 0 {
		return ""
	}
	return best
}

// WithheldNote returns the note for a block whose project bucket was entirely
// withheld. A lower-bound tally may have missed expired rows, so it reads as
// mixed.
func (t BucketTally) WithheldNote() string {
	if t.Shown != 0 || t.Withheld == 0 || t.RankedOut-t.Beyond != 0 {
		return ""
	}
	return withheldSentence(t.Reason, t.ReasonMixed || t.AtLeast) + withheldPointer(t.Reason)
}

func withheldPointer(reason string) string {
	if reason == ReasonHostInstructions {
		return hostInstructionsPointer
	}
	return WithheldPointer
}

// EmptyNote returns the note for an empty result whose rows were found and withheld.
func EmptyNote(res Result) string {
	if res.Outcome != OutcomeEmpty || res.Reason == ReasonNoMemories {
		return ""
	}
	note := res.Abstention
	if note == "" {
		return "Ghost holds memories for this project, but none of them is current."
	}
	return note + withheldPointer(res.Reason)
}

func withheldSentence(reason string, mixed bool) string {
	p := &pipeline{passive: true}
	switch reason {
	case validityExpired, validityFuture:
		return p.abstention(OutcomeEmpty, reasonAllInvalid)
	case causeScope:
		return p.abstention(OutcomeEmpty, reasonAllOutOfScope)
	case ReasonHostInstructions:
		if mixed {
			return hostInstructionsMixedSentence
		}
		return hostInstructionsWithheldSentence
	default:
		return "No sufficiently trustworthy memory found: the candidates this block was assembled from were " +
			"withheld before the answer was assembled."
	}
}
