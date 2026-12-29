package reflection

import "strings"

// tokenShapedFixture is a synthetic GitHub PAT, assembled rather than written
// out so a diff never carries the literal format.
func tokenShapedFixture() string {
	return "ghp_" + strings.Repeat("a1b2c3d4e5f6", 3) + "abcd"
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1.0
	}

	intersection := 0
	for token := range a {
		if b[token] {
			intersection++
		}
	}

	union := len(a) + len(b) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}

func numericConflict(a, b map[string]bool) bool {
	for token := range a {
		if isNumericToken(token) && !b[token] {
			return true
		}
	}
	for token := range b {
		if isNumericToken(token) && !a[token] {
			return true
		}
	}
	return false
}
