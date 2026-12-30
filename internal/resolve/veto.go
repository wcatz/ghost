// Deterministic KEEP vetoes: the cheap, free half of resolve's KEEP bias.
package resolve

import "github.com/wcatz/ghost/internal/memory"

// VetoKeep reports whether content carries a deterministic KEEP signal, and
// which pattern fired. A vetoed memory is KEEP with no harness call at all: it
// is not classified, and it is not written into the KEEP cache either, because
// the veto is recomputed free on every pass and a cache entry would only add a
// stale row to reason about. The predicate lives in memory so the resolvable
// overdue count reads the same one in SQL.
func VetoKeep(content string) (reason string, vetoed bool) {
	return memory.VetoKeep(content)
}

// VetoKeepImperative reports whether content states a standing rule or
// instruction, and which pattern fired — the imperative half of VetoKeep, without
// the open markers.
func VetoKeepImperative(content string) (reason string, vetoed bool) {
	return memory.VetoKeepImperative(content)
}
