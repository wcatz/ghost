package resolve

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// StaleStore is the subset of *memory.Store the stale-status report needs.
type StaleStore interface {
	StaleReportCandidates(ctx context.Context, projectID string) ([]memory.Memory, error)
}

// Heuristic names for the stale-status buckets. Each is a stable, documented
// label so operators and tests can refer to the same bucket.
const (
	// HeuristicReleaseActivity matches release/PR/merge/rollout verbs near a date.
	HeuristicReleaseActivity = "release-activity-near-date"
	// HeuristicAsOfDate matches "as of <date>" status phrasing.
	HeuristicAsOfDate = "as-of-date"
	// HeuristicNotPushed matches "not pushed" status notes.
	HeuristicNotPushed = "not-pushed"
	// HeuristicAwaiting matches "awaiting" status notes.
	HeuristicAwaiting = "awaiting"
	// HeuristicInProgress matches "in progress" status notes.
	HeuristicInProgress = "in-progress"
)

// Heuristics is the ordered list of documented stale-status heuristics. Order
// is stable: the first matching heuristic buckets the row.
var Heuristics = []string{
	HeuristicReleaseActivity,
	HeuristicAsOfDate,
	HeuristicNotPushed,
	HeuristicAwaiting,
	HeuristicInProgress,
}

// monthName is a month spelled out or abbreviated, ending at a word boundary,
// so that "3 separate", "maybe 2" and "4 marked" are not read as dates.
const monthName = `(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\b`

// dayOfMonth is a day number with an optional ordinal suffix.
const dayOfMonth = `\d{1,2}(?:st|nd|rd|th)?`

// clockTail is the "T10:00:00Z" part of an ISO timestamp. Without it there is
// no word boundary between the day and the "T".
const clockTail = `(?:T\d{2}(?::?\d{2}){0,2}(?:\.\d+)?(?:Z|[+-]\d{2}(?::?\d{2})?)?)?`

var (
	dateToken = `\b(?:\d{4}[-/]\d{1,2}[-/]\d{1,2}` + clockTail + `|\d{1,2}[-/]\d{1,2}[-/]\d{2,4}|` + monthName + `\.?\s+` + dayOfMonth + `(?:,?\s+\d{4})?|` + dayOfMonth + `\s+` + monthName + `\.?(?:,?\s+\d{4})?)\b`
	reDate    = regexp.MustCompile(`(?i)` + dateToken)
	reAsOf    = regexp.MustCompile(`(?i)\bas of\b.{0,40}` + dateToken)
	// reReleaseVerb matches release/PR/merge/rollout verbs; matchesReleaseNearDate
	// decides whether one is near enough to a date.
	reReleaseVerb = regexp.MustCompile(`(?i)\b(releas(?:e|es|ed|ing)|ships|shipped|(?:rolls|rolled)\s+out|rollouts?|deploy(?:s|ed|ing|ments?)?|merged|merge[ds]?|(?:opens|opened)\s+(?:a\s+)?pr|pr\s*#?\d+|pull\s+request\s*#?\d+|lands|landed|tags\s+v\d+|tagged)\b`)
	reNotPushed   = regexp.MustCompile(`(?i)\bnot\s+pushed\b`)
	reAwaiting    = regexp.MustCompile(`(?i)\bawaiting\b`)
	reInProgress  = regexp.MustCompile(`(?i)\bin[\s-]+progress\b`)
)

// MatchHeuristic returns the first matching heuristic name and true, or ("", false).
func MatchHeuristic(text string) (string, bool) {
	switch {
	case matchesReleaseNearDate(text):
		return HeuristicReleaseActivity, true
	case reAsOf.MatchString(text):
		return HeuristicAsOfDate, true
	case reNotPushed.MatchString(text):
		return HeuristicNotPushed, true
	case reAwaiting.MatchString(text):
		return HeuristicAwaiting, true
	case reInProgress.MatchString(text):
		return HeuristicInProgress, true
	default:
		return "", false
	}
}

func matchesReleaseNearDate(text string) bool {
	if !reReleaseVerb.MatchString(text) {
		return false
	}
	// "near a date": in a note of at most 200 bytes a verb and a date anywhere
	// are enough; in a longer one a verb must be within 160 bytes of a date.
	if !reDate.MatchString(text) {
		return false
	}
	if len(text) <= 200 {
		return true
	}
	verbs := reReleaseVerb.FindAllStringIndex(text, -1)
	dates := reDate.FindAllStringIndex(text, -1)
	for _, v := range verbs {
		for _, d := range dates {
			dist := v[0] - d[1]
			if dist < 0 {
				dist = d[0] - v[1]
			}
			if dist <= 160 {
				return true
			}
		}
	}
	return false
}

