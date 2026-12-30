package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	OrderDecay                   = "decay"
	OrderPinnedImportanceUpdated = "pinned_importance_updated"
)

const stampLayoutForSQL = "2006-01-02 15:04:05"

func readableStampSQL(col string) string {
	lead := "substr(" + col + ", 1, 19)"
	seconds := "strftime('%Y-%m-%d %H:%M:%S', " + lead + ")"
	day := "strftime('%Y-%m-%d', " + col + ")"
	fraction := "(length(" + col + ") = 19 OR (length(" + col + ") >= 21" +
		" AND substr(" + col + ", 20, 1) IN ('.', ',')" +
		" AND substr(" + col + ", 21) NOT GLOB '*[^0-9]*'))"
	return "((" + seconds + " IS NOT NULL AND " + lead + " = " + seconds + " AND " + fraction + ")" +
		" OR (" + day + " IS NOT NULL AND " + col + " = " + day + "))"
}

// stampComparableSQL truncates the bound Now to whole seconds, making the SQL
// predicate a superset of Go's full-precision window test: it may admit a row
// stage 2 then drops, at the cost of one LIMIT slot, but never drops a row Go
// calls valid.
func stampComparableSQL(col string) string {
	return "CASE WHEN length(" + col + ") > 19 THEN substr(" + col + ", 1, 19) ELSE " + col + " END"
}

// validityMatchesSQL is the SQL form of memory.ValidityState's window test: a row
// is admitted when its window contains the bound Now (valid_from <= now AND
// valid_until >= now). It returns the fragment with TWO ? placeholders, bound in
// text order — valid_until then valid_from — both to the same now stamp.
func validityMatchesSQL() string { return validityMatchesSQLFor("") }

func validityMatchesSQLFor(prefix string) string {
	until, from := readableStampSQL(prefix+"valid_until"), readableStampSQL(prefix+"valid_from")
	return "(" + prefix + "valid_until IS NULL OR NOT " + until + " OR " + stampComparableSQL(prefix+"valid_until") + " >= ?)" +
		" AND (" + prefix + "valid_from IS NULL OR NOT " + from + " OR " + stampComparableSQL(prefix+"valid_from") + " <= ?)"
}

const maxPassiveOverFetch = 200

// maxPassiveRefillExtra bounds how many extra base rows a bucket may read in
// one refill after a near-duplicate drop. A cluster ranked first still lets the
// section fill its cap only while it has at most
// OverFetch+maxPassiveRefillExtra-ItemCap+1 rows.
const maxPassiveRefillExtra = maxPassiveOverFetch

func validatePassivePolicies(policies []SlicePolicy) error {
	if len(policies) == 0 {
		return ErrPassiveUnsupported
	}
	seen := make(map[string]bool, len(policies))
	mixesGlobal := false
	for _, pol := range policies {
		if pol.Bucket == "" {
			return errors.New("candidates: a passive policy names no bucket, so it would fetch nothing and read as an empty bucket")
		}
		if seen[pol.Bucket] {
			return fmt.Errorf("candidates: two passive policies name bucket %q, so its rows would be fetched twice and every "+
				"one of them returned twice; one policy per bucket", pol.Bucket)
		}
		seen[pol.Bucket] = true
		if pol.IncludeGlobal {
			mixesGlobal = true
		}
		if pol.OverFetch <= 0 {
			return fmt.Errorf("candidates: passive policy for bucket %q states no over-fetch, so its window would be the whole store; "+
				"this path runs at every session start", pol.Bucket)
		}
		if pol.OverFetch > maxPassiveOverFetch {
			return fmt.Errorf("candidates: passive policy for bucket %q asks for %d rows; the ceiling is %d. A passive window is "+
				"read, ordered and demoted in full with no leg to discard behind it, so it is clamped far lower than a fusion window",
				pol.Bucket, pol.OverFetch, maxPassiveOverFetch)
		}
		switch pol.Order {
		case OrderDecay, OrderPinnedImportanceUpdated, "":
		default:
			return fmt.Errorf("candidates: passive policy for bucket %q names unknown order %q", pol.Bucket, pol.Order)
		}
	}
	if mixesGlobal && seen[GlobalProjectID] {
		return fmt.Errorf("candidates: a policy admits %q into another bucket while a second policy fetches %q on its own; "+
			"the two row sets overlap, so every global row would be returned twice. Read them as two requests, or fetch "+
			"_global under the mixing bucket alone", GlobalProjectID, GlobalProjectID)
	}
	return nil
}

func (s *Store) candidatesPassive(ctx context.Context, req CandidateRequest, set *CandidateSet) (*CandidateSet, error) {
	cols, err := passiveColumnsFor(s)
	if err != nil {
		return nil, err
	}
	var rows []Candidate
	// Each bucket's rows are one contiguous run of the set, in the bucket's own
	// order; the replacement arrangement below works inside a run, never across
	// two, because each run is cut by its own cap.
	var runs []int
	for _, pol := range req.Passive {
		fetched, losers, window, err := s.passiveBucket(ctx, req, pol, cols)
		if err != nil {
			return nil, err
		}
		if extra := len(fetched) + len(losers) - pol.OverFetch; extra > 0 {
			if set.WindowExtra == nil {
				set.WindowExtra = map[string]int{}
			}
			set.WindowExtra[pol.Bucket] = extra
		}
		set.DroppedLosers = append(set.DroppedLosers, losers...)
		fetchedByProject := map[string]int{}
		for _, r := range fetched {
			fetchedByProject[r.ProjectID]++
		}
		windowByProject := map[string]int{}
		for _, m := range window {
			windowByProject[m.ProjectID]++
		}
		for _, l := range losers {
			windowByProject[l.ProjectID]++
		}
		needCensus := len(fetched) == 0 || req.CountValidityExcluded
		if !needCensus && pol.IncludeGlobal {
			needCensus = fetchedByProject[pol.Bucket] == 0 || fetchedByProject[GlobalProjectID] == 0
		}
		// An empty bucket needs the count to tell withheld from absent; otherwise
		// the probe runs only when the caller asks. A union slice checks each
		// bucket separately so an expired global row is not attributed to the
		// project, and a project with no fetched rows is not reported absent when
		// its rows fell beyond the union window.
		if needCensus {
			byProject, capped, err := s.passiveValidityExcluded(ctx, req, pol, cols)
			if err != nil {
				return nil, err
			}
			for proj, c := range byProject {
				if c.invalid > 0 {
					set.ValidityExcluded += c.invalid
					if set.ValidityExcludedByBucket == nil {
						set.ValidityExcludedByBucket = map[string]int{}
					}
					set.ValidityExcludedByBucket[proj] += c.invalid
				}
				if fetchedByProject[proj] == 0 && windowByProject[proj] == 0 && c.read > c.invalid {
					if set.EligibleRowsNotFetchedByProject == nil {
						set.EligibleRowsNotFetchedByProject = map[string]int{}
					}
					set.EligibleRowsNotFetchedByProject[proj] = c.read - c.invalid
				}
				if capped && pol.IncludeGlobal && len(window) >= pol.OverFetch && fetchedByProject[proj] == 0 && windowByProject[proj] == 0 && set.EligibleRowsNotFetchedByProject[proj] == 0 {
					if set.EligibleRowsNotFetchedByProject == nil {
						set.EligibleRowsNotFetchedByProject = map[string]int{}
					}
					set.EligibleRowsNotFetchedByProject[proj] = 1
				}
			}
			if capped && pol.IncludeGlobal {
				expected := []string{pol.Bucket}
				if pol.Bucket != GlobalProjectID {
					expected = append(expected, GlobalProjectID)
				}
				fullWindow := len(window) >= pol.OverFetch
				for _, proj := range expected {
					if _, seen := byProject[proj]; seen {
						continue
					}
					if fetchedByProject[proj] > 0 || windowByProject[proj] > 0 {
						continue
					}
					exists, err := s.passiveProjectHasRows(ctx, req, proj, cols)
					if err != nil {
						return nil, err
					}
					if !exists {
						continue
					}
					if !fullWindow && cols.HasValidity && !pol.DropDemotedLosers {
						// Without loser drops, a short window returned every
						// validity-eligible row in the union, so an existing
						// row missed by both fetch and sample was withheld.
						if set.ValidityExcludedByBucket == nil {
							set.ValidityExcludedByBucket = map[string]int{}
						}
						set.ValidityExcludedByBucket[proj]++
						set.ValidityExcluded++
						continue
					}
					if set.EligibleRowsNotFetchedByProject == nil {
						set.EligibleRowsNotFetchedByProject = map[string]int{}
					}
					if set.EligibleRowsNotFetchedByProject[proj] == 0 {
						set.EligibleRowsNotFetchedByProject[proj] = 1
					}
				}
			}
			set.ValidityCensusCapped = set.ValidityCensusCapped || capped
		}
		beyond, err := s.passivePinnedBeyond(ctx, req, pol, cols, window, fetched, losers)
		if err != nil {
			return nil, err
		}
		for project, n := range beyond {
			if set.PinnedBeyond == nil {
				set.PinnedBeyond = map[string]int{}
			}
			set.PinnedBeyond[project] += n
		}
		rows = append(rows, fetched...)
		runs = append(runs, len(fetched))
	}
	set.Rows = rows
	// backfill supply), so the set is never larger than what was asked for. The

	scope := edgeScopeIDs(rows, len(rows))
	edges, status := s.loadCandidateEdges(ctx, scope)
	set.Edges, set.EdgesStatus = edges, status

	// read leaves the set as it was, unordered and unmarked: the guess must not be
	if status.Status != edgesErr {
		at := 0
		for _, n := range runs {
			run := rows[at : at+n]
			if repl := lexicalReplacements(run, edges, req.Now); len(repl) > 0 {
				for i := range run {
					run[i].MaybeReplacedBy = repl[run[i].ID]
				}
			}
			at += n
		}
	}

	// zero is the honest answer for a store that has never recorded an
	counts := map[string]EvidenceCounts{}
	switch cols.evidenceReadMode() {
	case evidenceReadPlain:
		counts, err = evidenceCountsFor(ctx, s.queryDB(), scope)
		if err != nil {
			return nil, fmt.Errorf("candidates: evidence counts: %w", err)
		}
	case evidenceReadAttemptTolerating:
		// support, which is the one claim this must not invent. So it is attempted,
		counts, err = evidenceCountsFor(ctx, s.queryDB(), scope)
		if err != nil {
			if isMissingTable(err) {
				s.logger.Debug("candidates: passive read found no evidence table on a store of unknown version", "error", err)
				counts = map[string]EvidenceCounts{}
				break
			}
			return nil, fmt.Errorf("candidates: evidence counts: %w", err)
		}
	case evidenceReadSkip:
		s.logger.Debug("candidates: passive read skipped the evidence counts: the store predates memory_provenance")
	}
	for i := range rows {
		rows[i].Evidence = counts[rows[i].ID]
	}

	return set, nil
}

