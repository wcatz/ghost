package mcpinit

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/assemble"
)

// A pin cut in a bucket with a size cut is not blamed on the row cap, whether or
// not any row is shown; without a size cut the row cap is named.
func TestSessionCountsLinePinnedCutNamesTheRowCapOnlyWithoutASizeCut(t *testing.T) {
	const neutral = "2 pinned memories cut to fit the block's limits"
	const rowCap = "2 pinned memories cut: the pinned rows alone exceed the cap"
	for _, tc := range []struct {
		name           string
		shown, byteCut int
		want, reject   string
	}{
		{"size cut, rows shown", 3, 1, neutral, "exceed the cap"},
		{"size cut, none shown", 0, 1, neutral, "exceed the cap"},
		{"row cap, rows shown", 3, 0, rowCap, neutral},
		{"row cap, none shown", 0, 0, rowCap, neutral},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line := sessionCountsLine(assemble.BucketTally{
				Shown: tc.shown, RankedOut: 9, ByteCut: tc.byteCut, PinnedCut: 2,
			}, projectRankPhrase, projectToolPhrase)
			if !strings.Contains(line, tc.want) {
				t.Errorf("want %q in %q", tc.want, line)
			}
			if strings.Contains(line, tc.reject) {
				t.Errorf("want no %q in %q", tc.reject, line)
			}
		})
	}
}
