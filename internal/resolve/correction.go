// Correction-aware demotion: resolve walks two deterministic, free signals —
package resolve

import "github.com/wcatz/ghost/internal/memory"

// correctionTokenize is the term-set builder correctionPairingsFrom uses.
// Tests replace it to count tokenization without measuring process-wide memory.
var correctionTokenize = memory.SubjectTermSet

func isCorrection(content string) bool { return memory.IsCorrection(content) }

func isOlder(a, b memory.Memory) bool { return memory.IsOlder(a, b) }

// Pairing is one correction and the older, prefilter-passing candidate it
// demotes. The pair is the unit the repair pass reports, not the target: a row
// the pass leaves resolved has to say WHICH correction is asserting it, because
// the two reasons a row stays resolved need different remedies — a supersedes
// edge can be withdrawn, a correction pairing cannot be, it can only be read.
type Pairing = memory.CorrectionPairing

func correctionPairingsFrom(loaded, cands, corrections []memory.Memory) []Pairing {
	return memory.CorrectionPairingsFromWithTokenizer(loaded, cands, corrections, correctionTokenize)
}
