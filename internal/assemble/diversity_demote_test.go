package assemble

import (
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestDiversityKeepsDemotedNearDuplicateBehindUnpairedRows(t *testing.T) {
	rows := []memory.Candidate{
		catCandidate("f1", "fact", 0.90),
		catCandidate("f2", "fact", 0.89),
		catCandidate("f3", "fact", 0.88),
		catCandidate("f4", "fact", 0.87),
		catCandidate("winner", "gotcha", 0.50),
		catCandidate("loser", "gotcha", 0.49),
	}
	rows[5].NearDuplicateDemoted = true

	res := diversityRun(t, diversityWindow, rows...)
	if ids := itemIDs(res.Items); !eq(ids, []string{"f1", "f2", "f3", "winner"}) {
		t.Errorf("items = %v, want the demoted loser behind every unpaired row", ids)
	}
}

func TestDiversityLetsDemotedNearDuplicateFillOnlySpareSlots(t *testing.T) {
	rows := []memory.Candidate{
		catCandidate("f1", "fact", 0.90),
		catCandidate("f2", "fact", 0.89),
		catCandidate("winner", "gotcha", 0.50),
		catCandidate("loser", "gotcha", 0.49),
		catCandidate("loser2", "gotcha", 0.48),
	}
	rows[3].NearDuplicateDemoted = true
	rows[4].NearDuplicateDemoted = true

	res := diversityRun(t, diversityWindow, rows...)
	if ids := itemIDs(res.Items); !eq(ids, []string{"f1", "f2", "winner", "loser"}) {
		t.Errorf("items = %v, want every unpaired row ahead of the demoted losers", ids)
	}
}
