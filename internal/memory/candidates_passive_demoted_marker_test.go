package memory

import (
	"context"
	"testing"
)

func TestCandidatesPassiveMarksReorderDemotedLoser(t *testing.T) {
	st := passiveFixture(t)
	ctx := context.Background()
	if err := st.CreateLink(ctx, "pp_beh_b", "pp_non_b", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("link: %v", err)
	}
	pol := projectPassivePolicy()
	pol.OverFetch = 6
	pol.ItemCap = 15
	pol.TwoPass = false
	pol.DemoteOnlyWhenOverCap = true
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	byID := make(map[string]Candidate, len(set.Rows))
	for _, c := range set.Rows {
		byID[c.ID] = c
	}
	if loser, ok := byID["pp_non_b"]; !ok || !loser.NearDuplicateDemoted {
		t.Errorf("pp_non_b = %+v, want the demoted near-duplicate loser marked", loser)
	}
	for _, id := range []string{"pp_beh_b", "pp_beh_a", "pp_non_a"} {
		if c, ok := byID[id]; !ok || c.NearDuplicateDemoted {
			t.Errorf("%s = %+v, want an unpaired row not marked as a demoted loser", id, c)
		}
	}
}