// partitionCovered splits rows the caller will withhold (Request.Covered)
// from the rows a passive window may select, keeping each side in rank order.
func partitionCovered(rows []Memory, covered func(Memory) bool) (kept, withheld []Memory) {
	if covered == nil {
		return rows, nil
	}
	kept = make([]Memory, 0, len(rows))
	for _, m := range rows {
		if covered(m) {
			withheld = append(withheld, m)
			continue
		}
		kept = append(kept, m)
	}
	return kept, withheld
}

func coveredCandidates(rows []Memory, fetchedBy string, now time.Time) []Candidate {
	if len(rows) == 0 {
		return nil
	}
	out := make([]Candidate, 0, len(rows))
	for _, r := range passiveScore(rows, now) {
		out = append(out, passiveCandidate(r, fetchedBy))
	}
	return out
}

// reserveCoveredPinnedReplacements keeps the retriever's SupersederReserved
// mark on a selected row that supersedes a covered pinned row. The pinned target
// is withheld before the assembler's cap, so the assembler can no longer name
// it on the page, but the replacement still holds its reserved slot.
func reserveCoveredPinnedReplacements(selected []Candidate, covered []Memory, links passiveLinks) []Candidate {
	if len(selected) == 0 || len(covered) == 0 || len(links) == 0 {
		return selected
	}
	targets := make([]string, 0, len(covered))
	targetSet := make(map[string]bool, len(covered))
	for _, m := range covered {
		if m.Pinned && !RetentionExempt(m) {
			targets = append(targets, m.ID)
			targetSet[m.ID] = true
		}
	}
	if len(targets) == 0 {
		return selected
	}
	ids := make([]string, 0, len(selected)+len(targets))
	for _, c := range selected {
		ids = append(ids, c.ID)
	}
	ids = append(ids, targets...)
	named := links.supersededBy(ids, nil)
	filtered := make(map[string][]string, len(named))
	for target, sources := range named {
		if targetSet[target] {
			filtered[target] = sources
		}
	}
	repl := passiveReplacements(filtered)
	if len(repl) == 0 {
		return selected
	}
	for i := range selected {
		if repl[selected[i].ID] {
			selected[i].SupersederReserved = true
		}
	}
	return selected
}

// passiveBucket runs one policy: the fetch, the selection, the demotions, and
// the selected rows followed by the rest of the window. When a near-duplicate
// drop or a row the caller covers leaves fewer surviving rows than the section
// cap, or takes behavioral rows the floor needed, the freed slots are refilled
// once from the rows ranked next, reading at most maxPassiveRefillExtra past
// the over-fetch.
func (s *Store) passiveBucket(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns) ([]Candidate, []DroppedLoser, []Memory, error) {
	rawWindow, err := s.passiveWindow(ctx, req, pol, cols)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("candidates: passive fetch for bucket %q: %w", pol.Bucket, err)
	}
	window, coveredWindow := partitionCovered(rawWindow, req.Covered)
	rawReplacements := s.passiveReplacementsFor(ctx, req, pol, cols, rawWindow, rawWindow)
	replacements, coveredReplacements := partitionCovered(rawReplacements, req.Covered)
	all := append(append(make([]Memory, 0, len(window)+len(replacements)), window...), replacements...)
	coveredRows := append(append(make([]Memory, 0, len(coveredWindow)+len(coveredReplacements)), coveredWindow...), coveredReplacements...)
	linkRows := append(append(make([]Memory, 0, len(rawWindow)+len(rawReplacements)), rawWindow...), rawReplacements...)
	links := s.loadPassiveLinks(ctx, linkRows)
	selected, losers, err := s.selectPassiveWithObserved(ctx, all, pol, req.Now, pol.Bucket, passiveDropped{}, links)
	if err != nil {
		return nil, nil, nil, err
	}
	selected = reserveCoveredPinnedReplacements(selected, coveredRows, links)
	if !passiveWindowNeedsRefill(len(rawWindow), selected, losers, coveredRows, pol, req.Now) {
		return append(selected, coveredCandidates(coveredRows, pol.Bucket, req.Now)...), losers, rawWindow, nil
	}
	return s.refillPassiveWindow(ctx, req, pol, cols, losers, all, coveredRows)
}

// passiveReplacementsFor is passiveReplacementsOfPinned with a failed read
// logged and treated as no replacements.
func (s *Store) passiveReplacementsFor(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, pinnedIn, exclude []Memory) []Memory {
	replacements, err := s.passiveReplacementsOfPinned(ctx, req, pol, cols, pinnedIn, exclude)
	if err != nil {
		s.logger.Warn("candidates: passive replacement lookup for pinned rows failed", "error", err)
		return nil
	}
	return replacements
}

