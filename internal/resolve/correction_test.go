package resolve

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func countCorrectionTokenize(t *testing.T) *int {
	t.Helper()
	var calls int
	orig := correctionTokenize
	correctionTokenize = func(content string) map[string]bool {
		calls++
		return orig(content)
	}
	t.Cleanup(func() { correctionTokenize = orig })
	return &calls
}

// TestCorrectionPairingsDoNotTokenizePoolWithoutCorrection: the rare-token
// pairing pass needs a correction memory to pair against. With none in the
// pool, a keyword-matching candidate must not pay for tokenizing every loaded
// memory and counting its document frequency — that work is O(pool size) and
// was the whole cost of a pass that had nothing to pair. The non-ASCII fixture
// also pins that the marker scan folds runes without copying each row.
func TestCorrectionPairingsDoNotTokenizePoolWithoutCorrection(t *testing.T) {
	const count = 2000
	for _, tc := range []struct {
		name   string
		filler string
	}{
		{
			name:   "ascii",
			filler: strings.Repeat("resolved shipped v2 alpha beta gamma delta epsilon zeta eta theta ", 120),
		},
		{
			name:   "non-ascii uppercase",
			filler: strings.Repeat("Resolved shipped v2 Alpha — Beta gamma delta epsilon zeta eta theta ", 110),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loaded := make([]memory.Memory, count)
			for i := range loaded {
				loaded[i] = memory.Memory{ID: fmt.Sprintf("m-%04d", i), Content: tc.filler}
			}
			cands := []memory.Memory{loaded[0]}
			tokenizeCalls := countCorrectionTokenize(t)

			got := correctionPairingsFrom(loaded, cands, loaded)
			if len(got) != 0 {
				t.Fatalf("pairings = %v, want none without a correction memory", got)
			}
			if *tokenizeCalls != 0 {
				t.Errorf("correctionPairingsFrom tokenized %d row(s), want 0 without a correction memory", *tokenizeCalls)
			}

			// A count is a hard number that does not flake on a loaded runner,
			// unlike process-wide bytes; the uncorrected path allocates once per
			// row, thousands of times per call.
			allocs := testing.AllocsPerRun(3, func() {
				correctionPairingsFrom(loaded, cands, loaded)
			})
			if allocs > 50 {
				t.Errorf("correctionPairingsFrom allocated %.1f times per call without a correction memory, want at most 50", allocs)
			}
		})
	}
}

// TestRunSkipsTokenizingPoolWithoutCorrection ties the allocation property to
// the reported pass: one keyword-matching candidate in a pool with no
// correction must not tokenize the pool through Run or Reassess.
func TestRunSkipsTokenizingPoolWithoutCorrection(t *testing.T) {
	const count = 200
	filler := strings.Repeat("alpha beta gamma delta epsilon zeta eta theta ", 150)
	t.Run("run", func(t *testing.T) {
		loaded := make([]memory.Memory, count)
		for i := range loaded {
			loaded[i] = memory.Memory{ID: fmt.Sprintf("m-%04d", i), Content: filler}
		}
		loaded[0].ID = "candidate"
		loaded[0].Content = "resolved shipped v2 " + filler
		store := &fakeStore{candidates: loaded}
		cls := &fakeClassifier{drop: map[string]bool{}}
		tokenizeCalls := countCorrectionTokenize(t)

		res, _, err := Run(context.Background(), store, cls, "proj", false, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Candidates != 1 {
			t.Fatalf("res.Candidates = %d, want 1", res.Candidates)
		}
		if *tokenizeCalls != 0 {
			t.Errorf("Run tokenized %d row(s), want 0 without a correction memory", *tokenizeCalls)
		}
	})

	t.Run("reassess", func(t *testing.T) {
		unresolved := make([]memory.Memory, count)
		for i := range unresolved {
			unresolved[i] = memory.Memory{ID: fmt.Sprintf("live-%04d", i), Content: filler}
		}
		store := &fakeStore{
			alreadyResolved: []memory.Memory{{ID: "resolved", Content: "resolved shipped v2 " + filler}},
			candidates:      unresolved,
		}
		cls := &fakeClassifier{drop: map[string]bool{}}
		tokenizeCalls := countCorrectionTokenize(t)

		if _, _, err := Reassess(context.Background(), store, cls, "proj", false, Scope{}, nil); err != nil {
			t.Fatalf("Reassess: %v", err)
		}
		if *tokenizeCalls != 0 {
			t.Errorf("Reassess tokenized %d row(s), want 0 without a correction memory", *tokenizeCalls)
		}
	})
}

func TestIsCorrectionMatchesMarkersCaseInsensitively(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    bool
	}{
		{"CORRECTION/RESOLUTION: fixed on main", true},
		{"the earlier note was Withdrawn", true},
		{"café: SUPERSEDES THE imported row", true},
		{"Resolved — Beta: CORRECTION/RESOLUTION landed", true},
		{"café: plain active note", false},
		{"Resolved — Beta: plain active note", false},
	} {
		if got := isCorrection(tc.content); got != tc.want {
			t.Errorf("isCorrection(%q) = %v, want %v", tc.content, got, tc.want)
		}
	}
}
