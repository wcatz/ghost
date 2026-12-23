package assemble

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestRunWithholdsRowsTheCallerReportsCovered: a row Request.Covered reports is
// withheld before the budget, with its own reason, so the bucket counts it as
// withheld and the freed slot goes to the next row.
func TestRunWithholdsRowsTheCallerReportsCovered(t *testing.T) {
	f := &fakeRetriever{set: passiveSet(
		projectCandidate("p1", 0.9),
		globalCandidate("g1", 0.5), globalCandidate("g2", 0.4), globalCandidate("g3", 0.3),
	)}
	req := passiveRequest()
	req.Covered = func(c memory.Candidate) bool { return c.ID == "g1" }
	res := run(t, f, req)

	var globals []string
	for _, it := range res.Items {
		if it.ID == "g1" {
			t.Fatalf("covered row g1 was admitted: %v", itemIDs(res.Items))
		}
		if it.Bucket == memory.GlobalProjectID {
			globals = append(globals, it.ID)
		}
	}
	if len(globals) != 2 || globals[0] != "g2" || globals[1] != "g3" {
		t.Errorf("globals = %v, want [g2 g3] (the slot g1 left goes to the next row)", globals)
	}
	tally := CountsFor(res.Trace, memory.GlobalProjectID, len(globals))
	if tally.Withheld != 1 || tally.Reason != ReasonHostInstructions {
		t.Errorf("global tally = %+v, want 1 withheld for %q", tally, ReasonHostInstructions)
	}
}

// TestWithheldNoteNamesHostInstructions: a bucket whose every row was covered
// says so, rather than calling the rows untrustworthy.
func TestWithheldNoteNamesHostInstructions(t *testing.T) {
	note := BucketTally{Withheld: 2, Reason: ReasonHostInstructions}.WithheldNote()
	if !strings.Contains(note, "instruction files") {
		t.Errorf("WithheldNote = %q, want it to name the host's instruction files", note)
	}
}

// TestAllCoveredPassiveReportsHostInstructions: an all-covered passive window
// is a withholding, not an absent match, so its verdict names the host
// instruction rule and its note matches the tally the session-start block
// already renders.
func TestAllCoveredPassiveReportsHostInstructions(t *testing.T) {
	f := &fakeRetriever{set: passiveSet(projectCandidate("p1", 0.9))}
	req := passiveRequest()
	req.Covered = func(memory.Candidate) bool { return true }
	res := run(t, f, req)

	if res.Outcome != OutcomeEmpty {
		t.Fatalf("outcome = %q, want %q", res.Outcome, OutcomeEmpty)
	}
	if res.Reason != ReasonHostInstructions {
		t.Errorf("reason = %q, want %q: covered rows were found and withheld, not absent", res.Reason, ReasonHostInstructions)
	}
	if strings.Contains(res.Abstention, "No matching memories found") {
		t.Errorf("abstention claims absence: %q", res.Abstention)
	}
	if !strings.Contains(res.Abstention, "instruction files") {
		t.Errorf("abstention = %q, want the host-instruction withholding sentence", res.Abstention)
	}
	if !strings.Contains(res.Abstention, "Every candidate") {
		t.Errorf("abstention = %q, want the all-candidates sentence when every removal is covered", res.Abstention)
	}
	if !strings.Contains(res.Response, "reason="+ReasonHostInstructions) {
		t.Errorf("response does not carry the host-instruction verdict:\n%s", res.Response)
	}
	note := EmptyNote(res)
	if note == "" || strings.Contains(note, "No matching memories found") || !strings.Contains(note, "instruction files") {
		t.Fatalf("EmptyNote = %q, want the host-instruction withholding note", note)
	}
	if want := CountsFor(res.Trace, "proj", 0).WithheldNote(); note != want {
		t.Errorf("EmptyNote and WithheldNote disagree:\n got %q\nwant %q", note, want)
	}
}

