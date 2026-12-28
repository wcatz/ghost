package memory

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"
)

// referenceAsOfRows is the historical leg's ranking as it stood before #2383,
// with every decay recomputed where it is used: per comparison in the leg sort
// and the tail sort, and per returned row in the candidate. Precomputing those
// values once per row must not move a single row or change a single float, so
// the equivalence test below compares the store's answer to this one exactly.
func referenceAsOfRows(t *testing.T, s *Store, req CandidateRequest) []Candidate {
	t.Helper()
	at := asOfInstant(req)
	p := req.Params
	p.ProjectID = req.ProjectID
	asof, err := ReadMemoriesAsOf(context.Background(), s.queryDB(), req.Mode, req.ProjectID, at)
	if err != nil {
		t.Fatalf("ReadMemoriesAsOf: %v", err)
	}
	composite := func(row AsOfRow) float64 {
		return float64(row.Importance) * DecayFactor(row.Category, row.Content, RetentionProject, row.Pinned, ageDays(row.CreatedAt, at))
	}
	terms := historicalTerms(req.Query, s.logger)
	var all []asOfHit
	for _, row := range asof.Rows {
		n := 0
		tokens := tokenizeForMatch(row.Content)
		for _, term := range terms {
			if term.matches(tokens) {
				n++
			}
		}
		if n > 0 {
			all = append(all, asOfHit{row: row, hits: n})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].hits != all[j].hits {
			return all[i].hits > all[j].hits
		}
		si, sj := composite(all[i].row), composite(all[j].row)
		if si != sj {
			return si > sj
		}
		return all[i].row.ID < all[j].row.ID
	})
	scores := make(map[string]float64, len(all))
	for i := range all {
		all[i].rank = i
		scores[all[i].row.ID] = 1.0 / float64(p.RRFK+i+1) *
			statusDemotionFactor(all[i].row.ResolvedAt != nil, all[i].row.ProjectID, p.ProjectID)
	}
	var hits, mismatches []asOfHit
	for _, h := range all {
		if req.Category != "" && h.row.Category != req.Category {
			mismatches = append(mismatches, h)
			continue
		}
		hits = append(hits, h)
	}
	if len(hits) == 0 {
		hits = mismatches
	}
	if len(hits) == 0 {
		return nil
	}
	ordered := asOfScoredOrder(hits, scores)
	var window []Memory
	for i, h := range ordered {
		if i >= req.Fetch.Limit {
			break
		}
		window = append(window, h.row.Memory)
	}
	selected := asOfSupersedeDemote(decayRank(window, scores, p, req.Fetch.Limit, at), hits)
	taken := make(map[string]bool, len(selected))
	for _, m := range selected {
		taken[m.ID] = true
	}
	var tail []Memory
	for _, h := range ordered {
		if len(tail) == req.Fetch.Limit {
			break
		}
		if !taken[h.row.ID] {
			taken[h.row.ID] = true
			tail = append(tail, h.row.Memory)
		}
	}
	sort.SliceStable(tail, func(i, j int) bool {
		si := scores[tail[i].ID] * DecayFactor(tail[i].Category, tail[i].Content, RetentionProject, tail[i].Pinned, ageDays(tail[i].CreatedAt, at))
		sj := scores[tail[j].ID] * DecayFactor(tail[j].Category, tail[j].Content, RetentionProject, tail[j].Pinned, ageDays(tail[j].CreatedAt, at))
		if si != sj {
			return si > sj
		}
		return tail[i].ID < tail[j].ID
	})
	var out []Candidate
	for _, m := range append(selected, tail...) {
		c := Candidate{Memory: m, Base: scores[m.ID]}
		c.AgeDays = ageDays(m.CreatedAt, at)
		c.Decay = DecayFactor(m.Category, m.Content, RetentionProject, m.Pinned, c.AgeDays)
		c.Score = c.Base * c.Decay
		c.FTSRank, c.VectorRank, c.VectorScore = -1, -1, -1
		for _, h := range hits {
			if h.row.ID == m.ID {
				c.FTSRank = h.rank
				break
			}
		}
		out = append(out, c)
	}
	return out
}

