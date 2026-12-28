package reflection

import (
	"strings"

	"github.com/wcatz/ghost/internal/memory"
)

// ReplacedKey indexes the stored rows a result's operations hand to an emission:
// by the emission's text (a merge or a rewrite) or by the id of a row the
// emission carries (a superseded drop names its successor).
type ReplacedKey struct {
	Text string
	ID   string
}

// ReplacedIDs is every row the result's merges, rewrites and superseded drops
// hand to a surviving emission. It is the one rule the apply's ReplacesIDs and
// the dry run's accounting both read, so the two cannot disagree about which
// rows an emission claims.
func ReplacedIDs(result *ReflectionResult) map[ReplacedKey][]string {
	out := map[ReplacedKey][]string{}
	if result == nil {
		return out
	}
	// A superseded drop also records a synthetic Replacement carrying the
	// successor's text; its claim belongs to the successor by id, not to every
	// other emission that happens to produce the same text.
	dropIDs := make(map[string]bool, len(result.Drops))
	for _, d := range result.Drops {
		dropIDs[strings.ToUpper(strings.TrimSpace(d.ID))] = true
	}
	for _, m := range result.Merges {
		key, _ := memory.ClampContent(m.Text)
		out[ReplacedKey{Text: key}] = append(out[ReplacedKey{Text: key}], m.IDs...)
	}
	for _, r := range result.Replacements {
		if dropIDs[strings.ToUpper(strings.TrimSpace(r.ID))] {
			continue
		}
		key, _ := memory.ClampContent(r.Text)
		out[ReplacedKey{Text: key}] = append(out[ReplacedKey{Text: key}], r.ID)
	}
	for _, d := range result.Drops {
		if d.Successor == "" {
			continue
		}
		out[ReplacedKey{ID: d.Successor}] = append(out[ReplacedKey{ID: d.Successor}], d.ID)
	}
	return out
}

// ProposalReplaces is the ReplacesIDs the apply writes for one emission: its own
// merge or rewrite sources, or the rows its text replaced, plus every row a
// superseded drop hands to one of those carriers or to the row it restates.
func ProposalReplaces(m ReflectMemory, replaced map[ReplacedKey][]string) []string {
	var replaces, carriers []string
	switch {
	case len(m.SourceIDs) > 0:
		replaces = append(replaces, m.SourceIDs...)
		carriers = m.SourceIDs
	case m.RestatesID == "":
		replaces = append(replaces, replaced[ReplacedKey{Text: m.Content}]...)
		carriers = append([]string(nil), replaces...)
		for _, id := range carriers {
			replaces = append(replaces, replaced[ReplacedKey{ID: id}]...)
		}
		return replaces
	default:
		replaces = append(replaces, replaced[ReplacedKey{ID: m.RestatesID}]...)
	}
	for _, id := range carriers {
		replaces = append(replaces, replaced[ReplacedKey{ID: id}]...)
	}
	return replaces
}