// TestMixedCoveredPassiveDoesNotClaimEveryCandidate: when covered rows are the
// leading predicate cause beside another removal, the verdict names the host
// instruction rule without claiming every candidate in the block restates it,
// and the session-start note still matches the assembler's own empty note.
func TestMixedCoveredPassiveDoesNotClaimEveryCandidate(t *testing.T) {
	coveredA := projectCandidate("p1", 0.9)
	coveredB := projectCandidate("p2", 0.8)
	scoped := projectCandidate("p3", 0.7)
	scoped.Scope = map[string]string{"environment": "development"}
	f := &fakeRetriever{set: passiveSet(coveredA, coveredB, scoped)}
	req := passiveRequest()
	req.Scope = map[string]string{"environment": "production"}
	req.Covered = func(c memory.Candidate) bool { return c.ID != "p3" }
	res := run(t, f, req)

	if res.Outcome != OutcomeEmpty {
		t.Fatalf("outcome = %q, want %q", res.Outcome, OutcomeEmpty)
	}
	if res.Reason != ReasonHostInstructions {
		t.Fatalf("reason = %q, want %q: covered rows lead the predicate drops", res.Reason, ReasonHostInstructions)
	}
	if strings.Contains(res.Abstention, "Every candidate") {
		t.Errorf("mixed-cause abstention claims every candidate restates the instruction files: %q", res.Abstention)
	}
	if !strings.Contains(res.Abstention, "Some candidates") || !strings.Contains(res.Abstention, "instruction files") {
		t.Errorf("abstention = %q, want the mixed host-instruction sentence", res.Abstention)
	}
	note := EmptyNote(res)
	if strings.Contains(note, "Every candidate") || !strings.Contains(note, "Some candidates") {
		t.Fatalf("EmptyNote = %q, want the mixed host-instruction note", note)
	}
	if want := CountsFor(res.Trace, "proj", 0).WithheldNote(); note != want {
		t.Errorf("EmptyNote and WithheldNote disagree on a mixed cause:\n got %q\nwant %q", note, want)
	}
}

// TestTiedCauseReadsTheSameInBothNotes: one covered row and one
// scope-contradicted row tie, so the verdict and the tally must pick the same
// cause, and "some candidates" is the sentence that stays true of both.
func TestTiedCauseReadsTheSameInBothNotes(t *testing.T) {
	covered := projectCandidate("p1", 0.9)
	scoped := projectCandidate("p2", 0.8)
	scoped.Scope = map[string]string{"environment": "development"}

	for name, rows := range map[string][]memory.Candidate{
		"covered first": {covered, scoped},
		"scoped first":  {scoped, covered},
	} {
		t.Run(name, func(t *testing.T) {
			req := passiveRequest()
			req.Scope = map[string]string{"environment": "production"}
			req.Covered = func(c memory.Candidate) bool { return c.ID == "p1" }
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			if res.Reason != ReasonHostInstructions {
				t.Errorf("reason = %q, want %q", res.Reason, ReasonHostInstructions)
			}
			note := EmptyNote(res)
			if !strings.Contains(note, "Some candidates") {
				t.Errorf("EmptyNote = %q, want the mixed host-instruction note", note)
			}
			if want := CountsFor(res.Trace, "proj", 0).WithheldNote(); note != want {
				t.Errorf("EmptyNote and WithheldNote disagree on a tie:\n got %q\nwant %q", note, want)
			}
		})
	}
}

