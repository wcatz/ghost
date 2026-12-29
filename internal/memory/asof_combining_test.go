package memory

import (
	"context"
	"testing"
)

func TestCandidatesAsOfKeepsCombiningMarksInHistoricalMatch(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	projectID := testProject

	composed := "alpha composed caf\u00e9 beta"
	decomposed := "alpha decomposed cafe\u0301 beta"
	plain := "alpha plain cafe beta"

	for _, content := range []string{composed, decomposed, plain} {
		if _, _, _, err := s.UpsertWithProvenance(ctx, projectID, "fact", content, "mcp", 0.5, nil, Provenance{}); err != nil {
			t.Fatalf("save %q: %v", content, err)
		}
	}

	at := asOfAt(t, asOfStampFarFuture)
	run := func(query string) []string {
		t.Helper()
		set, err := s.Candidates(ctx, CandidateRequest{
			ProjectID: projectID,
			Mode:      ProjectScoped,
			Query:     query,
			Condition: CondFTSOnly,
			Params:    DefaultSearchParams(),
			Now:       at,
			AsOf:      &at,
			Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
		})
		if err != nil {
			t.Fatalf("Candidates as_of %q: %v", query, err)
		}
		ids := make([]string, 0, len(set.Rows))
		for _, row := range set.Rows {
			ids = append(ids, row.Memory.Content)
		}
		return ids
	}

	if got := run("caf\u00e9"); len(got) != 1 || got[0] != composed {
		t.Fatalf("composed query matched %v, want only [%q]", got, composed)
	}
	if got := run("cafe\u0301"); len(got) != 1 || got[0] != decomposed {
		t.Fatalf("decomposed query matched %v, want only [%q]", got, decomposed)
	}
	if got := run("cafe"); len(got) != 1 || got[0] != plain {
		t.Fatalf("plain query matched %v, want only [%q]", got, plain)
	}
}