// refillPassiveWindow widens the read once, loads what selection needs for it,
// then works in memory in rounds: the window is the first OverFetch rows of that
// read not yet dropped, selection runs over it, and whatever it drops is
// replaced by the next rows, until a round drops nothing. A window row is judged
// against the window and the rows already dropped from it, never against a row
// further down the read, except a superseder of a pinned window row, which joins
// the round and is judged with it. A duplicate ranked below the last kept row is
// otherwise not reported. Rows the caller covers are withheld rather than
// selected, and the covered rows encountered while the window fills are returned
// beside it so the caller reports them as withheld.
func (s *Store) refillPassiveWindow(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, losers []DroppedLoser, initial []Memory, coveredRows []Memory) ([]Candidate, []DroppedLoser, []Memory, error) {
	widePol := pol
	widePol.OverFetch = pol.OverFetch + maxPassiveRefillExtra
	wideRaw, err := s.passiveWindow(ctx, req, widePol, cols)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("candidates: passive refill fetch for bucket %q: %w", pol.Bucket, err)
	}
	wideRawIndex := make(map[string]int, len(wideRaw))
	for i, m := range wideRaw {
		wideRawIndex[m.ID] = i
	}
	wide, wideCovered := partitionCovered(wideRaw, req.Covered)
	rawSuperseders := s.passiveReplacementsFor(ctx, req, pol, cols, wideRaw, nil)
	superseders, coveredSuperseders := partitionCovered(rawSuperseders, req.Covered)

	prior := passiveDropped{lostTo: map[string][]string{}, order: make(map[string]int, len(wide))}
	known := make(map[string]Memory, len(wideRaw)+len(rawSuperseders)+len(initial)+len(coveredRows))
	all := make([]Memory, 0, len(wideRaw)+len(rawSuperseders)+len(initial)+len(coveredRows))
	for i, m := range wide {
		prior.order[m.ID] = i
		known[m.ID] = m
		all = append(all, m)
	}
	seed := func(m Memory) {
		if m.ID == "" {
			return
		}
		if _, ok := known[m.ID]; ok {
			return
		}
		known[m.ID] = m
		all = append(all, m)
	}
	for _, m := range initial {
		seed(m)
	}
	for _, m := range coveredRows {
		seed(m)
	}
	for _, m := range wideCovered {
		seed(m)
	}
	for _, m := range rawSuperseders {
		seed(m)
	}
	links := s.loadPassiveLinks(ctx, all)

	record := func(l DroppedLoser) {
		if _, ok := prior.lostTo[l.ID]; !ok {
			m, ok := known[l.ID]
			if !ok {
				m = l.Memory
				known[l.ID] = m
			}
			if m.ID != "" {
				prior.rows = append(prior.rows, m)
			}
		}
		prior.lostTo[l.ID] = l.LostTo
	}
	for _, l := range losers {
		record(l)
	}
	for {
		window := make([]Memory, 0, pol.OverFetch)
		for _, m := range wide {
			if len(window) == pol.OverFetch {
				break
			}
			if _, gone := prior.lostTo[m.ID]; !gone {
				window = append(window, m)
			}
		}
		coveredNow := mergeCoveredRows(coveredRows, wideCovered, wideRawIndex, window, pol.OverFetch, coveredSuperseders, links)
		rows := append(make([]Memory, 0, pol.OverFetch), window...)
		inWindow := make(map[string]bool, len(window))
		var pinned []string
		for _, m := range window {
			inWindow[m.ID] = true
			if m.Pinned {
				pinned = append(pinned, m.ID)
			}
		}
		for _, m := range coveredNow {
			if m.Pinned {
				pinned = append(pinned, m.ID)
			}
		}
		if len(pinned) > 0 {
			replaces := map[string]bool{}
			for _, l := range links {
				if l.Relation == "supersedes" && containsString(pinned, l.To) {
					replaces[l.From] = true
				}
			}
			for _, m := range superseders {
				if _, gone := prior.lostTo[m.ID]; !gone && !inWindow[m.ID] && replaces[m.ID] {
					rows = append(rows, m)
				}
			}
		}
		selected, more, err := s.selectPassiveWithObserved(ctx, rows, pol, req.Now, pol.Bucket, prior, links)
		if err != nil {
			return nil, nil, nil, err
		}
		// Selection never returns a row already dropped, so every round that
		// continues grows prior and the loop ends.
		if len(more) == 0 {
			selected = reserveCoveredPinnedReplacements(selected, coveredNow, links)
			selected = append(selected, coveredCandidates(coveredNow, pol.Bucket, req.Now)...)
			return selected, losers, window, nil
		}
		for _, l := range more {
			record(l)
		}
		losers = append(losers, more...)
	}
}

// mergeCoveredRows returns the covered rows to report as withheld: the ones the
// first window carried, the wide-read rows the scan passed while filling the
// window (or every wide-read one when it could not fill), and covered
// replacements of pinned rows in the final window.
func mergeCoveredRows(initial, wideCovered []Memory, wideRawIndex map[string]int, window []Memory, overFetch int, coveredSuperseders []Memory, links passiveLinks) []Memory {
	out := make([]Memory, 0, len(initial)+len(wideCovered))
	seen := make(map[string]bool, len(initial)+len(wideCovered))
	add := func(m Memory) {
		if !seen[m.ID] {
			seen[m.ID] = true
			out = append(out, m)
		}
	}
	for _, m := range initial {
		add(m)
	}
	last := -1
	if len(window) > 0 {
		last = wideRawIndex[window[len(window)-1].ID]
	}
	includeAll := len(window) < overFetch
	for _, m := range wideCovered {
		if includeAll || wideRawIndex[m.ID] <= last {
			add(m)
		}
	}
	if len(coveredSuperseders) > 0 && len(window) > 0 {
		var pinned []string
		for _, m := range window {
			if m.Pinned {
				pinned = append(pinned, m.ID)
			}
		}
		for _, m := range out {
			if m.Pinned && !containsString(pinned, m.ID) {
				pinned = append(pinned, m.ID)
			}
		}
		if len(pinned) > 0 {
			replaces := map[string]bool{}
			for _, l := range links {
				if l.Relation == "supersedes" && containsString(pinned, l.To) {
					replaces[l.From] = true
				}
			}
			for _, m := range coveredSuperseders {
				if replaces[m.ID] {
					add(m)
				}
			}
		}
	}
	return out
}

// passiveWindowNeedsRefill reports whether to widen the read. All of these must
// hold: the window came back full (a short one has no rows behind it), selection
// dropped or covered a row, and either fewer rows are left than the section cap,
// or a behavioral row was among the dropped or covered and fewer behavioral rows
// are left than the floor.
func passiveWindowNeedsRefill(windowLen int, rows []Candidate, losers []DroppedLoser, covered []Memory, pol SlicePolicy, now time.Time) bool {
	if windowLen < pol.OverFetch || (len(losers) == 0 && len(covered) == 0) {
		return false
	}
	behavioral := make(map[string]bool, len(pol.BehaviorCategories))
	for _, c := range pol.BehaviorCategories {
		behavioral[c] = true
	}
	eligible := 0
	behavioralRows := 0
	for _, r := range rows {
		state, _ := ValidityState(r.ValidFrom, r.ValidUntil, r.VerifiedAt, now)
		if ValidityWithheld(state) {
			continue
		}
		eligible++
		if behavioral[r.Category] {
			behavioralRows++
		}
	}
	if pol.ItemCap > 0 && eligible < pol.ItemCap {
		return true
	}
	if !pol.TwoPass || pol.BehaviorFloor <= 0 {
		return false
	}
	if !slices.ContainsFunc(losers, func(l DroppedLoser) bool { return behavioral[l.Category] }) &&
		!slices.ContainsFunc(covered, func(m Memory) bool { return behavioral[m.Category] }) {
		return false
	}
	return behavioralRows < pol.BehaviorFloor
}

// passiveKeyScanVisited counts rows read by the threshold scan so a test can
// pin the read count, not a duration: the scan's contract is that a low-ranked
// tail is never read. It is process state because the scan is a free function.
var passiveKeyScanVisited atomic.Int64

// passiveWindow is a policy's window: the top OverFetch rows under the policy's
// own order, kept by a THRESHOLD SCAN rather than by sorting the bucket.
func (s *Store) passiveWindow(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns) ([]Memory, error) {
	scoped, ok := s.passiveScopedPolicy(ctx, pol, req, cols)
	if !ok {
		return nil, nil
	}
	pol = scoped
	pinned, err := s.scanPassiveKeys(ctx, req, pol, cols, true, nil)
	if err != nil {
		return nil, err
	}
	pinned, err = s.reservePinnedKeys(ctx, req, pol, cols, pinned)
	if err != nil {
		return nil, err
	}
	window := pinned
	if len(window) < pol.OverFetch {
		window, err = s.scanPassiveKeys(ctx, req, pol, cols, false, window)
		if err != nil {
			return nil, err
		}
	}
	return s.hydratePassiveWindow(ctx, window, cols)
}

// reservePinnedKeys makes a union window carry the guaranteed pinned rows of
// each project its reserve names, ranked under the policy's order alongside the
// over-fetch window. Pinned globals are admitted before project pins, each
// bucket is capped at the policy's item cap, and a project's rows use the window
// capacity the global reserve left over.
func (s *Store) reservePinnedKeys(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, main []passiveRankKey) ([]passiveRankKey, error) {
	if !pol.IncludeGlobal || pol.Bucket == GlobalProjectID || len(pol.ReservePinnedByProject) == 0 {
		return main, nil
	}
	projects := []string{GlobalProjectID, pol.Bucket}
	var guaranteed []passiveRankKey
	seen := make(map[string]bool, pol.OverFetch)
	for _, proj := range projects {
		limit := pol.ReservePinnedByProject[proj]
		if limit <= 0 {
			continue
		}
		maxN := pol.OverFetch
		if pol.ItemCap > 0 && pol.ItemCap < maxN {
			maxN = pol.ItemCap
		}
		if remaining := pol.OverFetch - len(guaranteed); remaining < maxN {
			maxN = remaining
		}
		if limit > maxN {
			limit = maxN
		}
		if limit <= 0 {
			continue
		}
		one := pol
		one.Bucket = proj
		one.IncludeGlobal = false
		one.OverFetch = limit
		keys, err := s.scanPassiveKeys(ctx, req, one, cols, true, nil)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			if seen[k.id] {
				continue
			}
			seen[k.id] = true
			guaranteed = append(guaranteed, k)
		}
	}
	if len(guaranteed) == 0 {
		return main, nil
	}
	out := make([]passiveRankKey, 0, pol.OverFetch)
	seen = make(map[string]bool, pol.OverFetch)
	add := func(k passiveRankKey) {
		if len(out) >= pol.OverFetch || seen[k.id] {
			return
		}
		seen[k.id] = true
		out = append(out, k)
	}
	for _, k := range guaranteed {
		add(k)
	}
	for _, k := range main {
		add(k)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return passiveRankKeyLess(out[i], out[j], pol.Order)
	})
	return out, nil
}

