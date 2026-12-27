package assemble

import "testing"

func TestBucketResultConflictBudgetTieKeepsBudgetReason(t *testing.T) {
	res := Result{
		Outcome: OutcomeEmpty,
		Reason:  ReasonNoMemories,
		Trace: &Trace{Decisions: []Decision{
			{ID: "a", ProjectID: "proj", Stage: stageConflicts, Reason: reasonContradictionSeparated},
			{ID: "b", ProjectID: "proj", Stage: stageBudget, Reason: reasonSliceBudget},
		}},
	}
	got := BucketResult(res, "proj")
	if got.Outcome != OutcomeEmpty || got.Reason != ReasonAllOverBudget {
		t.Fatalf("outcome/reason = (%q, %q), want (%q, %q)", got.Outcome, got.Reason, OutcomeEmpty, ReasonAllOverBudget)
	}
}

func TestBucketResultWindowExtraWithBudgetDropStaysAllOverBudget(t *testing.T) {
	res := Result{
		Outcome: OutcomeEmpty,
		Reason:  ReasonNoMemories,
		Trace: &Trace{
			Decisions: []Decision{
				{ID: "row", ProjectID: "proj", Stage: stageBudget, Reason: reasonBudgetDropped},
			},
			ValidityExcludedByBucket: map[string]int{"proj": 3},
		},
	}
	got := BucketResult(res, "proj")
	if got.Outcome != OutcomeEmpty || got.Reason != ReasonAllOverBudget {
		t.Fatalf("validity exclusion + budget drop: outcome/reason = (%q, %q), want (%q, %q)",
			got.Outcome, got.Reason, OutcomeEmpty, ReasonAllOverBudget)
	}
}

func TestBucketResultEligibleRowsNotFetchedSignalsNoCandidates(t *testing.T) {
	res := Result{
		Outcome: OutcomeEmpty,
		Reason:  ReasonNoMemories,
		Trace: &Trace{
			EligibleRowsNotFetchedByProject: map[string]int{"proj": 2},
		},
	}
	got := BucketResult(res, "proj")
	if got.Outcome != OutcomeEmpty || got.Reason != reasonNoCandidates {
		t.Fatalf("outcome/reason = (%q, %q), want (%q, %q)", got.Outcome, got.Reason, OutcomeEmpty, reasonNoCandidates)
	}

	res.Trace.EligibleRowsNotFetchedByProject["proj"] = 0
	got = BucketResult(res, "proj")
	if got.Outcome != OutcomeEmpty || got.Reason != ReasonNoMemories {
		t.Fatalf("zero eligible rows not fetched: outcome/reason = (%q, %q), want (%q, %q)", got.Outcome, got.Reason, OutcomeEmpty, ReasonNoMemories)
	}
}

func TestBucketResultIgnoresWindowExtraForProjectWithNoMemories(t *testing.T) {
	res := Result{
		Outcome: OutcomeEmpty,
		Reason:  ReasonNoMemories,
		Trace: &Trace{
			WindowExtra: map[string]int{"proj": 5},
		},
	}
	got := BucketResult(res, "proj")
	if got.Outcome != OutcomeEmpty || got.Reason != ReasonNoMemories {
		t.Fatalf("outcome/reason = (%q, %q), want (%q, %q)", got.Outcome, got.Reason, OutcomeEmpty, ReasonNoMemories)
	}
}
