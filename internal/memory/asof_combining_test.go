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
	midWord := "delta cafe\u0301teria echo"

	for _, content := range []string{composed, decomposed, plain, midWord} {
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
			ids = append(ids, row.Content)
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
	if got := run("cafe\u0301teria"); len(got) != 1 || got[0] != midWord {
		t.Fatalf("mid-word decomposed query matched %v, want only [%q]", got, midWord)
	}
	if got := run("teria"); len(got) != 0 {
		t.Fatalf("query %q matched %v, want no rows: a combining mark inside a word does not split it", "teria", got)
	}
}

func TestCandidatesAsOfSkipsVariationSelectorsAndEnclosingMarks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	projectID := testProject

	warningRow := "alpha \u26a0\ufe0fwarning one"
	useRow := "bravo use \u26a0\ufe0f caution"
	keycapRow := "charlie step 7\ufe0f\u20e3 done"
	joinedVariationRow := "delta wal\ufe0frus echo"
	joinedEnclosingRow := "epsilon ab\u20ddcd zeta"

	for _, content := range []string{warningRow, useRow, keycapRow, joinedVariationRow, joinedEnclosingRow} {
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
		rows := make([]string, 0, len(set.Rows))
		for _, row := range set.Rows {
			rows = append(rows, row.Content)
		}
		return rows
	}

	if got := run("warning"); len(got) != 1 || got[0] != warningRow {
		t.Fatalf("query %q matched %v, want only [%q]", "warning", got, warningRow)
	}
	if got := run("use-caution"); len(got) != 1 || got[0] != useRow {
		t.Fatalf("query %q matched %v, want only [%q]", "use-caution", got, useRow)
	}
	if got := run("7"); len(got) != 1 || got[0] != keycapRow {
		t.Fatalf("query %q matched %v, want only [%q]", "7", got, keycapRow)
	}
	if got := run("walrus"); len(got) != 1 || got[0] != joinedVariationRow {
		t.Fatalf("query %q matched %v, want only [%q]", "walrus", got, joinedVariationRow)
	}
	if got := run("wal"); len(got) != 0 {
		t.Fatalf("query %q matched %v, want no rows: a variation selector inside a word does not split it", "wal", got)
	}
	if got := run("abcd"); len(got) != 1 || got[0] != joinedEnclosingRow {
		t.Fatalf("query %q matched %v, want only [%q]", "abcd", got, joinedEnclosingRow)
	}
	if got := run("ab"); len(got) != 0 {
		t.Fatalf("query %q matched %v, want no rows: an enclosing mark inside a word does not split it", "ab", got)
	}
}