func (s *Store) scanPassiveKeys(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, pinned bool, window []passiveRankKey) ([]passiveRankKey, error) {
	maxDecay := s.passiveMaxDecay(ctx, req, pol, cols, pinned)
	query, args := passiveKeyScanSQL(pol, req, cols, pinned)
	rows, err := s.queryDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("candidates: passive key scan for bucket %q: %w", pol.Bucket, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		key, err := scanPassiveRankKey(rows, req.Now)
		if err != nil {
			return nil, err
		}
		passiveKeyScanVisited.Add(1)
		if len(window) >= pol.OverFetch && passiveRankKeyStopsAt(key, window[len(window)-1], pol.Order, maxDecay) {
			break
		}
		window = insertPassiveRankKey(window, key, pol.Order, pol.OverFetch)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return window, nil
}

// scanPassiveRankKey scans one key row and computes its rank. Importance is
// scanned as the double the column holds rather than through Memory.Importance
// (a float32), because the tie it breaks must be the tie the SQL ordered on: a
// value the store holds that float32 cannot name would otherwise rank differently
// here than it did in the engine.
func scanPassiveRankKey(rows *sql.Rows, now time.Time) (passiveRankKey, error) {
	var key passiveRankKey
	var pinned int
	var dated int
	if err := rows.Scan(&key.id, &key.importance, &pinned, &key.category, &dated, &key.createdAt, &key.updatedAt, &key.retention); err != nil {
		return key, fmt.Errorf("scan passive key: %w", err)
	}
	key.pinned = pinned == 1
	key.dated = dated == 1
	clock := now.UTC().Truncate(time.Second)
	key.rank = key.importance * decayFactorDated(key.category, key.dated, key.retention, key.pinned, ageDays(key.createdAt, clock))
	return key, nil
}

func insertPassiveRankKey(window []passiveRankKey, key passiveRankKey, order string, capN int) []passiveRankKey {
	at := sort.Search(len(window), func(i int) bool { return passiveRankKeyLess(key, window[i], order) })
	if at >= capN {
		return window
	}
	if len(window) >= capN {
		window = window[:capN-1]
	}
	window = append(window, passiveRankKey{})
	copy(window[at+1:], window[at:])
	window[at] = key
	return window
}

func passiveRankKeyStopsAt(key, last passiveRankKey, order string, maxDecay float64) bool {
	if order == OrderPinnedImportanceUpdated {
		return key.importance <= last.importance
	}
	return key.importance*maxDecay <= last.rank
}

func (s *Store) passiveMaxDecay(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, pinned bool) float64 {
	if pinned {
		return 1.0
	}
	if req.Now.IsZero() {
		return 1.0
	}
	buckets := []string{pol.Bucket}
	if pol.IncludeGlobal && pol.Bucket != GlobalProjectID {
		buckets = append(buckets, GlobalProjectID)
	}
	clock := req.Now.UTC().Truncate(time.Second)
	maxDecay := 0.0
	for _, bucket := range buckets {
		p := pol
		p.Bucket = bucket
		p.IncludeGlobal = false
		if d := s.passiveMaxDecayForBucket(ctx, p, cols, clock); d > maxDecay {
			maxDecay = d
		}
	}
	if maxDecay <= 0 {
		return 1.0
	}
	return maxDecay
}

// passiveMaxDecayForBucket is a bucket's worst-case decay factor: the most
// favourable category present at its youngest created_at. Both are index seeks.
// A value that cannot be read falls back to the neutral factor, making the bound
// looser, never wrong.
func (s *Store) passiveMaxDecayForBucket(ctx context.Context, pol SlicePolicy, cols passiveColumns, now time.Time) float64 {
	where, args := passivePopulationSQL(pol, CandidateRequest{}, cols)
	where += " AND pinned = 0"
	var newest string
	if err := s.queryDB().QueryRowContext(ctx, "SELECT COALESCE(MAX(created_at), '') FROM memories WHERE "+where, args...).Scan(&newest); err != nil {
		return 1.0
	}
	if newest == "" {
		return 0.0
	}
	age := ageDays(newest, now)
	var cat string
	if s.passiveCategoryPresent(ctx, where, args, []string{"preference", "convention", "fact"}) {
		cat = "preference"
	} else if s.passiveCategoryPresent(ctx, where, args, []string{"pattern", "architecture"}) {
		cat = "pattern"
	} else {
		cat = "gotcha"
	}
	return DecayFactor(cat, "", RetentionProject, false, age)
}

func (s *Store) passiveCategoryPresent(ctx context.Context, where string, args []any, categories []string) bool {
	if len(categories) == 0 {
		return false
	}
	placeholders := make([]string, len(categories))
	vals := make([]any, len(categories))
	for i, c := range categories {
		placeholders[i] = "?"
		vals[i] = c
	}
	q := "SELECT EXISTS(SELECT 1 FROM memories WHERE " + where + " AND category IN (" + strings.Join(placeholders, ",") + "))"
	var found int
	if err := s.queryDB().QueryRowContext(ctx, q, append(append([]any{}, args...), vals...)...).Scan(&found); err != nil {
		return false
	}
	return found == 1
}

// passiveRankKeyLess is the policy's window order over scan keys, applied in Go
// so the engine need not sort the whole bucket. It reports whether a ranks first.
func passiveRankKeyLess(a, b passiveRankKey, order string) bool {
	if a.pinned != b.pinned {
		return a.pinned
	}
	if order == OrderPinnedImportanceUpdated {
		if a.importance != b.importance {
			return a.importance > b.importance
		}
		if a.updatedAt != b.updatedAt {
			return a.updatedAt > b.updatedAt
		}
		return a.id < b.id
	}
	if a.rank != b.rank {
		return a.rank > b.rank
	}
	if a.importance != b.importance {
		return a.importance > b.importance
	}
	if a.createdAt != b.createdAt {
		return a.createdAt > b.createdAt
	}
	return a.id < b.id
}

// passiveRankKey is one row's rank facts, read before hydration. Importance is
// the column's double so the tie is the engine's, and the dated flag comes from
// SQL so category-aware decay matches. The flag's GLOB scans fact content only
// (the CASE keeps SQLite from reading any other row's content), a cost the row
// read count does not see; sharing one rule is worth it.
type passiveRankKey struct {
	id         string
	pinned     bool
	importance float64
	category   string
	dated      bool
	createdAt  string
	updatedAt  string
	retention  string
	rank       float64
}

// hydratePassiveWindow reads the full rows of the window's keys, in the window's
// order. It is the one read that carries content, and it is bounded by the
// window: the bucket's rows are never materialised.
func (s *Store) hydratePassiveWindow(ctx context.Context, keys []passiveRankKey, cols passiveColumns) ([]Memory, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	marks := make([]string, len(keys))
	args := make([]any, len(keys))
	for i, k := range keys {
		marks[i] = "?"
		args[i] = k.id
	}
	rows, err := s.queryDB().QueryContext(ctx, "SELECT "+cols.list+" FROM memories WHERE id IN ("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return nil, fmt.Errorf("candidates: passive window hydration: %w", err)
	}
	defer func() { _ = rows.Close() }()
	memories, err := scanMemories(rows)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Memory, len(memories))
	for _, m := range memories {
		byID[m.ID] = m
	}
	out := make([]Memory, 0, len(keys))
	for _, k := range keys {
		if m, ok := byID[k.id]; ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// passiveKeyScanSQL builds one threshold scan's statement: the rank columns, the
// population, and the importance order the index serves. It does not limit or
// order by the policy's own order, because the window is kept in Go
// (scanPassiveKeys) — this statement only has to hand the rows over in
// importance order, which is what makes the stop condition sound.
func passiveKeyScanSQL(pol SlicePolicy, req CandidateRequest, cols passiveColumns, pinned bool) (string, []any) {
	retention := "retention"
	if !cols.HasTier {
		retention = "'' AS retention"
	}
	orderBy := "importance DESC, created_at DESC, id"
	if pol.Order == OrderPinnedImportanceUpdated {
		orderBy = "importance DESC, updated_at DESC, id"
	}
	arm := func(bucket string) (string, []any) {
		one := pol
		one.Bucket = bucket
		one.IncludeGlobal = false
		where, args := passivePopulationSQL(one, req, cols)
		if pinned {
			where += " AND pinned = 1"
		} else {
			where += " AND pinned = 0"
		}
		if cols.HasValidity {
			stamp := req.Now.UTC().Format(stampLayoutForSQL)
			where += " AND " + validityMatchesSQL()
			args = append(args, stamp, stamp)
		}
		return fmt.Sprintf(`
		SELECT id, importance, pinned, category, (CASE WHEN category = 'fact' THEN content GLOB '*[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]*' ELSE 0 END) AS dated, created_at, updated_at, %s
		FROM memories
		WHERE %s`, retention, where), args
	}
	query, args := arm(pol.Bucket)
	if pol.IncludeGlobal && pol.Bucket != GlobalProjectID {
		global, globalArgs := arm(GlobalProjectID)
		query += `
		UNION ALL` + global
		args = append(args, globalArgs...)
	}
	return query + `
		ORDER BY ` + orderBy, args
}

// passiveReplacementsOfPinned reads the rows that supersede a pinned row of
// pinnedIn and are not among exclude, from the same population and under the same validity
// predicate as the fetch, so a replacement the fetch would withhold is not
// brought in. It costs one statement, and only when the window holds a pinned row.
func (s *Store) passiveReplacementsOfPinned(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, pinnedIn, exclude []Memory) ([]Memory, error) {
	var pinnedIDs, excludeIDs []any
	for _, m := range exclude {
		excludeIDs = append(excludeIDs, m.ID)
	}
	for _, m := range pinnedIn {
		if m.Pinned {
			pinnedIDs = append(pinnedIDs, m.ID)
		}
	}
	if len(pinnedIDs) == 0 {
		return nil, nil
	}
	scoped, ok := s.passiveScopedPolicy(ctx, pol, req, cols)
	if !ok {
		return nil, nil
	}
	pol = scoped
	// The unary plus keeps the project term off its index, so the id list below
	// drives the read; on the index it walks every row of the bucket.
	where, args := passivePopulationSQLWithProjectTerm(pol, req, cols, "+project_id")
	if cols.HasValidity {
		stamp := req.Now.UTC().Format(stampLayoutForSQL)
		where += " AND " + validityMatchesSQL()
		args = append(args, stamp, stamp)
	}
	marks := func(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
	where += " AND id IN (SELECT source_id FROM memory_links WHERE relation = 'supersedes' AND invalidated_at IS NULL AND target_id IN (" +
		marks(len(pinnedIDs)) + ")) AND id NOT IN (" + marks(len(excludeIDs)) + ")"
	args = append(args, pinnedIDs...)
	args = append(args, excludeIDs...)
	rows, err := s.queryDB().QueryContext(ctx, "SELECT "+cols.list+" FROM memories WHERE "+where, args...)
	if err != nil {
		return nil, fmt.Errorf("candidates: passive replacements of pinned rows for bucket %q: %w", pol.Bucket, err)
	}
	defer func() { _ = rows.Close() }()
	return scanMemories(rows)
}

// passivePopulationSQL is the WHERE shared by a bucket's fetch and the probe
// counting what validity removed. One function keeps the two statements over the
// same population, or the probe would report exclusions the fetch never saw.
func passivePopulationSQL(pol SlicePolicy, req CandidateRequest, cols passiveColumns) (string, []any) {
	return passivePopulationSQLWithProjectTerm(pol, req, cols, "project_id")
}

func passivePopulationSQLWithProjectTerm(pol SlicePolicy, req CandidateRequest, cols passiveColumns, projectTerm string) (string, []any) {
	projectClause := projectTerm + " = ?"
	if pol.IncludeGlobal {
		projectClause = "(" + projectClause + " OR " + projectTerm + " = '" + GlobalProjectID + "')"
	}
	where := projectClause + " AND resolved_at IS NULL"
	if cols.HasScope && len(req.Scope) > 0 {
		where += " AND " + ScopeMatchesSQL("scope", req.Scope)
	}
	return where, []any{pol.Bucket}
}

// passiveScopedPolicy narrows a policy to the buckets that hold at least one
// stored scope compatible with req.Scope, using the per-project scope summary.
// When a bucket has no compatible stored scope it cannot contribute a row, so
// skipping it avoids evaluating ScopeMatchesSQL over every row of the bucket;
// the remaining buckets still filter their rows with ScopeMatchesSQL. The
// summary includes resolved and pinned rows, so it only ever rules a whole
// bucket out and never admits a row itself. A store without the summary, an
// older schema or a summary read failure leaves the policy unchanged so the
// read stays exact.
func (s *Store) passiveScopedPolicy(ctx context.Context, pol SlicePolicy, req CandidateRequest, cols passiveColumns) (SlicePolicy, bool) {
	if !cols.HasScope || !cols.HasScopeIndex || len(req.Scope) == 0 {
		return pol, true
	}
	projectMatches := s.bucketHasCompatibleScope(ctx, req.Scope, pol.Bucket)
	if !pol.IncludeGlobal || pol.Bucket == GlobalProjectID {
		return pol, projectMatches
	}
	globalMatches := s.bucketHasCompatibleScope(ctx, req.Scope, GlobalProjectID)
	switch {
	case !projectMatches && !globalMatches:
		return SlicePolicy{}, false
	case !projectMatches:
		one := pol
		one.Bucket = GlobalProjectID
		one.IncludeGlobal = false
		return one, true
	case !globalMatches:
		one := pol
		one.IncludeGlobal = false
		return one, true
	default:
		return pol, true
	}
}

// bucketHasCompatibleScope reports whether any stored scope string in the
// project satisfies ScopeMatchesSQL. A read failure answers true (keep reading
// the bucket) rather than false, which would turn a summary problem into an
// empty block.
func (s *Store) bucketHasCompatibleScope(ctx context.Context, scope map[string]string, bucket string) bool {
	var one int
	err := s.queryDB().QueryRowContext(ctx,
		`SELECT 1 FROM memory_scope_counts WHERE project_id = ? AND n > 0 AND `+ScopeMatchesSQL("scope", scope)+` LIMIT 1`,
		bucket).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		s.logger.Debug("candidates: passive scope summary read failed, reading the bucket", "bucket", bucket, "error", err)
		return true
	}
	return true
}

// passiveProjectHasRows reports whether one project's passive population
// holds any unresolved row, including validity-excluded rows a capped census
// sample may have missed.
func (s *Store) passiveProjectHasRows(ctx context.Context, req CandidateRequest, project string, cols passiveColumns) (bool, error) {
	pol, ok := s.passiveScopedPolicy(ctx, SlicePolicy{Bucket: project}, req, cols)
	if !ok {
		return false, nil
	}
	where, args := passivePopulationSQL(pol, req, cols)
	var one int
	err := s.queryDB().QueryRowContext(ctx, "SELECT 1 FROM memories WHERE "+where+" LIMIT 1", args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("candidates: passive existence for project %q: %w", project, err)
	}
	return true, nil
}

func (s *Store) passivePinnedBeyond(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns, window []Memory, fetched []Candidate, losers []DroppedLoser) (map[string]int, error) {
	if len(window) < pol.OverFetch {
		return nil, nil
	}
	scoped, ok := s.passiveScopedPolicy(ctx, pol, req, cols)
	if !ok {
		return nil, nil
	}
	pol = scoped
	for _, m := range window {
		if !m.Pinned {
			return nil, nil
		}
	}
	var carried []any
	for i := range fetched {
		if fetched[i].Pinned {
			carried = append(carried, fetched[i].ID)
		}
	}
	for i := range losers {
		if losers[i].Pinned {
			carried = append(carried, losers[i].ID)
		}
	}
	where, args := passivePopulationSQL(pol, req, cols)
	if cols.HasValidity {
		stamp := req.Now.UTC().Format(stampLayoutForSQL)
		where += " AND " + validityMatchesSQL()
		args = append(args, stamp, stamp)
	}
	if len(carried) > 0 {
		where += " AND id NOT IN (" + strings.TrimSuffix(strings.Repeat("?,", len(carried)), ",") + ")"
		args = append(args, carried...)
	}
	rows, err := s.queryDB().QueryContext(ctx, "SELECT project_id, COUNT(*) FROM memories WHERE "+where+" AND pinned = 1 GROUP BY project_id", args...)
	if err != nil {
		return nil, fmt.Errorf("candidates: passive pinned count for bucket %q: %w", pol.Bucket, err)
	}
	defer func() { _ = rows.Close() }()
	beyond := map[string]int{}
	for rows.Next() {
		var project string
		var n int
		if err := rows.Scan(&project, &n); err != nil {
			return nil, fmt.Errorf("candidates: passive pinned count for bucket %q: %w", pol.Bucket, err)
		}
		if n > 0 {
			beyond[project] = n
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("candidates: passive pinned count for bucket %q: %w", pol.Bucket, err)
	}
	return beyond, nil
}

// PassiveEligibleCountCap bounds the eligible-count aggregate, the one read the
// threshold scan cannot bound. Past it an exact census would scan the table at
// every session start for a number no reader acts on, so the header reports
// "at least" instead. Exported so a test names the bound.
const PassiveEligibleCountCap = 10000

// PassiveEligibleCount reports the bucket's drawable rows and how many the
// validity predicate removes, from one statement over passivePopulationSQL. The
// two figures share a population with the fetch, and an excluded row is counted
// once in each, never as a second row.
func (s *Store) PassiveEligibleCount(ctx context.Context, pol SlicePolicy, now time.Time, scope map[string]string) (eligible, validityExcluded int, capped bool, err error) {
	cols, err := passiveColumnsFor(s)
	if err != nil {
		return 0, 0, false, err
	}
	scoped, ok := s.passiveScopedPolicy(ctx, pol, CandidateRequest{Scope: scope, Now: now}, cols)
	if !ok {
		return 0, 0, false, nil
	}
	pol = scoped
	where, popArgs := passivePopulationSQL(pol, CandidateRequest{Scope: scope, Now: now}, cols)
	if !cols.HasValidity {
		query := "SELECT COUNT(*) FROM (SELECT 1 FROM memories WHERE " + where + " LIMIT ?)"
		args := append(append([]any{}, popArgs...), PassiveEligibleCountCap)
		if err := s.queryDB().QueryRowContext(ctx, query, args...).Scan(&eligible); err != nil {
			return 0, 0, false, fmt.Errorf("candidates: passive eligible count for bucket %q: %w", pol.Bucket, err)
		}
		return eligible, 0, eligible >= PassiveEligibleCountCap, nil
	}
	eligible, validityExcluded, capped, err = s.passiveValidityCensus(ctx, where, popArgs, now)
	if err != nil {
		return 0, 0, false, fmt.Errorf("candidates: passive eligible count for bucket %q: %w", pol.Bucket, err)
	}
	return eligible, validityExcluded, capped, nil
}

// passiveValidityCensus reads at most PassiveEligibleCountCap rows of the
// population where selects, and reports how many it read, how many of those the
// validity predicate removes, and whether it stopped at the cap. The capped
// SQL lives in passiveValidityCensusByProject; this wrapper returns only the
// totals for PassiveEligibleCount, while passiveValidityExcluded consumes the
// per-project breakdown.
func (s *Store) passiveValidityCensus(ctx context.Context, where string, popArgs []any, now time.Time) (read, invalid int, capped bool, err error) {
	read, invalid, _, capped, err = s.passiveValidityCensusByProject(ctx, where, popArgs, now, true)
	return read, invalid, capped, err
}

type passiveBucketCensus struct {
	read, invalid int
}

// passiveValidityCensusByProject is passiveValidityCensus broken down by the
// row's own project_id. The per-project counts let a union slice (one bucket
// that includes _global) attribute validity exclusions and empty-window cases
// to the project that owns the rows.
func (s *Store) passiveValidityCensusByProject(ctx context.Context, where string, popArgs []any, now time.Time, hasValidity bool) (read, invalid int, byProject map[string]passiveBucketCensus, capped bool, err error) {
	var inner string
	var args []any
	if hasValidity {
		stamp := now.UTC().Format(stampLayoutForSQL)
		inner = "SELECT project_id, CASE WHEN " + validityMatchesSQL() + " THEN 0 ELSE 1 END AS invalid FROM memories WHERE " + where + " LIMIT ?"
		args = append([]any{stamp, stamp}, popArgs...)
	} else {
		inner = "SELECT project_id, 0 AS invalid FROM memories WHERE " + where + " LIMIT ?"
		args = append([]any{}, popArgs...)
	}
	args = append(args, PassiveEligibleCountCap)
	query := "SELECT project_id, COUNT(*), COALESCE(SUM(invalid), 0) FROM (" + inner + ") GROUP BY project_id"
	rows, err := s.queryDB().QueryContext(ctx, query, args...)
	if err != nil {
		return 0, 0, nil, false, err
	}
	defer func() { _ = rows.Close() }()
	byProject = map[string]passiveBucketCensus{}
	for rows.Next() {
		var project string
		var n, inv int
		if err := rows.Scan(&project, &n, &inv); err != nil {
			return 0, 0, nil, false, err
		}
		read += n
		invalid += inv
		byProject[project] = passiveBucketCensus{read: n, invalid: inv}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, nil, false, err
	}
	return read, invalid, byProject, read >= PassiveEligibleCountCap, nil
}

// passiveValidityExcluded counts rows the validity predicate removed before the
// LIMIT, keyed by the row's own project. SQL filtering alone would leave the
// assembler an empty set with no verdict, and "nothing was found" (no_memories)
// differs from "rows were found and withheld" (all_invalid); only the first
// licenses a claim of absence.
//
// It reads at most PassiveEligibleCountCap rows of the bucket, excluded or not,
// because it runs at session start; capped reports that it stopped there, where
// a zero count no longer means the bucket holds no excluded row.
func (s *Store) passiveValidityExcluded(ctx context.Context, req CandidateRequest, pol SlicePolicy, cols passiveColumns) (map[string]passiveBucketCensus, bool, error) {
	scoped, ok := s.passiveScopedPolicy(ctx, pol, req, cols)
	if !ok {
		return map[string]passiveBucketCensus{}, false, nil
	}
	pol = scoped
	where, popArgs := passivePopulationSQL(pol, req, cols)
	_, _, byProject, capped, err := s.passiveValidityCensusByProject(ctx, where, popArgs, req.Now, cols.HasValidity)
	if err != nil {
		return nil, false, fmt.Errorf("candidates: passive validity exclusion count for bucket %q: %w", pol.Bucket, err)
	}
	return byProject, capped, nil
}

func (s *Store) selectPassive(ctx context.Context, memories []Memory, pol SlicePolicy, now time.Time, fetchedBy string) ([]Candidate, []DroppedLoser, error) {
	return s.selectPassiveWithObserved(ctx, memories, pol, now, fetchedBy, passiveDropped{}, s.loadPassiveLinks(ctx, memories))
}

// selectPassiveWithObserved selects over memories. prior is the rows already
// dropped: they are not selected, but their supersedes edges still sink and name
// their targets, and a row restating one is dropped too.
func (s *Store) selectPassiveWithObserved(ctx context.Context, memories []Memory, pol SlicePolicy, now time.Time, fetchedBy string, prior passiveDropped, links passiveLinks) ([]Candidate, []DroppedLoser, error) {
	scored := passiveScore(memories, now)
	// window is withheld by stage 2 whatever happens here, so it must not fill a
	eligible, withheld := passiveEligible(scored, now)
	if pol.DropDemotedLosers && len(prior.rows) > 0 {
		prior.place = passiveOneWindowPlace(eligible, prior, links, pol, now)
	}
	// the tail and lead the set the demotions run over, so they are never outside
	priorObserved := prior.ids()
	named := passiveSupersededBy(links, eligible, priorObserved...)
	supersededBy := passivePinnedOnly(named, eligible)
	available := eligible
	var chosen, rest []passiveRow
	var floor map[string]bool
	var removed []passiveLoser
	var observed []string
	observedSeen := make(map[string]bool)
	var floorBlocked map[string]bool
	for _, id := range priorObserved {
		if !observedSeen[id] {
			observedSeen[id] = true
			observed = append(observed, id)
		}
	}
	for {
		chosen, rest, floor = passiveSelect(available, pol, floorBlocked)
		chosen, rest = passiveReserve(chosen, rest, supersededBy)
		var dropped []passiveLoser
		combined := make([]passiveRow, 0, len(chosen)+len(rest))
		combined = append(combined, chosen...)
		combined = append(combined, rest...)
		combined, dropped = s.passiveDemote(combined, observed, prior, links, pol, now)
		chosen, rest = combined, nil
		removed = append(removed, dropped...)
		for _, l := range dropped {
			if !observedSeen[l.row.mem.ID] {
				observedSeen[l.row.mem.ID] = true
				observed = append(observed, l.row.mem.ID)
			}
		}
		if !pol.DropDemotedLosers {
			// A demoted floor pick stays in the set behind the unpaired rows,
			// but it no longer fills its floor slot. Bar it from the floor and
			// reselect from the same rows so the slot goes to the next eligible
			// rule row instead of a fact.
			var demoted []string
			for _, r := range chosen {
				if r.nearDuplicateDemoted && floor[r.mem.ID] {
					demoted = append(demoted, r.mem.ID)
				}
			}
			if len(demoted) == 0 {
				break
			}
			if floorBlocked == nil {
				floorBlocked = make(map[string]bool)
			}
			for _, id := range demoted {
				floorBlocked[id] = true
			}
			continue
		}
		spent := false
		drop := make(map[string]bool, len(dropped))
		for _, l := range dropped {
			drop[l.row.mem.ID] = true
			if floor[l.row.mem.ID] {
				spent = true
			}
		}
		if !spent {
			break
		}
		// A floor pick removed as a loser no longer fills its floor slot, so
		// reselect from the rows the removal left behind.
		next := make([]passiveRow, 0, len(available))
		for _, r := range available {
			if !drop[r.mem.ID] {
				next = append(next, r)
			}
		}
		available = next
	}
	chosen = passiveArrange(chosen, supersededBy)
	rest = append(rest, withheld...)

	repl := passiveReplacements(supersededBy)
	out := make([]Candidate, 0, len(scored))
	for _, r := range append(chosen, rest...) {
		c := passiveCandidate(r, fetchedBy)
		c.SupersededBy = named[r.mem.ID]
		c.FloorReserved = floor[r.mem.ID]
		c.SupersederReserved = repl[r.mem.ID]
		out = append(out, c)
	}
	var losers []DroppedLoser
	for _, l := range removed {
		losers = append(losers, DroppedLoser{Candidate: passiveCandidate(l.row, fetchedBy), LostTo: l.lostTo})
	}
	return out, losers, nil
}

func passiveScore(memories []Memory, now time.Time) []passiveRow {
	out := make([]passiveRow, 0, len(memories))
	for _, m := range memories {
		age := ageDays(m.CreatedAt, now)
		decay := DecayFactor(m.Category, m.Content, m.Retention, m.Pinned, age)
		out = append(out, passiveRow{
			mem:   m,
			age:   age,
			decay: decay,
			score: float64(m.Importance) * decay,
		})
	}
	return out
}

// passiveOneWindowPlace is where each row of rows and of the dropped rows would
// stand if one window held them all: in read order, after the two-pass floor,
// the pinned and superseder reservation, and the supersede sink.
func passiveOneWindowPlace(rows []passiveRow, prior passiveDropped, links passiveLinks, pol SlicePolicy, now time.Time) map[string]int {
	dropped, _ := passiveEligible(passiveScore(prior.rows, now), now)
	all := append(append(make([]passiveRow, 0, len(rows)+len(dropped)), rows...), dropped...)
	sort.SliceStable(all, func(i, j int) bool {
		return prior.position(all[i].mem.ID) < prior.position(all[j].mem.ID)
	})
	supersededBy := passivePinnedOnly(passiveSupersededBy(links, all), all)
	chosen, rest, _ := passiveSelect(all, pol, nil)
	chosen, rest = passiveReserve(chosen, rest, supersededBy)
	ordered := passiveSink(append(chosen, rest...), nil, links)
	place := make(map[string]int, len(ordered))
	for i, r := range ordered {
		place[r.mem.ID] = i
	}
	return place
}

// passiveSink moves superseded rows behind the rest. Rows named by extra are not
// in rows, but their supersedes edges still sink their targets. A keep-forever
// row is never sunk.
func passiveSink(rows []passiveRow, extra []string, links passiveLinks) []passiveRow {
	ids := make([]string, len(rows), len(rows)+len(extra))
	protected := make(map[string]bool, len(rows))
	for i, r := range rows {
		ids[i] = r.mem.ID
		if RetentionExempt(r.mem) {
			protected[r.mem.ID] = true
		}
	}
	for _, id := range extra {
		if !containsString(ids, id) {
			ids = append(ids, id)
		}
	}
	superseded := links.supersededBy(ids, protected)
	if len(superseded) == 0 {
		return rows
	}
	penalty := make(map[string]int, len(superseded))
	for target, sources := range superseded {
		penalty[target] = len(sources)
	}
	return StableDemote(rows, func(r passiveRow) string { return r.mem.ID }, penalty)
}

// passiveSupersededBy names each eligible row's live superseders. It follows the
// demotion's edge rules except that a keep-forever target is named too, since a
// marker withholds nothing; slot rules use passivePinnedOnly instead.
func passiveSupersededBy(links passiveLinks, rows []passiveRow, extraIDs ...string) map[string][]string {
	ids := make([]string, 0, len(rows)+len(extraIDs))
	for _, r := range rows {
		ids = append(ids, r.mem.ID)
	}
	out := links.supersededBy(append(ids, extraIDs...), nil)
	for _, sources := range out {
		sort.Strings(sources)
	}
	return out
}

// passivePinnedOnly is the passiveSupersededBy subset whose targets are pinned
// rows the demotion would sink. Reservation and arrangement read this map, not
// the marker's, so naming an unpinned or keep-forever row cannot move anything.
func passivePinnedOnly(named map[string][]string, rows []passiveRow) map[string][]string {
	out := map[string][]string{}
	for _, r := range rows {
		if srcs, ok := named[r.mem.ID]; ok && r.mem.Pinned && !RetentionExempt(r.mem) {
			out[r.mem.ID] = srcs
		}
	}
	return out
}

func passiveReserved(r passiveRow, replacements map[string]bool) bool {
	return r.mem.Pinned || replacements[r.mem.ID]
}

func passiveReplacements(supersededBy map[string][]string) map[string]bool {
	out := map[string]bool{}
	for _, srcs := range supersededBy {
		for _, id := range srcs {
			out[id] = true
		}
	}
	return out
}

func passiveReserve(chosen, rest []passiveRow, supersededBy map[string][]string) (newChosen, newRest []passiveRow) {
	repl := passiveReplacements(supersededBy)
	var tailReserved []passiveRow
	for _, r := range rest {
		if passiveReserved(r, repl) {
			tailReserved = append(tailReserved, r)
		} else {
			newRest = append(newRest, r)
		}
	}
	return passiveArrange(append(chosen, tailReserved...), supersededBy), newRest
}

// passiveArrange is a stable partition with one exception. The reserved rows
// (pinned rows and the replacements of pinned rows) come first, each group in the
// order it arrived — except a superseded pinned row, which is taken out of the
// reserved run and placed directly behind its first-ranked superseder, so a pin
// never outranks the row that replaced it. The unpinned, unreplaced rows follow.
func passiveArrange(rows []passiveRow, supersededBy map[string][]string) []passiveRow {
	repl := passiveReplacements(supersededBy)
	var head, tail []passiveRow
	var behind []passiveRow
	for _, r := range rows {
		switch {
		case len(supersededBy[r.mem.ID]) > 0:
			behind = append(behind, r)
		case passiveReserved(r, repl):
			head = append(head, r)
		default:
			tail = append(tail, r)
		}
	}
	for len(behind) > 0 {
		var still []passiveRow
		placed := false
		for _, r := range behind {
			at := -1
			for i, h := range head {
				if containsString(supersededBy[r.mem.ID], h.mem.ID) {
					at = i
					break
				}
			}
			if at < 0 {
				still = append(still, r)
				continue
			}
			at++
			for at < len(head) && len(supersededBy[head[at].mem.ID]) > 0 && containsString(supersededBy[head[at].mem.ID], head[at-1].mem.ID) {
				at++
			}
			head = append(head[:at], append([]passiveRow{r}, head[at:]...)...)
			placed = true
		}
		behind = still
		if !placed {
			// never fetched): the row keeps its slot at the end of the reserved run.
			head = append(head, behind...)
			break
		}
	}
	return append(head, tail...)
}

func containsString(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

func passiveEligible(rows []passiveRow, now time.Time) (eligible, withheld []passiveRow) {
	eligible = make([]passiveRow, 0, len(rows))
	for _, r := range rows {
		switch state, _ := ValidityState(r.mem.ValidFrom, r.mem.ValidUntil, r.mem.VerifiedAt, now); state {
		case ValidityExpired, ValidityFuture:
			withheld = append(withheld, r)
		default:
			eligible = append(eligible, r)
		}
	}
	return eligible, withheld
}

type passiveLoser struct {
	row    passiveRow
	lostTo []string
}

type passiveRow struct {
	mem                  Memory
	age                  float64
	decay                float64
	score                float64
	nearDuplicateDemoted bool
}

// passiveTwoPass returns the window ordered with the behavioral reservation
// first. Rows in floorBlocked still take backfill slots but are skipped when
// filling the floor.
func passiveSelect(rows []passiveRow, pol SlicePolicy, floorBlocked map[string]bool) (chosen, rest []passiveRow, floor map[string]bool) {
	if !pol.TwoPass || pol.BehaviorFloor <= 0 {
		return rows, nil, nil
	}
	poolCap := passivePoolCap(pol, len(rows))
	picked, floorN := passiveTwoPass(rows, pol, poolCap, floorBlocked)
	floor = make(map[string]bool, floorN)
	for _, r := range picked[:floorN] {
		floor[r.mem.ID] = true
	}
	for _, r := range rows {
		if !containsPassiveRow(picked, r.mem.ID) {
			rest = append(rest, r)
		}
	}
	return picked, rest, floor
}

// passivePoolCap is how many rows the two-pass selection admits: twice the item
// cap, never more than the window, and never fewer than the behavioral floor it
// has to honour.
func passivePoolCap(pol SlicePolicy, window int) int {
	cap := pol.ItemCap
	if cap <= 0 {
		cap = pol.OverFetch
	}
	pool := 2 * cap
	if pol.BehaviorFloor > pool {
		pool = pol.BehaviorFloor
	}
	if pool > window {
		pool = window
	}
	if pool < 0 {
		pool = 0
	}
	return pool
}

func containsPassiveRow(rows []passiveRow, id string) bool {
	for _, r := range rows {
		if r.mem.ID == id {
			return true
		}
	}
	return false
}

// passiveTwoPass selects the unpinned rows needed to complete the behavioral
// floor, then backfills the pool from the window in rank order. Pinned rows
// are already reserved ahead of ranking, so they stay out of the pick (keeping
// their window order rather than being lifted ahead of higher-ranked pins) but
// still count toward the floor and category caps they satisfy. Caps on
// non-behavioral categories are enforced on membership by the assembler after
// its predicate drops, so rows a predicate removes can be backfilled.
func passiveTwoPass(rows []passiveRow, pol SlicePolicy, poolCap int, floorBlocked map[string]bool) ([]passiveRow, int) {
	behavioral := make(map[string]bool, len(pol.BehaviorCategories))
	for _, c := range pol.BehaviorCategories {
		behavioral[c] = true
	}
	used := make(map[string]bool, len(rows)+1)
	picked := make([]passiveRow, 0, len(rows))
	counts := make(map[string]int, len(behavioral))
	held := 0
	for _, r := range rows {
		if r.mem.Pinned && behavioral[r.mem.Category] {
			held++
			counts[r.mem.Category]++
		}
	}
	for {
		best := -1
		var bestScore float64
		for i, r := range rows {
			cat := r.mem.Category
			if used[r.mem.ID] || floorBlocked[r.mem.ID] || r.mem.Pinned || !behavioral[cat] {
				continue
			}
			if capN, ok := pol.CategoryCaps[cat]; ok && capN > 0 && counts[cat] >= capN {
				continue
			}
			s := r.score
			if w, ok := pol.CategoryWeights[cat]; ok {
				s *= w
			}
			if best == -1 || s > bestScore {
				best, bestScore = i, s
			}
		}
		if best == -1 || held+len(picked) >= pol.BehaviorFloor {
			break
		}
		used[rows[best].mem.ID] = true
		counts[rows[best].mem.Category]++
		picked = append(picked, rows[best])
	}
	floorN := len(picked)
	for _, r := range rows {
		if len(picked) >= poolCap {
			break
		}
		if !used[r.mem.ID] {
			used[r.mem.ID] = true
			picked = append(picked, r)
		}
	}
	return picked, floorN
}

func (s *Store) passiveDemote(rows []passiveRow, observed []string, prior passiveDropped, links passiveLinks, pol SlicePolicy, now time.Time) ([]passiveRow, []passiveLoser) {
	// Rows a previous pass removed are not selected, but their supersedes edges
	// still sink their targets, so the sink keeps their ids.
	rows = passiveSink(rows, observed, links)
	ids := make([]string, len(rows))
	// Pinned || RetentionExempt, so this must too or the two orderings disagree
	nearDupProtected := make(map[string]bool, len(rows))
	for i, r := range rows {
		ids[i] = r.mem.ID
		nearDupProtected[r.mem.ID] = r.mem.Pinned || RetentionExempt(r.mem)
	}
	// A passive set under ItemCap can still be cut by the surface's response
	// byte cap, so the demotion runs on every set.
	threshold := pol.DemotionThreshold
	if threshold <= 0 {
		s.mu.RLock()
		threshold = s.demotionThreshold
		s.mu.RUnlock()
	}
	pairs := links.nearDuplicates(ids, nearDupProtected, threshold)
	// A protected row is never a near-duplicate loser: not removed from a drop
	// bucket, and not demoted in a reorder-only one. nearDuplicateVerdict
	// already flips a pair with one protected side, so this also drops a pair
	// whose two sides are protected, leaving both in rank order.
	if pol.DropDemotedLosers {
		pairs = append(pairs, links.restatingDropped(ids, prior, threshold)...)
	}
	contradicted := map[string]bool{}
	if pol.DropDemotedLosers {
		contradicted = links.contradicting(append(prior.ids(), ids...))
	}
	removable := make([]demotionPairs, 0, len(pairs))
	for _, pr := range pairs {
		if nearDupProtected[pr.loser] || (pol.DropDemotedLosers && contradicted[pr.loser]) {
			continue
		}
		removable = append(removable, pr)
	}
	pairs = removable
	if len(pairs) > 0 {
		mems := make([]Memory, len(rows), len(rows)+len(prior.rows))
		for i, r := range rows {
			mems[i] = r.mem
		}
		pairs = links.exemptReplacements(pairs, append(mems, prior.rows...), now)
	}
	penalty, against := demotionVerdicts(pairs)
	if len(penalty) == 0 {
		return rows, nil
	}
	if pol.DropDemotedLosers {
		kept := make([]passiveRow, 0, len(rows))
		var removed []passiveLoser
		for _, r := range rows {
			if penalty[r.mem.ID] == 0 {
				kept = append(kept, r)
				continue
			}
			removed = append(removed, passiveLoser{row: r, lostTo: against[r.mem.ID]})
		}
		return kept, removed
	}
	for i := range rows {
		rows[i].nearDuplicateDemoted = penalty[rows[i].mem.ID] > 0
	}
	return StableDemote(rows, func(r passiveRow) string { return r.mem.ID }, penalty), nil
}

func passiveCandidate(r passiveRow, fetchedBy string) Candidate {
	c := Candidate{Memory: r.mem}
	c.Base = float64(r.mem.Importance)
	c.AgeDays = r.age
	c.Decay = r.decay
	c.Score = r.score
	c.FTSRank, c.VectorRank, c.VectorScore = -1, -1, -1
	c.FetchedBy = fetchedBy
	c.NearDuplicateDemoted = r.nearDuplicateDemoted
	return c
}

func decayRankingSQLAt(now time.Time, hasTier bool) (string, []any) {
	stamp := now.UTC().Format(stampLayoutForSQL)
	base := DecayRankingSQLWithTier(hasTier)
	occurrences := strings.Count(base, "julianday('now')")
	args := make([]any, 0, occurrences)
	for i := 0; i < occurrences; i++ {
		args = append(args, stamp)
	}
	return strings.ReplaceAll(base, "julianday('now')", "julianday(?)"), args
}

// passiveColumns is the shape of the store this request is reading: the SELECT
// list to use, and whether the tier half of the decay order is available.
type passiveColumns struct {
	list        string
	HasTier     bool
	HasScope    bool
	HasValidity bool
	// HasScopeIndex reports whether the store carries memory_scope_counts, the
	// per-project summary a scope-filtered passive read uses to skip a bucket
	// whose stored scopes all conflict with the request.
	HasScopeIndex bool
	// HasProvenance gates the evidence read: memory_provenance is a table added
	// in a later migration, so an older store has no such column. That read fails
	// loudly rather than degrading to "no evidence", which would drop the session
	// context this function exists to provide for exactly that store.
	HasProvenance   bool
	ProvenanceKnown bool
}

const (
	passiveScopeColumnFloor      = 12
	passiveRetentionColumnFloor  = 19
	passiveValidityColumnFloor   = 10
	passiveProvenanceColumnFloor = 18
	passiveScopeIndexFloor       = 33
)

func passiveColumnsFor(s *Store) (passiveColumns, error) {
	var hasScope, hasScopeIndex, hasTier, hasValidity, hasProvenance bool
	var versionKnown bool

	version, versionErr := dbUserVersion(s.queryDB())
	if versionErr == nil {
		versionKnown = true
		hasScope = version >= passiveScopeColumnFloor
		hasScopeIndex = version >= passiveScopeIndexFloor
		hasTier = version >= passiveRetentionColumnFloor
		hasProvenance = version >= passiveProvenanceColumnFloor
		hasValidity = version >= passiveValidityColumnFloor
	} else {
		s.logger.Warn("candidates: passive read could not read the store's schema version", "error", versionErr)
	}

	names := append([]string(nil), memoryColumnNames...)
	for i, c := range names {
		switch {
		case c == "scope" && !hasScope:
			names[i] = "NULL AS scope"
		case c == "retention" && !hasTier:
			names[i] = "'' AS retention"
		case c == "expires_at" && !hasTier:
			names[i] = "NULL AS expires_at"
		case c == "valid_from" && !hasValidity:
			names[i] = "NULL AS valid_from"
		case c == "valid_until" && !hasValidity:
			names[i] = "NULL AS valid_until"
		case c == "verified_at" && !hasValidity:
			names[i] = "NULL AS verified_at"
		}
	}
	return passiveColumns{
		list:            qualifyColumnsFrom(names, ""),
		HasTier:         hasTier,
		HasScope:        hasScope,
		HasScopeIndex:   hasScopeIndex,
		HasValidity:     hasValidity,
		HasProvenance:   hasProvenance,
		ProvenanceKnown: versionKnown,
	}, nil
}

// isMissingTable reports whether an error is the absence of a TABLE, which is the
// one evidence-read failure that means "this store has never recorded an
// observation" rather than "this read did not work".
func isMissingTable(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such table")
}

type evidenceReadMode int

const (
	evidenceReadPlain evidenceReadMode = iota
	evidenceReadAttemptTolerating
	// evidenceReadSkip reports zero without reading, which is honest only when the
	evidenceReadSkip
)

// evidenceReadMode is the three-way decision, and the order matters: what the store
// is KNOWN to have is asked first, because "present" is the only state that admits
// the plain read, and "unknown" is checked before "absent" so an unreadable version
// never takes the skipping branch.
func (c passiveColumns) evidenceReadMode() evidenceReadMode {
	switch {
	case c.HasProvenance:
		return evidenceReadPlain
	case !c.ProvenanceKnown:
		return evidenceReadAttemptTolerating
	default:
		return evidenceReadSkip
	}
}
