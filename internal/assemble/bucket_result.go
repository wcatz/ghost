package assemble

// BucketResult narrows a result to the rows and decisions of one bucket and
// recomputes its outcome and reason with the assembler's removal precedence.
// A bucket with kept rows is answerable. With no kept rows: response-fit and
// the dominant removal stage win first; then eligible rows that were not
// fetched yield no_candidates; then validity-excluded rows yield all_invalid;
// then any other drop yields no_candidates; otherwise the bucket is no_memories.
func BucketResult(res Result, bucket string) Result {
	out := res
	out.Items = nil
	for _, it := range res.Items {
		if it.ProjectID == bucket {
			out.Items = append(out.Items, it)
		}
	}
	if res.Trace != nil {
		tr := *res.Trace
		tr.Decisions = nil
		for _, d := range res.Trace.Decisions {
			if d.ProjectID == bucket {
				tr.Decisions = append(tr.Decisions, d)
			}
		}
		out.Trace = &tr
	}
	if len(out.Items) > 0 {
		out.Outcome = OutcomeAnswerable
		out.Reason = ReasonNotApplicable
		return out
	}
	out.Outcome = OutcomeEmpty
	out.Reason = ReasonNoMemories
	if out.Trace == nil {
		return out
	}
	counts, dropped := removalCountsForDecisions(out.Trace.Decisions)
	if counts.responseFit > 0 {
		out.Reason = reasonAllOverBudget
		return out
	}
	if _, reason := counts.dominantRemoval(); reason != "" {
		out.Reason = reason
		return out
	}
	if out.Trace.EligibleRowsNotFetchedByProject[bucket] > 0 {
		out.Reason = reasonNoCandidates
		return out
	}
	if out.Trace.ValidityExcludedByBucket[bucket] > 0 {
		out.Reason = ReasonAllInvalid
		return out
	}
	if dropped {
		out.Reason = reasonNoCandidates
	}
	return out
}

func removalCountsForDecisions(decisions []Decision) (removalCounts, bool) {
	var c removalCounts
	dropped := false
	for _, d := range decisions {
		if d.Kept {
			continue
		}
		dropped = true
		switch d.Stage {
		case stageValidity:
			c.validity++
		case stagePredicates:
			c.predicates++
			switch d.Reason {
			case causeCategory:
				c.category++
			case causeRetention:
				c.retention++
			case causeScope:
				c.scope++
			case ReasonHostInstructions:
				c.hostInstructions++
			}
		case stageConflicts:
			c.conflicts++
		case stageDedup:
			c.dedup++
		case stageDiversity:
			c.diversity++
		case stageBudget:
			c.budget++
		case stageResponseFit:
			c.responseFit++
		}
	}
	return c, dropped
}
