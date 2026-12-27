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
		Trace: &Trace{Decisions: []Decision{
			{ID: "row", ProjectID: "proj", Stage: stageBudget, Reason: reasonBudgetDropped},
		}},
	}
	// Set WindowExtra on the trace after creation
	if res.Trace != nil {
		if res.Trace.WindowExtra == nil {
			res.Trace.WindowExtra = map[string]int{}
		}
		res.Trace.WindowExtra["proj"] = 3
	}
	got := BucketResult(res, "proj")
	if got.Outcome != OutcomeEmpty || got.Reason != ReasonAllOverBudget {
		t.Fatalf("window extra + budget drop: outcome/reason = (%q, %q), want (%q, %q)",
			got.Outcome, got.Reason, OutcomeEmpty, ReasonAllOverBudget)
	}
}