// StaleCandidate is one row matched by a stale-status heuristic.
type StaleCandidate struct {
	Memory    memory.Memory
	Heuristic string
	// NewerID and NewerVersion are an optional supersession hint: a newer row
	// in the same project that appears to name the same subject with a later
	// version. Both are empty when there is none. NewerID is the stored id, so
	// a caller that prints it must guard it.
	NewerID      string
	NewerVersion string
}

// StaleReport is the deterministic, no-LLM stale-status candidate report.
type StaleReport struct {
	ProjectID  string
	OlderThan  time.Duration
	Cutoff     time.Time
	Candidates []StaleCandidate
}

// RunStaleReport finds stale-status candidates in projectID. It writes nothing.
// Candidates are unpinned, non-persistent, non-preference/convention, unresolved,
// older than olderThan relative to now, and match a documented heuristic.
func RunStaleReport(ctx context.Context, store StaleStore, projectID string, olderThan time.Duration, now time.Time) (StaleReport, error) {
	if olderThan < 0 {
		return StaleReport{}, fmt.Errorf("--older-than must not be negative")
	}
	cutoff := now.Add(-olderThan)
	res := StaleReport{ProjectID: projectID, OlderThan: olderThan, Cutoff: cutoff}
	mems, err := store.StaleReportCandidates(ctx, projectID)
	if err != nil {
		return res, err
	}
	for _, m := range mems {
		if !staleEligible(m) {
			continue
		}
		created, ok := parseStaleCreatedAt(m.CreatedAt)
		if !ok || !created.Before(cutoff) {
			continue
		}
		h, ok := MatchHeuristic(m.Content)
		if !ok {
			continue
		}
		res.Candidates = append(res.Candidates, StaleCandidate{Memory: m, Heuristic: h})
	}
	// Order: heuristic order, then oldest first, then id.
	bucketRank := make(map[string]int, len(Heuristics))
	for i, h := range Heuristics {
		bucketRank[h] = i
	}
	sort.Slice(res.Candidates, func(i, j int) bool {
		a, b := res.Candidates[i], res.Candidates[j]
		if ra, rb := bucketRank[a.Heuristic], bucketRank[b.Heuristic]; ra != rb {
			return ra < rb
		}
		if a.Memory.CreatedAt != b.Memory.CreatedAt {
			return a.Memory.CreatedAt < b.Memory.CreatedAt
		}
		return a.Memory.ID < b.Memory.ID
	})
	addSupersessionHints(mems, res.Candidates)
	return res, nil
}

func staleEligible(m memory.Memory) bool {
	if m.Pinned {
		return false
	}
	if m.ResolvedAt != nil && *m.ResolvedAt != "" {
		return false
	}
	// A row already on a valid_until path (expired or scheduled) is already
	// handled for retirement and must not be re-listed. For _global the report
	// points readers at that path, so listing it again invites a second stamp.
	if m.ValidUntil != nil && strings.TrimSpace(*m.ValidUntil) != "" {
		return false
	}
	if memory.RetentionExempt(m) {
		return false
	}
	return !memory.StandingCategory(m.Category)
}

