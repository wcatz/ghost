// Deterministic KEEP vetoes: the cheap, free half of resolve's KEEP bias.
package memory

import (
	"database/sql/driver"
	"log/slog"
	"regexp"

	sqlite "modernc.org/sqlite"
)

type vetoPattern struct {
	pattern string
	re      *regexp.Regexp
}

var (
	keepVetoImperatives = []vetoPattern{
		{"never", regexp.MustCompile(`(?i)\bnever\b`)},
		{"do not", regexp.MustCompile(`(?i)\bdo not\b`)},
		{"don't", regexp.MustCompile(`(?i)\bdo(?:n[’'])t\b`)},
		{"must", regexp.MustCompile(`(?i)\bmust\b`)},
		{"always", regexp.MustCompile(`(?i)\balways\b`)},
		{"required", regexp.MustCompile(`(?i)\brequired\b`)},
	}

	keepVetoOpenMarkers = []vetoPattern{
		{"not yet", regexp.MustCompile(`(?i)\bnot yet\b`)},
		{"outstanding", regexp.MustCompile(`(?i)\boutstanding\b`)},
		{"still pending", regexp.MustCompile(`(?i)\bstill pending\b`)},
		{"still open", regexp.MustCompile(`(?i)\bstill open\b`)},
		{"still stale", regexp.MustCompile(`(?i)\bstill stale\b`)},
		{"unresolved", regexp.MustCompile(`(?i)\bunresolved\b`)},
		{"todo", regexp.MustCompile(`(?i)\btodo\b`)},
	}

	keepVetoFixLanded = []vetoPattern{
		{"fixed in commit", regexp.MustCompile(`(?i)\bfixed in commit\b`)},
	}
)

// keepVetoFunc is the SQLite scalar function that runs VetoKeep inside a
// query, so SQL and Go settle the same candidates with the deterministic KEEP
// veto.
const keepVetoFunc = "ghost_has_keep_veto"

func init() {
	if err := sqlite.RegisterDeterministicScalarFunction(keepVetoFunc, 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			content, _ := args[0].(string)
			if _, vetoed := VetoKeep(content); vetoed {
				return int64(1), nil
			}
			return int64(0), nil
		}); err != nil {
		slog.Warn("register keep veto predicate", "function", keepVetoFunc, "error", err)
	}
}

// keepVetoSQL renders the SQL form of VetoKeep over a column.
func keepVetoSQL(column string) string {
	return keepVetoFunc + "(" + column + ")"
}

// VetoKeep reports whether content carries a deterministic KEEP signal, and
// which pattern fired. A vetoed memory is KEEP with no harness call at all: it
// is not classified, and it is not written into the KEEP cache either, because
// the veto is recomputed free on every pass and a cache entry would only add a
// stale row to reason about.
func VetoKeep(content string) (reason string, vetoed bool) {
	if reason, vetoed := VetoKeepImperative(content); vetoed {
		return reason, true
	}
	for _, p := range keepVetoOpenMarkers {
		if p.re.MatchString(content) {
			return p.pattern, true
		}
	}
	for _, p := range keepVetoFixLanded {
		if p.re.MatchString(content) {
			return p.pattern, true
		}
	}
	return "", false
}

// VetoKeepImperative reports whether content states a standing rule or
// instruction, and which pattern fired — the imperative half of VetoKeep, without
// the open markers.
func VetoKeepImperative(content string) (reason string, vetoed bool) {
	for _, p := range keepVetoImperatives {
		if p.re.MatchString(content) {
			return p.pattern, true
		}
	}
	return "", false
}
