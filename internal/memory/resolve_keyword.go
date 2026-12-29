package memory

import (
	"database/sql/driver"
	"log/slog"
	"strings"

	sqlite "modernc.org/sqlite"
)

// resolveKeywords are the resolution-evidence keywords resolve's prefilter
// matches, in lower case. HasResolutionKeyword, Prefilter and the resolvable
// overdue count read this one list and one predicate, so the prefilter and the
// count answer the same question.
var resolveKeywords = []string{
	"no-go", "resolved", "shipped", "retracted", "superseded", "abandoned",
	"fixed in", "removed", "merged", "kill experiment", "root cause",
	"concluded", "closed", "reverted", "deprecated", "landed in",
	"cost estimate", "postmortem", "changelog:", "investigation note",
	"pr locator", "reference only", "history only", "no follow-up",
	"completed",
}

// resolveKeywordFunc is the SQLite scalar function that runs
// HasResolutionKeyword inside a query, so SQL and Go fold and scan content
// identically, including non-ASCII case folding and text holding NUL bytes.
const resolveKeywordFunc = "ghost_has_resolution_keyword"

func init() {
	if err := sqlite.RegisterDeterministicScalarFunction(resolveKeywordFunc, 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			content, _ := args[0].(string)
			if HasResolutionKeyword(content) {
				return int64(1), nil
			}
			return int64(0), nil
		}); err != nil {
		slog.Warn("register resolution keyword predicate", "function", resolveKeywordFunc, "error", err)
	}
}

// resolveKeywordSQL renders the SQL form of HasResolutionKeyword over a column.
func resolveKeywordSQL(column string) string {
	return resolveKeywordFunc + "(" + column + ")"
}

// HasResolutionKeyword reports whether content carries a resolution keyword,
// case-insensitively.
func HasResolutionKeyword(content string) bool {
	lc := strings.ToLower(content)
	for _, kw := range resolveKeywords {
		if strings.Contains(lc, kw) {
			return true
		}
	}
	return false
}
