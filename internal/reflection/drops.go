package reflection

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wcatz/ghost/internal/memory"
)

// DroppedGuarded is an input memory with no close survivor in the consolidation output.
// Importance and tags are carried so it can be reinserted verbatim.
type DroppedGuarded struct {
	ID         string
	Category   string
	Content    string
	Importance float32
	Tags       []string
}

const dropContainmentThreshold = 0.45

// AuditGuardedDrops returns every input memory with no token-overlap survivor in
// the result; an input with no indexable token needs a text survivor instead
// (hasTextSurvivor). Output and merge text are compared after the same
// memory.ClampContent the store applies, so a proposal cut at the content cap
// is audited as the text that will be stored, not its longer pre-clamp form.
func AuditGuardedDrops(input ReflectionInput, result ReflectionResult) []DroppedGuarded {
	outTokens := make([]map[string]bool, 0, len(result.Memories))
	present := make(map[string]bool, len(result.Memories))
	presentTrimmed := make(map[string]bool, len(result.Memories))
	for _, m := range result.Memories {
		content, _ := memory.ClampContent(m.Content)
		tokens := tokenize(content)
		outTokens = append(outTokens, tokens)
		present[content] = true
		presentTrimmed[strings.TrimSpace(content)] = true
	}

	mergedText := make(map[string]map[string]bool, len(result.Merges))
	mergedRaw := make(map[string]string, len(result.Merges))
	for _, m := range result.Merges {
		text, _ := memory.ClampContent(m.Text)
		if text == "" || !present[text] {
			continue
		}
		tokens := tokenize(text)
		for _, id := range m.IDs {
			mergedText[memIDKey(id)] = tokens
			mergedRaw[memIDKey(id)] = text
		}
	}

	var drops []DroppedGuarded
	for _, in := range input.ExistingMemories {
		key := memIDKey(in.ID)
		inTokens := tokenize(in.Content)
		if len(inTokens) == 0 {
			// Token overlap is undefined for content with no indexable token
			// (only stopwords, one-letter words or punctuation, such as
			// "to be"), so skipping it let a bare drop delete the row
			// unaudited (#2384). Such a row survives only where the output
			// carries its text: verbatim, within its own merge's text on word
			// boundaries, or (unmerged) an output memory equal to it once
			// trimmed.
			if !hasTextSurvivor(in.Content, mergedRaw, key, present, presentTrimmed) {
				drops = append(drops, DroppedGuarded{
					ID:         in.ID,
					Category:   in.Category,
					Content:    in.Content,
					Importance: in.Importance,
					Tags:       in.Tags,
				})
			}
			continue
		}
		if mergeTokens, ok := mergedText[key]; ok {
			if hasCloseSurvivor(inTokens, mergeTokens) {
				continue
			}
		} else if hasCloseSurvivorInAny(inTokens, outTokens) {
			continue
		}
		drops = append(drops, DroppedGuarded{
			ID:         in.ID,
			Category:   in.Category,
			Content:    in.Content,
			Importance: in.Importance,
			Tags:       in.Tags,
		})
	}
	return drops
}

// hasTextSurvivor reports whether an input row with no indexable token is
// carried by the output. Its verbatim content in the output always counts, so
// a row RetainGuardedDrops put back is a survivor on the next audit. Otherwise
// the trimmed text must be non-empty and either appear, on word boundaries,
// in the text of the merge that named the row or, for a row no merge names,
// equal a trimmed output memory. Text that merely contains the characters is
// not a survivor: "how to beat it" does not carry "to be".
func hasTextSurvivor(content string, mergedRaw map[string]string, key string, present, presentTrimmed map[string]bool) bool {
	if present[content] {
		return true
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	if mergeText, ok := mergedRaw[key]; ok {
		return containsOnWordBoundaries(mergeText, trimmed)
	}
	return presentTrimmed[trimmed]
}

// containsOnWordBoundaries reports whether sub occurs in s with no letter or
// digit joined to either end of it. An end of sub that is not itself a letter
// or digit needs no boundary, so "?!" is found in "really?!".
func containsOnWordBoundaries(s, sub string) bool {
	isWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	first, _ := utf8.DecodeRuneInString(sub)
	last, _ := utf8.DecodeLastRuneInString(sub)
	for from := 0; from <= len(s)-len(sub); {
		i := strings.Index(s[from:], sub)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(sub)
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if (start == 0 || !isWord(first) || !isWord(before)) && (end == len(s) || !isWord(last) || !isWord(after)) {
			return true
		}
		_, size := utf8.DecodeRuneInString(s[start:])
		from = start + size
	}
	return false
}

func hasCloseSurvivor(inTokens map[string]bool, outTokens map[string]bool) bool {
	if len(outTokens) == 0 {
		return false
	}
	found := 0
	for tok := range inTokens {
		if outTokens[tok] {
			found++
		}
	}
	return float64(found)/float64(len(inTokens)) >= dropContainmentThreshold
}

func hasCloseSurvivorInAny(inTokens map[string]bool, outTokens []map[string]bool) bool {
	for _, out := range outTokens {
		if len(out) == 0 {
			continue
		}
		if hasCloseSurvivor(inTokens, out) {
			return true
		}
	}
	return false
}

func memIDKey(id string) string {
	return strings.ToUpper(strings.TrimSpace(id))
}

// RetainGuardedDrops turns every flagged drop back into a result memory so it can be carried forward verbatim.
func RetainGuardedDrops(drops []DroppedGuarded) []ReflectMemory {
	retained := make([]ReflectMemory, 0, len(drops))
	for _, d := range drops {
		retained = append(retained, ReflectMemory{
			Category:   d.Category,
			Content:    d.Content,
			Importance: d.Importance,
			Tags:       d.Tags,
			RestatesID: d.ID,
		})
	}
	return retained
}
