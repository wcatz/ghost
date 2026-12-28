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
