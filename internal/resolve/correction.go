// Correction-aware demotion: resolve walks two deterministic, free signals —
package resolve

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wcatz/ghost/internal/memory"
)

var (
	subjectTokenRe = regexp.MustCompile(`[a-z0-9_./-]{4,}`)

	subjectStopwords = map[string]bool{
		"that": true, "with": true, "this": true, "from": true, "being": true,
		"have": true, "been": true, "were": true, "will": true, "there": true,
		"also": true, "into": true, "which": true, "they": true, "each": true,
		"their": true, "about": true, "after": true, "before": true, "these": true,
		"those": true, "should": true, "could": true, "would": true, "within": true,
		"while": true, "every": true, "through": true, "during": true, "between": true,
		"because": true, "memory": true, "memories": true, "note": true, "notes": true,
		"2026": true, "09": true,
		"the": true, "and": true, "was": true, "for": true, "are": true, "but": true,
		"not": true, "you": true, "all": true, "can": true, "had": true, "her": true,
		"one": true, "our": true, "out": true, "has": true, "his": true, "via": true,
		"than": true, "only": true, "make": true, "made": true, "just": true,
		"then": true, "more": true, "most": true, "some": true, "any": true,
		"less": true, "does": true, "over": true, "very": true, "when": true,
		"what": true, "where": true, "who": true, "whom": true, "why": true,
		"how": true, "both": true,
	}

	correctionMarkers = []string{
		"correction", "correction/resolution", "corrects the",
		"is already fixed", "already fixed on main", "no pr is needed",
		"do not open a", "withdrawn", "retracted", "supersedes the",
	}

	correctionRareDF = 4

	correctionMinSharedRare = 3
)

func subjectTermSet(content string) map[string]bool {
	s := strings.ToLower(content)
	out := make(map[string]bool)
	for _, m := range subjectTokenRe.FindAllString(s, -1) {
		if !subjectStopwords[m] {
			out[m] = true
		}
	}
	return out
}

// correctionTokenize is the term-set builder correctionPairingsFrom uses.
// Tests replace it to count tokenization without measuring process-wide memory.
var correctionTokenize = subjectTermSet

func isCorrection(content string) bool {
	for i := 0; i < len(content); i++ {
		if content[i] >= utf8.RuneSelf {
			return isCorrectionUnicode(content)
		}
	}
	for _, m := range correctionMarkers {
		if containsFoldASCII(content, m) {
			return true
		}
	}
	return false
}

// isCorrectionUnicode is isCorrection for content holding non-ASCII bytes. It
// folds one rune at a time instead of copying a lowercased string, so scanning
// a pool allocates nothing per row while matching strings.ToLower semantics.
func isCorrectionUnicode(content string) bool {
	for i := 0; i < len(content); {
		r, size := utf8.DecodeRuneInString(content[i:])
		if lr := unicode.ToLower(r); lr < utf8.RuneSelf {
			for _, m := range correctionMarkers {
				if byte(lr) == m[0] && markerFolds(content[i+size:], m[1:]) {
					return true
				}
			}
		}
		i += size
	}
	return false
}

// markerFolds reports whether rest starts with tail when both are folded with
// unicode.ToLower. Markers are lowercase ASCII, so comparing each folded rune
// against the lowercase marker tail matches strings.ToLower followed by
// strings.Contains.
func markerFolds(rest, tail string) bool {
	for _, want := range tail {
		if rest == "" {
			return false
		}
		r, size := utf8.DecodeRuneInString(rest)
		if unicode.ToLower(r) != want {
			return false
		}
		rest = rest[size:]
	}
	return true
}

// containsFoldASCII reports whether s contains lower, matching ASCII letters
// case-insensitively. lower must be lowercase ASCII.
func containsFoldASCII(s, lower string) bool {
	if len(lower) == 0 {
		return true
	}
	for i := 0; i+len(lower) <= len(s); i++ {
		if lowerASCII(s[i]) != lower[0] {
			continue
		}
		j := 1
		for ; j < len(lower); j++ {
			if lowerASCII(s[i+j]) != lower[j] {
				break
			}
		}
		if j == len(lower) {
			return true
		}
	}
	return false
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func isOlder(a, b memory.Memory) bool {
	if a.UpdatedAt != b.UpdatedAt {
		return a.UpdatedAt < b.UpdatedAt
	}
	return a.ID < b.ID
}

// Pairing is one correction and the older, prefilter-passing candidate it
// demotes. The pair is the unit the repair pass reports, not the target: a row
// the pass leaves resolved has to say WHICH correction is asserting it, because
// the two reasons a row stays resolved need different remedies — a supersedes
// edge can be withdrawn, a correction pairing cannot be, it can only be read.
type Pairing struct {
	Correction memory.Memory
	Target     memory.Memory
}

func correctionPairingsFrom(loaded, cands, corrections []memory.Memory) []Pairing {
	if len(cands) == 0 {
		return nil
	}

	var correctionMems []memory.Memory
	for _, m := range corrections {
		if isCorrection(m.Content) {
			correctionMems = append(correctionMems, m)
		}
	}
	if len(correctionMems) == 0 {
		return nil
	}

	termSets := make(map[string]map[string]bool, len(loaded)+len(cands)+len(correctionMems))
	for _, m := range cands {
		termSets[m.ID] = correctionTokenize(m.Content)
	}
	for _, m := range correctionMems {
		if _, ok := termSets[m.ID]; !ok {
			termSets[m.ID] = correctionTokenize(m.Content)
		}
	}
	df := make(map[string]int)
	for _, m := range loaded {
		terms, ok := termSets[m.ID]
		if !ok {
			terms = correctionTokenize(m.Content)
			termSets[m.ID] = terms
		}
		for t := range terms {
			df[t]++
		}
	}
	rareFor := func(id string) map[string]bool {
		r := make(map[string]bool)
		for t := range termSets[id] {
			if df[t] <= correctionRareDF {
				r[t] = true
			}
		}
		return r
	}

	candRare := make(map[string]map[string]bool, len(cands))
	for _, m := range cands {
		candRare[m.ID] = rareFor(m.ID)
	}

	var out []Pairing
	for _, c := range correctionMems {
		cRare := rareFor(c.ID)
		for _, m := range cands {
			if m.ID == c.ID {
				continue
			}
			if !isOlder(m, c) {
				continue
			}
			shared := 0
			for t := range cRare {
				if candRare[m.ID][t] {
					shared++
				}
			}
			if shared >= correctionMinSharedRare {
				out = append(out, Pairing{Correction: c, Target: m})
			}
		}
	}
	return out
}
