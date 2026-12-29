package memory

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode"
)

// AsOfUnknownNote is the sentence a surface shows when a historical read could
// not place n in-scope memories at the requested instant, and "" for none.
func AsOfUnknownNote(n int) string {
	if n <= 0 {
		return ""
	}
	const because = " — the history table (schema v17) backfilled nothing, so no version of %s exists at or before the " +
		"requested instant and Ghost cannot say what %s held then."
	if n == 1 {
		return "as_of: 1 memory in scope is unknown before its first recorded version" +
			fmt.Sprintf(because, "it", "it") +
			" It is left out of the answer rather than answered with today's text, and nothing here is a guess about it."
	}
	return fmt.Sprintf("as_of: %d memories in scope are unknown before their first recorded version", n) +
		fmt.Sprintf(because, "them", "they") +
		" They are left out of the answer rather than answered with today's text, and nothing here is a guess about them."
}

// asOfInstant is the clock one retrieval runs against: AsOf when the request is
// historical, Now otherwise. One function because the two must never be read
// separately — a row chosen by one clock and ranked by another would be a
// ranking of a set the retrieval did not return.
func asOfInstant(req CandidateRequest) time.Time {
	if req.AsOf != nil {
		return *req.AsOf
	}
	return req.Now
}

// FormatAsOfInstant names an as_of instant, keeping a fractional second when the
// instant carries one instead of rounding the answer down to the whole second.
// Every surface that names the requested instant uses this one formatter so two
// sentences in one answer cannot name different instants.
func FormatAsOfInstant(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// AsOfSourceNote is the sentence stating where a historical answer's rows come
// from, and it is the same sentence on every surface that shows one.
func AsOfSourceNote(t time.Time) string {
	return "as_of " + FormatAsOfInstant(t) +
		": a historical read — these are the versions memory_history recorded at or before that instant, " +
		"including memories deleted since and excluding memories that did not exist yet."
}

// AsOfUnversionedNote is the sentence stating which halves of a block a
// historical read cannot fill, and it is the same sentence on every surface that
// renders one.
func AsOfUnversionedNote() string {
	return "Tasks, decisions and learned context are not versioned, so they are omitted from a historical read rather " +
		"than shown as they are now; a memory row's tags, scope, pin, confidence, agent, source_ref and validity " +
		"window are not versioned either, and where shown they are the current row's. Apart from those, nothing in " +
		"this block is a claim about the present."
}

func asOfBorrowedWindowSentence() string {
	return "The window's bounds, like the row's tags, scope, pin, confidence, agent and source_ref, are read from " +
		"the current row, because the history table does not version them."
}

// AsOfValidityNote is the sentence an as_of listing prints: validity was judged
// at the requested instant, and what that excluded was withheld and counted. It
// leads with the borrow so the caveat precedes the claim it qualifies.
func AsOfValidityNote(at time.Time, withheld int) string {
	note := asOfBorrowedWindowSentence() + " Validity judged at " + FormatAsOfInstant(at) +
		": a memory whose validity window had closed or had not yet opened at that instant is withheld."
	switch {
	case withheld == 1:
		note += " 1 memory was withheld for that reason, so it is out of window at that instant rather than absent from the store."
	case withheld > 1:
		note += fmt.Sprintf(" %d memories were withheld for that reason, so they are out of window at that instant rather than absent from the store.", withheld)
	}
	return note
}

// AsOfBorrowedWindowNote is the sentence a read that judged no window prints,
// which today is ghost_memory_search with as_of. It leads with the same borrow
// sentence the listings lead with, and then says what the absence of a verdict
// means rather than leaving the reader to infer one from a missing marker.
func AsOfBorrowedWindowNote(at time.Time) string {
	return asOfBorrowedWindowSentence() + " No verdict was drawn from them for this read, so no row is withheld as " +
		"expired or labelled not yet valid: a bound the row holds today is not a claim about " +
		FormatAsOfInstant(at) + ", and a missing marker is not evidence a row was inside its window then."
}

type asOfLeg struct {
	tokens []string
	prefix bool
}

func historicalTerms(query string, logger *slog.Logger) []asOfLeg {
	raw := ftsQueryTerms(query, ftsSearchWordLimit, logger)
	if len(raw) == 0 {
		return nil
	}
	terms := make([]asOfLeg, 0, len(raw))
	for _, t := range raw {
		tokens := tokenizeForMatch(t.clean)
		if len(tokens) == 0 {
			continue
		}
		terms = append(terms, asOfLeg{tokens: tokens, prefix: t.prefix})
	}
	return terms
}

// matches reports whether the term occurs in the token list. A phrase term
// matches on adjacency, which is what FTS5 does with a quoted term; a prefix
// term matches on the last token's prefix, which is what the trailing `*` does.
// The whole term must match — never a prefix of the first token — so a query for
// "wal" cannot be answered by "walrus".
func (l asOfLeg) matches(tokens []string) bool {
	if len(l.tokens) == 0 || len(tokens) < len(l.tokens) {
		return false
	}
	for start := 0; start+len(l.tokens) <= len(tokens); start++ {
		window := tokens[start : start+len(l.tokens)]
		ok := true
		for i, want := range l.tokens {
			got := window[i]
			if i == len(l.tokens)-1 && l.prefix {
				if !strings.HasPrefix(got, want) {
					ok = false
					break
				}
				continue
			}
			if got != want {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// tokenizeForMatch splits text into the tokens a term can match: runs of letters
// and digits, with a combining mark extending a token that already has a letter
// or digit, case-folded. Variation selectors and enclosing marks are skipped
// outright—they decorate the base character without being part of its spelling,
// so they neither enter a token nor end one. FTS5's default tokenizer does the
// same for letters and digits and also removes diacritics; this does not, so an
// accented word matches only when the query spells it the same way. That is a
// narrower match on a path that is already narrower than the FTS leg, and it is
// stated rather than approximated.
func tokenizeForMatch(text string) []string {
	var (
		out  []string
		cur  strings.Builder
		emit = func() {
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		}
	)
	for _, r := range text {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur.WriteRune(unicode.ToLower(r))
		case unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Me, r):
			continue
		case unicode.IsMark(r) && cur.Len() > 0:
			cur.WriteRune(unicode.ToLower(r))
		default:
			emit()
		}
	}
	emit()
	return out
}

// asOfHit is one matching version with its ranking inputs computed once. The
// decay scans the whole content for a date and parses created_at, so a sort that
// recomputed it per comparison paid that O(N log N) times over the matching set.
type asOfHit struct {
	row       AsOfRow
	hits      int
	rank      int
	ageDays   float64
	decay     float64
	composite float64
}

func newAsOfHit(row AsOfRow, hits int, at time.Time) asOfHit {
	age := ageDays(row.CreatedAt, at)
	decay := DecayFactor(row.Category, row.Content, RetentionProject, row.Pinned, age)
	return asOfHit{row: row, hits: hits, ageDays: age, decay: decay, composite: float64(row.Importance) * decay}
}

func (cand *Store) candidatesAsOf(ctx context.Context, req CandidateRequest, p SearchParams, ftsTopK int, set *CandidateSet) (*CandidateSet, error) {
	at := asOfInstant(req)
	asof, err := ReadMemoriesAsOf(ctx, cand.queryDB(), req.Mode, req.ProjectID, at)
	if err != nil {
		return nil, err
	}
	set.Unrecorded = len(asof.Unknown)

	terms := historicalTerms(req.Query, cand.logger)
	var allHits []asOfHit
	// No extracted term means no term matched, never "no keyword filter": the
	if len(terms) > 0 {
		for _, row := range asof.Rows {
			n := 0
			tokens := tokenizeForMatch(row.Content)
			for _, term := range terms {
				if term.matches(tokens) {
					n++
				}
			}
			if n == 0 {
				continue
			}
			allHits = append(allHits, newAsOfHit(row, n, at))
		}
	}
	sort.SliceStable(allHits, func(i, j int) bool {
		if allHits[i].hits != allHits[j].hits {
			return allHits[i].hits > allHits[j].hits
		}
		if si, sj := allHits[i].composite, allHits[j].composite; si != sj {
			return si > sj
		}
		return allHits[i].row.ID < allHits[j].row.ID
	})

	scores := make(map[string]float64, len(allHits))
	for i := range allHits {
		allHits[i].rank = i
		scores[allHits[i].row.ID] = 1.0 / float64(p.RRFK+i+1) *
			statusDemotionFactor(allHits[i].row.ResolvedAt != nil, allHits[i].row.ProjectID, p.ProjectID)
	}

	var scopeExcluded int
	var hits []asOfHit
	var catMismatches []asOfHit
	for _, h := range allHits {
		if len(p.Scope) > 0 && !ScopeMatches(h.row.Scope, p.Scope) {
			scopeExcluded++
			continue
		}
		if req.Category != "" && h.row.Category != req.Category {
			catMismatches = append(catMismatches, h)
			continue
		}
		hits = append(hits, h)
	}
	// Category is applied before the window closes. Keep mismatches only when no
	// matching-category row exists so the predicate stage can still report
	// all_out_of_category rather than no_candidates.
	if len(hits) == 0 && len(catMismatches) > 0 {
		hits = catMismatches
	}
	if len(hits) == 0 && scopeExcluded > 0 {
		set.ScopeExcluded = scopeExcluded
	}

	ftsStatus := LegStatus{
		Applicable: true, Attempted: true, Available: true,
		Eligible:         len(hits),
		Truncated:        len(hits) >= ftsTopK,
		CoverageComplete: len(hits) < ftsTopK,
	}
	set.Legs["fts"] = ftsStatus
	set.Legs["vector"] = LegStatus{Applicable: false}
	set.EdgesStatus = EdgeStatus{Status: edgesNotApplicable}

	if len(hits) == 0 {
		return set, nil
	}

	ordered := asOfScoredOrder(hits, scores)
	windowRows := make([]Memory, 0, min(len(ordered), req.Fetch.Limit))
	for i, h := range ordered {
		if i >= req.Fetch.Limit {
			break
		}
		windowRows = append(windowRows, h.row.Memory)
	}
	// The base is assigned from the historical composite, which already carries
	// the decay at T. Sorting the window by base * decay again would apply the
	// same factor twice and let a fresh lower-composite row overtake an older
	// higher-composite one.
	ranked := p
	ranked.DecayEnabled = false
	selected := decayRank(windowRows, scores, ranked, req.Fetch.Limit, at)

	hitByID := make(map[string]asOfHit, len(hits))
	for _, h := range hits {
		if _, seen := hitByID[h.row.ID]; !seen {
			hitByID[h.row.ID] = h
		}
	}
	tail := asOfTail(ordered, selected, req.Fetch.Limit, scores)

	// Demote over the whole answer, window plus tail: a live superseder carried
	// in as tail is co-present even when it ranked past the window, so its target
	// cannot stay above it on the page.
	combined := asOfSupersedeDemote(append(selected, tail...), hits)
	rows := make([]Candidate, 0, len(combined))
	for _, m := range combined {
		rows = append(rows, asOfCandidate(m, hitByID, scores, at))
	}
	set.Rows = rows
	set.Widened = len(rows) > req.Fetch.Limit
	return set, nil
}

// asOfSupersedeDemote moves a memory that any live `supersedes` claim named at T
// below a memory that replaced it, when both are in the answer.
func asOfSupersedeDemote(window []Memory, hits []asOfHit) []Memory {
	if len(window) < 2 {
		return window
	}
	claimedBy := make(map[string][]string, len(hits))
	for _, h := range hits {
		sources := h.row.SupersededByAll
		if len(sources) == 0 && h.row.SupersededBy != "" {
			sources = []string{h.row.SupersededBy}
		}
		if len(sources) > 0 {
			claimedBy[h.row.ID] = sources
		}
	}
	present := make(map[string]bool, len(window))
	for _, m := range window {
		present[m.ID] = true
	}
	penalty := map[string]int{}
	for _, m := range window {
		for _, superseder := range claimedBy[m.ID] {
			if present[superseder] {
				penalty[m.ID] = 1
				break
			}
		}
	}
	if len(penalty) == 0 {
		return window
	}
	return StableDemote(window, func(m Memory) string { return m.ID }, penalty)
}

func asOfScoredOrder(hits []asOfHit, scores map[string]float64) []asOfHit {
	ordered := make([]asOfHit, len(hits))
	copy(ordered, hits)
	sort.SliceStable(ordered, func(i, j int) bool {
		si := scores[ordered[i].row.ID]
		sj := scores[ordered[j].row.ID]
		if si != sj {
			return si > sj
		}
		return ordered[i].row.ID < ordered[j].row.ID
	})
	return ordered
}

// asOfTail is the rows the window cut, in window order and bounded at the window
// like hydrateTail's. One function keeps the two paths' order and bound in
// agreement: backfill reaches past the window, so a second ordering would fetch
// different rows, and an unbounded tail would hydrate the whole matching corpus.
// The score is the base alone: the composite that assigned it already carries
// the decay at T, so applying the factor again would reorder the tail twice.
func asOfTail(ordered []asOfHit, window []Memory, limit int, scores map[string]float64) []Memory {
	taken := make(map[string]bool, len(window))
	for _, m := range window {
		taken[m.ID] = true
	}
	type tailRow struct {
		m     Memory
		score float64
	}
	tail := make([]tailRow, 0, min(len(ordered), limit))
	for _, h := range ordered {
		if len(tail) == limit {
			break
		}
		if !taken[h.row.ID] {
			taken[h.row.ID] = true
			tail = append(tail, tailRow{m: h.row.Memory, score: scores[h.row.ID]})
		}
	}
	sort.SliceStable(tail, func(i, j int) bool {
		if si, sj := tail[i].score, tail[j].score; si != sj {
			return si > sj
		}
		return tail[i].m.ID < tail[j].m.ID
	})
	out := make([]Memory, len(tail))
	for i := range tail {
		out[i] = tail[i].m
	}
	return out
}

func asOfCandidate(m Memory, hitByID map[string]asOfHit, scores map[string]float64, at time.Time) Candidate {
	c := Candidate{Memory: m}
	c.Base = scores[m.ID]
	c.FTSRank, c.VectorRank, c.VectorScore = -1, -1, -1
	if h, ok := hitByID[m.ID]; ok {
		c.AgeDays, c.Decay, c.FTSRank = h.ageDays, h.decay, h.rank
		sources := h.row.SupersededByAll
		if len(sources) == 0 && h.row.SupersededBy != "" {
			sources = []string{h.row.SupersededBy}
		}
		if len(sources) > 0 {
			c.SupersededBy = append([]string(nil), sources...)
		}
	} else {
		c.AgeDays = ageDays(m.CreatedAt, at)
		c.Decay = DecayFactor(m.Category, m.Content, RetentionProject, m.Pinned, c.AgeDays)
	}
	// The historical base already ranks the composite at T, so the decay is not
	// applied a second time to the score.
	c.Score = c.Base
	return c
}