// TestCandidatesAsOfRankingMatchesPerComparisonDecay: the historical leg's
// ranking inputs are computed once per row (#2383), and the answer is the one
// the per-comparison computation gave, row for row and float for float. The
// fixture holds every tie the comparators break: equal hit counts at an equal
// composite (the id decides), a dated fact beside an undated one, a pinned row
// that never decays, a preference that never decays, more matches than the
// window so the tail sort runs, and a category filter whose fallback keeps the
// rank each row held in the unfiltered order.
func TestCandidatesAsOfRankingMatchesPerComparisonDecay(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	type seed struct {
		category, content, created string
		importance                 float64
		pinned                     bool
	}
	seeds := []seed{
		{"fact", "alpha beta the walrus keeper feeds herring at noon", "2029-06-01 00:00:00", 0.5, false},
		{"fact", "alpha beta copper pipes freeze below the cellar stairs", "2029-06-01 00:00:00", 0.5, false},
		{"fact", "alpha beta violin strings snap whenever humidity spikes", "2029-06-01 00:00:00", 0.5, false},
		{"fact", "alpha beta the gateway certificate rotated on 2029-05-01", "2029-01-01 00:00:00", 0.5, false},
		{"fact", "alpha beta orchard pruning finished on 2029-05-02", "2029-01-01 00:00:00", 0.5, false},
		{"fact", "alpha beta lighthouse lamp replaced 2029-05-03 by the crew", "2028-01-01 00:00:00", 0.5, true},
		{"pattern", "alpha beta retries back off exponentially with jitter", "2029-03-01 00:00:00", 0.9, false},
		{"pattern", "alpha beta handlers validate payloads before touching storage", "2029-03-01 00:00:00", 0.9, false},
		{"pattern", "alpha migrations run inside one immediate transaction", "2027-01-01 00:00:00", 0.7, true},
		{"preference", "alpha prefer tabs over spaces in makefiles", "2026-01-01 00:00:00", 0.6, false},
		{"preference", "alpha keep commit subjects under seventy characters", "2026-01-01 00:00:00", 0.6, false},
		{"architecture", "alpha the scheduler owns every timer through one queue", "2029-11-01 00:00:00", 0.8, false},
		{"fact", "alpha the kiln reaches temperature in forty minutes", "2029-06-01 00:00:00", 0.5, false},
		{"fact", "alpha the ferry schedule changed 2029-07-01 for winter", "2029-06-01 00:00:00", 0.5, false},
		{"convention", "beta branch names carry a fix or feat prefix", "2029-02-01 00:00:00", 0.4, false},
		{"fact", "beta the glacier survey resumed 2029-08-09 after storms", "2029-08-01 00:00:00", 0.3, false},
		{"fact", "gamma nothing here mentions the query words", "2029-08-01 00:00:00", 0.9, false},
	}
	for _, sd := range seeds {
		id, dup, _, err := s.UpsertWithProvenance(ctx, testProject, sd.category, sd.content, "mcp", float32(sd.importance), nil, Provenance{})
		if err != nil || dup != "" {
			t.Fatalf("save %q: id %s duplicate of %q, %v", sd.content, id, dup, err)
		}
		pinned := 0
		if sd.pinned {
			pinned = 1
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE memories SET created_at = ?, pinned = ? WHERE id = ?`, sd.created, pinned, id); err != nil {
			t.Fatalf("stamp %q: %v", sd.content, err)
		}
	}

	at := asOfAt(t, asOfStampFarFuture)
	for _, tc := range []struct {
		name, query, category string
		limit                 int
	}{
		{"two terms, tail sorted", "alpha beta", "", 5},
		{"one term, wide window", "alpha", "", 20},
		{"category filter keeps the overall rank", "alpha beta", "fact", 3},
		{"category fallback to mismatches", "alpha", "decision", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := asOfRequest(testProject, tc.query, at)
			req.Category = tc.category
			req.Fetch.Limit = tc.limit
			set, err := s.Candidates(ctx, req)
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			want := referenceAsOfRows(t, s, req)
			if len(want) < 2 {
				t.Fatalf("fixture: the reference answers %d rows, too few to order", len(want))
			}
			if len(set.Rows) != len(want) {
				t.Fatalf("Candidates returned %d rows, the per-comparison ranking returns %d", len(set.Rows), len(want))
			}
			for i := range want {
				got, exp := set.Rows[i], want[i]
				if got.ID != exp.ID || got.Base != exp.Base || got.AgeDays != exp.AgeDays ||
					got.Decay != exp.Decay || got.Score != exp.Score || got.FTSRank != exp.FTSRank ||
					got.VectorRank != exp.VectorRank || got.VectorScore != exp.VectorScore {
					t.Errorf("row %d = {id %s base %v age %v decay %v score %v fts %d vec %d/%v}, want {id %s base %v age %v decay %v score %v fts %d vec %d/%v}",
						i, got.ID, got.Base, got.AgeDays, got.Decay, got.Score, got.FTSRank, got.VectorRank, got.VectorScore,
						exp.ID, exp.Base, exp.AgeDays, exp.Decay, exp.Score, exp.FTSRank, exp.VectorRank, exp.VectorScore)
				}
			}
		})
	}
}

// TestCandidatesAsOfAtTheHistoryCapDoesNotRescanPerComparison is #2383's
// reproduction: memory_history at its 20,000-row cap, every version an 8,000-byte
// undated fact matching the query. The leg sort used to recompute each row's
// decay — a full-content date scan and a created_at parse — on every comparison,
// and the tail sort and the candidate pass did it again. Computed once per row it
// is one scan per row, the same work the read already does when it orders the
// version set.
//
// The rows tie on hit count and composite, as equal-importance undated facts do,
// and were saved at different instants. The read breaks that tie by created_at
// and the leg by id, so the leg's sort has to re-permute every row and each of
// its comparisons reaches the composite. On input already in its final order a
// stable sort compares each row about once, and per-comparison decay would cost
// little more than the fix — which is why the fixture is not that order.
//
// The bound is relative, like the sibling sort test's: the baseline is
// ReadMemoriesAsOf alone on the same store, which reads every version and decays
// each once. The leg adds tokenising each version and one decay per row, so the
// whole search stays within a small multiple of the read (about 2.5x measured);
// per-comparison decay costs two decays per comparison, an order of magnitude
// past it. The race detector distorts the two sides differently, so the test
// does not run under it.
func TestCandidatesAsOfAtTheHistoryCapDoesNotRescanPerComparison(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("a timing bound over 20,000 x 8 KB history rows; skipped under -short and -race")
	}
	s := testStore(t)
	ctx := context.Background()
	rows := int(historyRowsCap)
	body := strings.Repeat("lorem ipsum dolor sit amet ", 400)[:7980]
	if ContentCarriesDate(body) {
		t.Fatal("fixture: the body carries a date, so the fact would decay by a different rule")
	}
	if _, err := s.db.Exec(`
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
		INSERT INTO memories (project_id, category, content, source, importance, tags, pinned, created_at)
		SELECT ?, 'fact', 'current row ' || i, 'mcp', 0.5, '[]', 0, datetime('2025-01-01 00:00:00', '+' || i || ' seconds')
		FROM n`, rows, testProject); err != nil {
		t.Fatalf("load %d memories: %v", rows, err)
	}
	if _, err := s.db.Exec(`
		INSERT INTO memory_history (memory_id, project_id, phase, recorded_at, content, category, importance, source)
		SELECT m.id, m.project_id, ?, '2025-06-01 00:00:00',
		       'history ' || m.id || ' ' || ?,
		       'fact', 0.5, 'mcp'
		FROM memories m WHERE m.project_id = ? AND m.content LIKE 'current row %'`, phaseSave, body, testProject); err != nil {
		t.Fatalf("load %d history rows: %v", rows, err)
	}
	var stored int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM memory_history WHERE project_id = ? AND length(content) >= 8000`, testProject).Scan(&stored); err != nil {
		t.Fatalf("count history: %v", err)
	}
	if stored != rows {
		t.Fatalf("fixture: %d history rows of 8,000+ bytes, want %d", stored, rows)
	}

	at := time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC)
	req := asOfRequest(testProject, "history", at)

	read := func() time.Duration {
		start := time.Now()
		asof, err := ReadMemoriesAsOf(ctx, s.queryDB(), ProjectScoped, testProject, at)
		took := time.Since(start)
		if err != nil {
			t.Fatalf("ReadMemoriesAsOf: %v", err)
		}
		if len(asof.Rows) != rows || len(asof.Unknown) != 0 {
			t.Fatalf("fixture: the read places %d rows and %d unknown at %s, want %d and 0", len(asof.Rows), len(asof.Unknown), at, rows)
		}
		return took
	}
	baseline := read()

	start := time.Now()
	set, err := s.Candidates(ctx, req)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	// The case under test, or the timing is about a leg that matched nothing.
	if set.Unrecorded != 0 || set.Legs["fts"].Eligible != rows || len(set.Rows) != 2*req.Fetch.Limit {
		t.Fatalf("fixture: unrecorded %d, eligible %d, rows %d; want 0, %d and %d",
			set.Unrecorded, set.Legs["fts"].Eligible, len(set.Rows), rows, 2*req.Fetch.Limit)
	}
	// The slower of two reads, so a stall during one of them cannot fail the fix.
	baseline = max(baseline, read())
	t.Logf("as_of search over %d history rows x %d bytes: %v (ReadMemoriesAsOf alone: %v)", rows, len(body)+40, elapsed, baseline)
	if elapsed > 6*baseline {
		t.Errorf("Candidates took %v against a %v read of the same versions: the ranking recomputed decay per comparison", elapsed, baseline)
	}
}