func parseStaleCreatedAt(s string) (time.Time, bool) {
	if t, ok := memory.ParseStamp(s); ok {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// WritableID reports whether id may be written as one line of a --mark-file.
// It refuses an id that would not survive as that line — a newline would make
// two selectors and a leading '#' a comment — and a token-shaped id, which
// fits on a line but must not be copied into a file. An older or hand-edited
// store can hold any of these.
func WritableID(id string) bool {
	return id != "" && id[0] != '#' && memory.CheckImportedID(id) == nil
}

// Unwritable counts the candidates IDLines leaves out.
func (r *StaleReport) Unwritable() int {
	n := 0
	for _, c := range r.Candidates {
		if !WritableID(c.Memory.ID) {
			n++
		}
	}
	return n
}

// IDLines returns one memory id per line, suitable for --mark-file. Ids that
// are not WritableID, token-shaped ones included, are left out.
func (r *StaleReport) IDLines() string {
	var b strings.Builder
	for _, c := range r.Candidates {
		if !WritableID(c.Memory.ID) {
			continue
		}
		b.WriteString(c.Memory.ID)
		b.WriteByte('\n')
	}
	return b.String()
}

// ParseOlderThan parses a duration like "14d", "48h", or a Go duration.
// Days are supported as the primary form for this report.
func ParseOlderThan(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if strings.HasSuffix(strings.ToLower(s), "d") {
		n, err := strconv.ParseInt(strings.TrimSpace(s[:len(s)-1]), 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid --older-than %q: want a duration like 14d", s)
		}
		if maxDays := int64(math.MaxInt64 / (24 * time.Hour)); n > maxDays {
			return 0, fmt.Errorf("invalid --older-than %q: at most %dd", s, maxDays)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid --older-than %q: want a duration like 14d", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("invalid --older-than %q: must not be negative", s)
	}
	return d, nil
}

var reVersion = regexp.MustCompile(`(?i)\bv?\d+(?:\.\d+)+\b`)

func addSupersessionHints(all []memory.Memory, candidates []StaleCandidate) {
	// Optional hint: a newer row in same project names the same subject with a
	// later version. Every candidate is compared with every row, so each row is
	// parsed once here and its tokens are built at most once. A candidate reads
	// its own entry in rows, found through byID.
	rows := make([]hintRow, len(all))
	byID := make(map[string]*hintRow, len(all))
	for i, m := range all {
		rows[i] = newHintRow(m)
		byID[m.ID] = &rows[i]
	}
	for i := range candidates {
		c := &candidates[i]
		old := byID[c.Memory.ID]
		if old.version == "" || !old.dated {
			continue
		}
		for j := range rows {
			r := &rows[j]
			m := r.memory
			if m.ID == c.Memory.ID || m.ProjectID != c.Memory.ProjectID {
				continue
			}
			if !r.dated || !r.created.After(old.created) {
				continue
			}
			if m.ResolvedAt != nil && *m.ResolvedAt != "" {
				continue
			}
			if r.version == "" || r.version == old.version || !versionLater(r.version, old.version) {
				continue
			}
			if sharesSubject(old.significant(), r.significant()) {
				c.NewerID, c.NewerVersion = m.ID, r.version
				break
			}
		}
	}
}

// hintRow holds what the hint pass reads from one row.
type hintRow struct {
	memory  memory.Memory
	created time.Time
	dated   bool
	version string
	tokens  map[string]bool // nil until significant is first called
}

func newHintRow(m memory.Memory) hintRow {
	created, dated := parseStaleCreatedAt(m.CreatedAt)
	return hintRow{memory: m, created: created, dated: dated, version: latestVersion(m.Content)}
}

func (r *hintRow) significant() map[string]bool {
	if r.tokens == nil {
		r.tokens = significantTokens(r.memory.Content)
	}
	return r.tokens
}

// reYearPart matches a first or last dotted part that reads as a year.
var reYearPart = regexp.MustCompile(`^(?:19|20)\d{2}\.|\.(?:19|20)\d{2}$`)

// latestVersion returns the last version in s. A dotted number counts when it
// has a "v" prefix or exactly three parts, which leaves out decimals and
// four-part addresses. Without a "v", a number that starts or ends with a year
// is a dotted date, not a version.
func latestVersion(s string) string {
	m := reVersion.FindAllString(s, -1)
	for i := len(m) - 1; i >= 0; i-- {
		if m[i][0] == 'v' || m[i][0] == 'V' || (strings.Count(m[i], ".") == 2 && !reYearPart.MatchString(m[i])) {
			return m[i]
		}
	}
	return ""
}

func sharesSubject(ta, tb map[string]bool) bool {
	// Conservative: require at least 2 significant tokens in common (len>=4).
	common := 0
	for tok := range ta {
		if tb[tok] {
			common++
			if common >= 2 {
				return true
			}
		}
	}
	return false
}

var reToken = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9_-]{3,}`)

func significantTokens(s string) map[string]bool {
	stop := map[string]bool{"released": true, "release": true, "merged": true, "opened": true, "that": true, "with": true, "from": true, "this": true, "been": true, "have": true, "after": true, "before": true, "progress": true, "awaiting": true, "pushed": true}
	out := map[string]bool{}
	for _, t := range reToken.FindAllString(strings.ToLower(s), -1) {
		if !stop[t] && !reDate.MatchString(t) {
			out[t] = true
		}
	}
	return out
}

func versionLater(newV, oldV string) bool {
	na := versionParts(newV)
	oa := versionParts(oldV)
	for i := 0; i < len(na) || i < len(oa); i++ {
		var nv, ov int
		if i < len(na) {
			nv = na[i]
		}
		if i < len(oa) {
			ov = oa[i]
		}
		if nv != ov {
			return nv > ov
		}
	}
	return false
}

func versionParts(v string) []int {
	v = strings.TrimPrefix(strings.ToLower(v), "v")
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

// FormatCreatedDate returns a short date for report display.
func FormatCreatedDate(createdAt string) string {
	if t, ok := parseStaleCreatedAt(createdAt); ok {
		return t.UTC().Format("2006-01-02")
	}
	if len(createdAt) >= 10 {
		return createdAt[:10]
	}
	return createdAt
}
