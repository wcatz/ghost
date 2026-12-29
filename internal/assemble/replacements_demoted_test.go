package assemble

import "testing"

// TestRunPassiveDoesNotMoveADemotedReplacement: a named replacement that the
// retriever demoted as a near-duplicate loser stays behind unpaired rows.
func TestRunPassiveDoesNotMoveADemotedReplacement(t *testing.T) {
	rows := passiveRows("new", "old")
	rows[0].NearDuplicateDemoted = true
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, passiveRequest())
	if got := itemIDs(res.Items); !eq(got, []string{"new", "old"}) {
		t.Errorf("answer %v, want [new old]: the demoted replacement is not moved ahead", got)
	}
}

// TestRunPassiveDoesNotMoveADemotedOlderRow: a demoted loser that is the older
// row of a lexical pair is not lifted ahead of unpaired rows to meet its
// newer row either.
func TestRunPassiveDoesNotMoveADemotedOlderRow(t *testing.T) {
	rows := passiveRows("new", "x", "old")
	rows[2].NearDuplicateDemoted = true
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, passiveRequest())
	if got := itemIDs(res.Items); !eq(got, []string{"new", "x", "old"}) {
		t.Errorf("answer %v, want [new x old]: the demoted older row is not lifted ahead", got)
	}
}
