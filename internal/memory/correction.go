// Correction-aware demotion: resolve walks two deterministic, free signals —
// a live supersedes edge and a newer correction memory paired by rare subject
// tokens. The rare-token rule lives here beside the other deterministic
// predicates so resolve and the resolvable overdue count share one definition.
package memory

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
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

// SubjectTermSet returns the subject terms correction pairing counts.
func SubjectTermSet(content string) map[string]bool {
	s := strings.ToLower(content)
	out := make(map[string]bool)
	for _, m := range subjectTokenRe.FindAllString(s, -1) {
		if !subjectStopwords[m] {
			out[m] = true
		}
	}
	return out
}

// IsCorrection reports whether content carries a correction marker,
// case-insensitively.
func IsCorrection(content string) bool {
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

// isCorrectionUnicode is IsCorrection for content holding non-ASCII bytes. It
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

// IsOlder reports whether a precedes b by updated_at, breaking ties by id.
func IsOlder(a, b Memory) bool {
	if a.UpdatedAt != b.UpdatedAt {
		return a.UpdatedAt < b.UpdatedAt
	}
	return a.ID < b.ID
}

// CorrectionPairing is one correction and the older, prefilter-passing
// candidate it demotes. The pair is the unit the repair pass reports, not the
// target: a row the pass leaves resolved has to say WHICH correction is
// asserting it, because the two reasons a row stays resolved need different
// remedies — a supersedes edge can be withdrawn, a correction pairing cannot
// be, it can only be read.
type CorrectionPairing struct {
	Correction Memory
	Target     Memory
}

// CorrectionPairingsFrom returns the older prefilter-passing candidates paired
// with a newer correction-marked memory by at least three shared rare subject
// terms.
func CorrectionPairingsFrom(loaded, cands, corrections []Memory) []CorrectionPairing {
	return CorrectionPairingsFromWithTokenizer(loaded, cands, corrections, SubjectTermSet)
}

// CorrectionPairingsFromWithTokenizer is CorrectionPairingsFrom with an
// injectable term-set builder so a caller's tokenization seam stays observable.
func CorrectionPairingsFromWithTokenizer(loaded, cands, corrections []Memory, tokenize func(string) map[string]bool) []CorrectionPairing {
	if len(cands) == 0 {
		return nil
	}
	if tokenize == nil {
		tokenize = SubjectTermSet
	}

	var correctionMems []Memory
	for _, m := range corrections {
		if IsCorrection(m.Content) {
			correctionMems = append(correctionMems, m)
		}
	}
	if len(correctionMems) == 0 {
		return nil
	}

	termSets := make(map[string]map[string]bool, len(loaded)+len(cands)+len(correctionMems))
	for _, m := range cands {
		termSets[m.ID] = tokenize(m.Content)
	}
	for _, m := range correctionMems {
		if _, ok := termSets[m.ID]; !ok {
			termSets[m.ID] = tokenize(m.Content)
		}
	}
	df := make(map[string]int)
	for _, m := range loaded {
		terms, ok := termSets[m.ID]
		if !ok {
			terms = tokenize(m.Content)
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

	var out []CorrectionPairing
	for _, c := range correctionMems {
		cRare := rareFor(c.ID)
		for _, m := range cands {
			if m.ID == c.ID {
				continue
			}
			if !IsOlder(m, c) {
				continue
			}
			shared := 0
			for t := range cRare {
				if candRare[m.ID][t] {
					shared++
				}
			}
			if shared >= correctionMinSharedRare {
				out = append(out, CorrectionPairing{Correction: c, Target: m})
			}
		}
	}
	return out
}
