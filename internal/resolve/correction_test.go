package resolve

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestCorrectionPairingsDoNotTokenizePoolWithoutCorrection: the rare-token
// pairing pass needs a correction memory to pair against. With none in the
// pool, a keyword-matching candidate must not pay for tokenizing every loaded
// memory and counting its document frequency — that work is O(pool size) and
// was the whole cost of a pass that had nothing to pair.
func TestCorrectionPairingsDoNotTokenizePoolWithoutCorrection(t *testing.T) {
	const count = 2000
	filler := strings.Repeat("resolved shipped v2 alpha beta gamma delta epsilon zeta eta theta ", 120)
	loaded := make([]memory.Memory, count)
	for i := range loaded {
		loaded[i] = memory.Memory{ID: fmt.Sprintf("m-%04d", i), Content: filler}
	}
	cands := []memory.Memory{loaded[0]}

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := correctionPairingsFrom(loaded, cands, loaded)
	runtime.ReadMemStats(&after)
	if len(got) != 0 {
		t.Fatalf("pairings = %v, want none without a correction memory", got)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 1<<20 {
		t.Errorf("correctionPairingsFrom allocated %d bytes without a correction memory, want under 1 MiB", alloc)
	}
}

func TestIsCorrectionMatchesMarkersCaseInsensitively(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    bool
	}{
		{"CORRECTION/RESOLUTION: fixed on main", true},
		{"the earlier note was Withdrawn", true},
		{"café: SUPERSEDES THE imported row", true},
		{"café: plain active note", false},
	} {
		if got := isCorrection(tc.content); got != tc.want {
			t.Errorf("isCorrection(%q) = %v, want %v", tc.content, got, tc.want)
		}
	}
}