// TestSplitValidityCausesCountTogether: expired and not-yet-open rows are one
// cause in the verdict, so the tally must not let a smaller cause outrank them
// by counting the two apart.
func TestSplitValidityCausesCountTogether(t *testing.T) {
	past, future := "2001-01-01 00:00:00", "2099-01-01 00:00:00"
	expired := projectCandidate("p1", 0.9)
	expired.ValidUntil = &past
	unopened := projectCandidate("p2", 0.8)
	unopened.ValidFrom = &future

	req := passiveRequest()
	req.Covered = func(c memory.Candidate) bool { return c.ID == "p3" || c.ID == "p4" }
	res := run(t, &fakeRetriever{set: passiveSet(expired, unopened,
		projectCandidate("p3", 0.7), projectCandidate("p4", 0.6))}, req)

	if res.Reason != reasonAllInvalid {
		t.Fatalf("reason = %q, want %q", res.Reason, reasonAllInvalid)
	}
	if got, want := CountsFor(res.Trace, "proj", 0).WithheldNote(), EmptyNote(res); got != want {
		t.Errorf("WithheldNote and EmptyNote disagree:\n got %q\nwant %q", got, want)
	}
}

// TestDedupedBesideCoveredDoesNotClaimEveryCandidate: a near-duplicate loser the
// retriever removed was never checked against the instruction files, so a bucket
// holding one beside a covered row cannot say every candidate restates a rule.
func TestDedupedBesideCoveredDoesNotClaimEveryCandidate(t *testing.T) {
	set := passiveSet(globalCandidate("g1", 0.9))
	set.DroppedLosers = []memory.DroppedLoser{droppedLoser(globalCandidate("gdup", 0.8), "g1")}
	req := passiveRequest()
	req.Budget.Slices = []Slice{{
		Bucket: memory.GlobalProjectID, MaxItems: 8, OverFetch: 16,
		Order: "pinned_importance_updated", DemotionThreshold: 0.85, DropDemotedLosers: true,
	}}
	req.Covered = func(c memory.Candidate) bool { return c.ID == "g1" }
	res := run(t, &fakeRetriever{set: set}, req)

	tally := CountsFor(res.Trace, memory.GlobalProjectID, 0)
	if tally.Withheld != 1 || tally.Deduped != 1 {
		t.Fatalf("tally = %+v, want 1 withheld beside 1 deduped", tally)
	}
	note := tally.WithheldNote()
	if !strings.Contains(note, "Some candidates") {
		t.Errorf("WithheldNote = %q, want the mixed host-instruction note", note)
	}
	if want := EmptyNote(res); note != want {
		t.Errorf("WithheldNote and EmptyNote disagree beside a deduped row:\n got %q\nwant %q", note, want)
	}
}

// TestDedupMajorityNamesDedupInTheVerdictOnly pins where the two readers part:
// near-duplicate drops outvote the covered row in the verdict, and have no vote
// in the tally, whose note still claims only some candidates.
func TestDedupMajorityNamesDedupInTheVerdictOnly(t *testing.T) {
	set := passiveSet(globalCandidate("g1", 0.9))
	set.DroppedLosers = []memory.DroppedLoser{
		droppedLoser(globalCandidate("gdup1", 0.8), "g1"),
		droppedLoser(globalCandidate("gdup2", 0.7), "g1"),
	}
	req := passiveRequest()
	req.Budget.Slices = []Slice{{
		Bucket: memory.GlobalProjectID, MaxItems: 8, OverFetch: 16,
		Order: "pinned_importance_updated", DemotionThreshold: 0.85, DropDemotedLosers: true,
	}}
	req.Covered = func(c memory.Candidate) bool { return c.ID == "g1" }
	res := run(t, &fakeRetriever{set: set}, req)

	if res.Reason != reasonAllDedupDropped {
		t.Errorf("verdict reason = %q, want %q", res.Reason, reasonAllDedupDropped)
	}
	tally := CountsFor(res.Trace, memory.GlobalProjectID, 0)
	if tally.Reason != ReasonHostInstructions || tally.Deduped != 2 {
		t.Errorf("tally = %+v, want reason %q beside 2 deduped", tally, ReasonHostInstructions)
	}
	if note := tally.WithheldNote(); !strings.Contains(note, "Some candidates") {
		t.Errorf("WithheldNote = %q, want the mixed host-instruction note", note)
	}
}
