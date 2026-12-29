package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// asOfSearch runs one historical retrieval: the request the assembler builds for
// an as_of read, with the clock the read is about. Now is set to the same
// instant on purpose — the assembler binds both — and a test that set only AsOf
// would be testing a request shape no caller produces.
func asOfSearch(t *testing.T, s *Store, projectID, query, stamp string) *CandidateSet {
	t.Helper()
	at := asOfAt(t, stamp)
	set, err := s.Candidates(context.Background(), asOfRequest(projectID, query, at))
	if err != nil {
		t.Fatalf("Candidates as_of %s: %v", stamp, err)
	}
	return set
}

// asOfRequest is the same request with the project, condition and clock filled
// in, so the two callers below differ only in the vector leg they ask for.
func asOfRequest(projectID, query string, at time.Time) CandidateRequest {
	return CandidateRequest{
		ProjectID: projectID,
		Mode:      ProjectScoped,
		Query:     query,
		Condition: CondHybrid,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	}
}

// TestCandidatesAsOfCannotResurrectARedactedCredential: the two features
// interact in the direction that matters, and nothing in either one's own tests
// covers it. #656 redacts a credential on the way INTO a history row, which is the
// only place Ghost keeps text it no longer holds anywhere else — and #647's read is
// a new way to ask for that text by instant. A memory whose pre-edit wording held
// a credential is redacted in the version row, so a read at the instant of that
// version returns the redaction, never the value. The write path refuses such
// content outright now, which is why the fixture goes in through CreateFromCorpus:
// a pre-guard row is the only way one exists, and the point of the test is that
// even a row that does exist cannot be read back out.
func TestCandidatesAsOfCannotResurrectARedactedCredential(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	credential := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"

	id, err := s.CreateFromCorpus(ctx, testProject, Memory{
		Category: "fact", Importance: 0.5, Source: "onboarding",
		Content: "the deploy key is " + credential,
	})
	if err != nil {
		t.Fatalf("CreateFromCorpus: %v", err)
	}
	// The rotation is what files a version row holding the OLD text, which is the
	// copy an as_of read would otherwise hand back. Both rows are stamped apart so
	// the read lands BETWEEN them: within one second they share a timestamp, and a
	// read at or after the rotation would return the new text and prove nothing
	// about the old one.
	if err := s.UpdateMemory(ctx, testProject, id, strPtr("the deploy key was rotated"), nil, nil, nil); err != nil {
		t.Fatalf("UpdateMemory: %v", err)
	}
	entries, err := s.MemoryHistory(ctx, id, 0)
	if err != nil {
		t.Fatalf("MemoryHistory: %v", err)
	}
	stamps := make([]string, len(entries))
	for i := range stamps {
		stamps[i] = asOfStampSave
	}
	if len(stamps) > 1 {
		stamps[len(stamps)-1] = asOfStampLate
	}
	stampHistory(t, s, id, stamps...)

	set, err := s.MemoriesAsOf(ctx, testProject, asOfAt(t, "2027-01-15 00:00:00"))
	if err != nil {
		t.Fatalf("MemoriesAsOf between the writes: %v", err)
	}
	row, ok := asOfContentByID(t, set)[id]
	if !ok {
		t.Fatalf("the memory is absent from the read, want its pre-rotation version: %v", asOfContentByID(t, set))
	}
	if strings.Contains(row.Content, credential) {
		t.Errorf("the read returns the credential verbatim: the redaction lives in the history row, " +
			"and a read that handed the value back would resurrect it through a surface the " +
			"redaction path never sees")
	}
	// The positive half, because "the credential is absent" is also what an EMPTY
	// content would satisfy. The redacted text says what was removed and keeps
	// nothing of the value.
	if !strings.Contains(row.Content, "<redacted:") {
		t.Errorf("the read returns %q, want the redaction marker: the pre-rotation version is the "+
			"one the read is about, so an unmarked answer would mean the wrong version was returned",
			row.Content)
	}
}

// TestCandidatesAsOfWithNoExtractableTermReturnsNoRows: a term match over no
// terms matches nothing. The extraction drops a query whose every word trims to
// empty — punctuation only, or a word holding nothing the trim keeps — and the
// historical leg used to read that empty list as "no keyword filter" and call
// every in-scope version a hit. The same query without as_of returns no rows,
// so the historical answer must not turn "the query was never applied" into an
// answerable block of the whole project.
func TestCandidatesAsOfWithNoExtractableTermReturnsNoRows(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, content := range []string{
		"the deploy key rotation runbook lives in the ops wiki",
		"the retention window is seven days for session rows",
	} {
		if _, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", content, "mcp", 0.5, nil, Provenance{}); err != nil {
			t.Fatalf("save %q: %v", content, err)
		}
	}
	at := asOfAt(t, asOfStampFarFuture)
	for _, query := range []string{"!!!", "€"} {
		set, err := s.Candidates(ctx, CandidateRequest{
			ProjectID: testProject,
			Mode:      ProjectScoped,
			Query:     query,
			Condition: CondFTSOnly,
			Params:    DefaultSearchParams(),
			Now:       at,
			AsOf:      &at,
			Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
		})
		if err != nil {
			t.Fatalf("Candidates as_of %q: %v", query, err)
		}
		if len(set.Rows) != 0 {
			t.Errorf("query %q returns %v, want no rows: no term was extracted, so the keyword leg matched nothing", query, candidateIDs(t, set))
		}
		leg := set.Legs["fts"]
		if !leg.Applicable || !leg.Attempted || !leg.Available {
			t.Errorf("query %q reports the keyword leg as %+v, want it applicable, attempted and available: the leg ran and answered nothing", query, leg)
		}
		if leg.Eligible != 0 {
			t.Errorf("query %q reports %d eligible rows, want 0: an empty term list must not make every version eligible", query, leg.Eligible)
		}
	}
}

// TestCandidatesAsOfBoundsTheTailLikeTheCurrentPath: the current path caps the
// tail at the window, so a candidate set never exceeds roughly twice Fetch.Limit
// however many rows matched. A historical read that returns every match instead
// materialises the whole matching corpus — one Memory with its full content per
// match — and then walks all of it through every assembler stage and the trace's
// signals. The bound is parity, not a new policy: the leg status already discloses
// that the keyword leg was truncated, so a capped tail stays honest about what it
// did not read.
func TestCandidatesAsOfBoundsTheTailLikeTheCurrentPath(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 25 {
		if _, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact",
			fmt.Sprintf("the snapshot retention window is %d days for bucket %c", i%7+1, 'a'+i),
			"mcp", 0.5, nil, Provenance{}); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}
	at := asOfAt(t, asOfStampFarFuture)
	set, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject,
		Mode:      ProjectScoped,
		Query:     "snapshot retention",
		Condition: CondFTSOnly,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(set.Rows) > 20 {
		t.Errorf("the set holds %d rows for a window of 10, want at most 20: hydrateTail caps the tail at the window, and an unbounded one walks the whole matching corpus", len(set.Rows))
	}
	if !set.Widened {
		t.Error("Widened is false, want true: a set capped at the window with more matches behind it is exactly the widened case the assembler filters over")
	}
	// The rows it does return are the TOP of the historical order, not an arbitrary
	// slice: every row here shares a category, so the score is the base and the
	// window's bases outrank the tail's by construction. An ascending pair would
	// mean a tail row was placed inside the window.
	for i := 1; i < len(set.Rows); i++ {
		if set.Rows[i-1].Score < set.Rows[i].Score {
			t.Errorf("row %d scores %v and row %d scores %v, want the window's rows ahead of the tail's", i-1, set.Rows[i-1].Score, i, set.Rows[i].Score)
		}
	}
	// The disclosure has to cover the bound: the leg says it was cut short, and a
	// caller that trusts CoverageComplete would otherwise read a short set as whole.
	if !set.Legs["fts"].Truncated {
		t.Error("the keyword leg does not report truncation, so a capped set would read as a complete one")
	}
}

// TestCandidatesAsOfAppliesDecayOnce: a historical read ranks by matched terms
// then the decay composite at T, so decay enters the ranking once. The window
// and the tail are ordered by the base assigned from that composite rather than
// multiplied by the factor again, which used to let a lower-importance fresh
// row overtake a higher-composite older one.
func TestCandidatesAsOfAppliesDecayOnce(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	seeds := []struct {
		content, created string
		importance       float32
	}{
		{"zebra alpha overlays the archive", "2029-12-27 00:00:00", 1.0},
		{"zebra bravo keeps the log fresh", "2030-01-01 00:00:00", 0.8},
		{"zebra charlie ages on the long curve", "2029-06-15 00:00:00", 0.6},
		{"zebra delta sits at the instant", "2030-01-01 00:00:00", 0.17},
	}
	ids := make([]string, len(seeds))
	for i, sd := range seeds {
		id, err := s.Create(ctx, testProject, Memory{
			Category: "pattern", Content: sd.content, Source: "manual", Importance: sd.importance,
		})
		if err != nil {
			t.Fatalf("Create %q: %v", sd.content, err)
		}
		ids[i] = id
		if _, err := s.db.ExecContext(ctx, `UPDATE memories SET created_at = ? WHERE id = ?`, sd.created, id); err != nil {
			t.Fatalf("stamp %q: %v", sd.content, err)
		}
		stampHistory(t, s, id, asOfStampFarFuture)
	}

	at := asOfAt(t, asOfStampFarFuture)
	req := asOfRequest(testProject, "zebra", at)
	req.Fetch.Limit = 2
	set, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if got := candidateIDs(t, set); !sameIDs(got, ids) {
		t.Errorf("as_of order = %v, want %v: the window and the tail follow the composite order, not a second decay pass", got, ids)
	}
}

// TestCandidatesAsOfDoesNotDependOnMemoryProvenance: schema v18 added
// memory_provenance — the append-only EVIDENCE table, several rows per memory,
// answering "who or what supports this memory". A historical read must neither
// read it nor fail without it, and the only way to be sure of both is to remove
// it: every statement in the as_of path has to work against a database that has
// no such table, which is exactly what a store that predates v18 looks like to
// this read.
//
// It is also the reason the candidate carries no evidence counts. A count taken
// now describes the present — evidence records are not versioned, and none of
// them can be dated back to an instant — so a historical read that filled it in
// would be reporting present-day support for a past memory. The counts stay zero
// and the surface says so, because a zero renders as "no recorded evidence",
// which is a claim.
func TestCandidatesAsOfDoesNotDependOnMemoryProvenance(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	id, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "the evidence table records observations, not versions", "mcp", 0.5, nil, Provenance{})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	// The evidence row has to exist before the table goes, or the test would be
	// proving that a read works against a store that never had one — which is a
	// weaker claim.
	var observed int
	if err := s.db.QueryRow(`SELECT count(*) FROM memory_provenance WHERE memory_id = ?`, id).Scan(&observed); err != nil {
		t.Fatalf("count evidence rows: %v", err)
	}
	if observed == 0 {
		t.Fatal("the save recorded no evidence row, so this fixture would not prove non-dependence")
	}
	if _, err := s.db.Exec(`DROP TABLE memory_provenance`); err != nil {
		t.Fatalf("drop memory_provenance: %v", err)
	}

	// The set read, and the retrieval, both still work.
	set, err := s.MemoriesAsOf(ctx, testProject, asOfAt(t, asOfStampFarFuture))
	if err != nil {
		t.Fatalf("MemoriesAsOf against a store with no evidence table: %v", err)
	}
	if _, ok := asOfContentByID(t, set)[id]; !ok {
		t.Errorf("the set read lost the memory against a store with no evidence table: %v", asOfContentByID(t, set))
	}
	candidates := asOfSearch(t, s, testProject, "evidence observations", asOfStampFarFuture)
	if !containsID(candidates, id) {
		t.Errorf("the historical search lost the memory against a store with no evidence table: %v", candidateIDs(t, candidates))
	}
	// And the counts are absent rather than zero-because-they-were-read, which is
	// what the surface's disclosure is about.
	for _, c := range candidates.Rows {
		if c.Evidence != (EvidenceCounts{}) {
			t.Errorf("row %s carries evidence counts %+v, want none: a historical read cannot date an observation", c.ID, c.Evidence)
		}
	}
}

// TestCandidatesAsOfRefusesAVectorOnlyCondition: vector-only retrieval on a
// historical content set is not a degraded answer, it is an impossible one — and
// an impossible request has to be refused rather than answered with the keyword
// leg, because a caller that asked for the vector leg and got keyword results
// cannot tell which leg produced them from the rows alone.
func TestCandidatesAsOfRefusesAVectorOnlyCondition(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	at := asOfAt(t, asOfStampFarFuture)
	_, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject,
		Mode:      ProjectScoped,
		Query:     "anything",
		QueryVec:  []float32{0.1, 0.2, 0.3},
		Condition: CondVectorOnly,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	})
	if err == nil {
		t.Fatal("a vector-only historical search was answered, want it refused")
	}
	if !strings.Contains(err.Error(), "vector") {
		t.Errorf("the refusal is %q, want it to name the vector leg it cannot run", err)
	}
}

// TestCandidatesAsOfDoesNotBorrowTheCurrentLinkGraph: memory_links has no
// history — an edge records when it was invalidated, not what the graph looked
// like at T — so the current supersede and near-duplicate demotions would import
// the present into a past answer. The historical demotion comes from the
// supersede/unsupersede sequence instead, and the edge read is reported as not
// applicable so no conflict claim is made in either direction.
func TestCandidatesAsOfDoesNotBorrowTheCurrentLinkGraph(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	replaced, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "the WAL checkpoint interval defaults to one thousand pages", "mcp", 0.5, nil, Provenance{})
	if err != nil {
		t.Fatalf("save the replaced memory: %v", err)
	}
	replacement, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "the WAL checkpoint interval is configured per connection", "mcp", 0.5, nil, Provenance{})
	if err != nil {
		t.Fatalf("save the replacement: %v", err)
	}
	if err := s.CreateLink(ctx, replacement, replaced, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	stampHistory(t, s, replaced, asOfStampSave, asOfStampRewrite)
	stampHistory(t, s, replacement, asOfStampSave)

	// At the rewrite the claim is live, and a claim about a memory that is in the
	// answer demotes it — the same rule the current path applies.
	atRewrite := asOfSearch(t, s, testProject, "WAL checkpoint interval", asOfStampRewrite)
	ids := candidateIDs(t, atRewrite)
	if !containsID(atRewrite, replaced) || !containsID(atRewrite, replacement) {
		t.Fatalf("the historical search returned %v, want both memories: the claim is about one of them, not a reason to hide it", ids)
	}
	if pos(ids, replaced) < pos(ids, replacement) {
		t.Errorf("the superseded memory %s ranks first at %s, want the claim recorded at that instant to demote it", replaced, asOfStampRewrite)
	}
	if atRewrite.EdgesStatus.Status != edgesNotApplicable {
		t.Errorf("the edge status is %q, want %q: no historical read of the link graph ran", atRewrite.EdgesStatus.Status, edgesNotApplicable)
	}

	// Before the claim, neither is demoted. The two memories are otherwise
	// identical in kind, so the composite cannot separate them on its own: with
	// the claim recorded, the replacement outranks the memory it replaced, and
	// with no claim recorded, nothing says it should.
	before := asOfSearch(t, s, testProject, "WAL checkpoint interval", asOfStampSave)
	if pos(candidateIDs(t, before), replaced) < pos(candidateIDs(t, before), replacement) {
		t.Errorf("the memory ranks above its replacement at %s, want the recorded claim at %s to be the only thing that demotes it",
			asOfStampSave, asOfStampRewrite)
	}
}

// TestCandidatesAsOfReportsAPreV17MemoryAsUnrecorded: a memory with no recorded
// version cannot be matched, because the store does not know what it said at T —
// and it cannot be reported as a near-miss either. The read counts it, and the
// count is what a surface turns into the sentence telling a reader that the set
// it is looking at has a gap in it.
func TestCandidatesAsOfReportsAPreV17MemoryAsUnrecorded(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	known, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "a memory this build wrote about snapshots", "mcp", 0.5, nil, Provenance{})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	legacy, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "a pre-history memory that also mentions snapshots", "mcp", 0.5, nil, Provenance{})
	if err != nil {
		t.Fatalf("save the legacy memory: %v", err)
	}
	stampHistory(t, s, known, asOfStampSave)
	dropHistory(t, s, legacy)

	set := asOfSearch(t, s, testProject, "snapshots", asOfStampSave)
	if !containsID(set, known) {
		t.Errorf("the recorded memory is missing from %v, want it matched", candidateIDs(t, set))
	}
	if containsID(set, legacy) {
		t.Error("a memory with no recorded version was matched, want it left out: the store cannot say what it held at that instant")
	}
	if set.Unrecorded != 1 {
		t.Errorf("Unrecorded = %d, want 1: the pre-v17 memory is the one gap in this read", set.Unrecorded)
	}
	if note := AsOfUnknownNote(set.Unrecorded); note == "" {
		t.Error("AsOfUnknownNote(1) is empty, want the sentence that names the gap")
	}
	// A read with no gap has no sentence, so a surface cannot print a disclosure
	// that has stopped being true.
	if note := AsOfUnknownNote(0); note != "" {
		t.Errorf("AsOfUnknownNote(0) = %q, want empty", note)
	}
}

// TestCandidatesAsOfKeepsALiveSupersedeEdgeWhenAnotherIsWithdrawn: history
// records one event per edge, with related_id naming the source. With two live
// superseders, withdrawing one edge records an unsupersede row for that edge
// while the other edge is still live; reading only the newest claim row for the
// target clears the marker and lets the target outrank the superseder that
// still holds it down at the instant.
func TestCandidatesAsOfKeepsALiveSupersedeEdgeWhenAnotherIsWithdrawn(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	at := asOfAt(t, "2030-01-01 00:00:00")

	target, err := s.Create(ctx, testProject, Memory{
		Category: "preference", Content: "checkpoint interval target", Source: "manual", Importance: 0.9,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	sourceA, err := s.Create(ctx, testProject, Memory{
		Category: "preference", Content: "checkpoint interval sourceA", Source: "manual", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create sourceA: %v", err)
	}
	sourceB, err := s.Create(ctx, testProject, Memory{
		Category: "preference", Content: "checkpoint interval sourceB", Source: "manual", Importance: 0.4,
	})
	if err != nil {
		t.Fatalf("create sourceB: %v", err)
	}
	if err := s.CreateLink(ctx, sourceA, target, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("link sourceA: %v", err)
	}
	if err := s.CreateLink(ctx, sourceB, target, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("link sourceB: %v", err)
	}
	if _, err := s.InvalidateLink(ctx, sourceB, target, "supersedes"); err != nil {
		t.Fatalf("invalidate sourceB: %v", err)
	}

	row := asOfContentByID(t, mustAsOf(t, s, "2030-01-01 00:00:00"))[target]
	if row.SupersededBy != sourceA {
		t.Errorf("SupersededBy at T = %q, want %s: the live edge from %s survives the withdrawal of %s's edge", row.SupersededBy, sourceA, sourceA, sourceB)
	}

	currentReq := CandidateRequest{
		ProjectID: testProject, Mode: ProjectScoped,
		Query: "checkpoint interval", Condition: CondFTSOnly,
		Params: DefaultSearchParams(), Now: at,
		Fetch: Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	}
	current, err := s.Candidates(ctx, currentReq)
	if err != nil {
		t.Fatalf("Candidates current: %v", err)
	}
	asOf, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject, Mode: ProjectScoped,
		Query: "checkpoint interval", Condition: CondFTSOnly,
		Params: DefaultSearchParams(), Now: at, AsOf: &at,
		Fetch: Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	})
	if err != nil {
		t.Fatalf("Candidates as_of: %v", err)
	}
	gotCurrent := candidateIDs(t, current)
	gotAsOf := candidateIDs(t, asOf)
	if pos(gotAsOf, target) < pos(gotAsOf, sourceA) {
		t.Errorf("as_of order = %v, want %s ahead of %s: the live supersede edge still demotes the target at T", gotAsOf, sourceA, target)
	}
	if !sameIDs(gotCurrent, gotAsOf) {
		t.Errorf("current order = %v, as_of order = %v, want the live supersede edge to rank both the same way", gotCurrent, gotAsOf)
	}
}

// TestCandidatesAsOfDemotesTargetForAnyCoPresentLiveSuperseder: a target can
// have more than one live supersede edge at T. The newest source may not match
// the query while another live source does, and any live edge co-present demotes
// the target at T exactly as the present path demotes it for any live edge in
// the answer.
func TestCandidatesAsOfDemotesTargetForAnyCoPresentLiveSuperseder(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	at := asOfAt(t, "2030-01-01 00:00:00")

	target, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "checkpoint interval target", Source: "manual", Importance: 0.9,
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	sourceB, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "checkpoint interval sourceB", Source: "manual", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create sourceB: %v", err)
	}
	sourceA, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "unrelated newest sourceA", Source: "manual", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("create sourceA: %v", err)
	}
	if err := s.CreateLink(ctx, sourceB, target, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("link sourceB: %v", err)
	}
	if err := s.CreateLink(ctx, sourceA, target, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("link sourceA: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE memory_history SET recorded_at = ?`, asOfStampSave); err != nil {
		t.Fatalf("stamp history: %v", err)
	}

	row := asOfContentByID(t, mustAsOf(t, s, asOfStampFarFuture))[target]
	if row.SupersededBy != sourceA {
		t.Errorf("SupersededBy at T = %q, want the newest live source %s", row.SupersededBy, sourceA)
	}

	req := CandidateRequest{
		ProjectID: testProject, Mode: ProjectScoped,
		Query: "checkpoint interval", Condition: CondFTSOnly,
		Params: DefaultSearchParams(), Now: at,
		Fetch: Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	}
	current, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates current: %v", err)
	}
	asOfReq := req
	asOfReq.AsOf = &at
	asOf, err := s.Candidates(ctx, asOfReq)
	if err != nil {
		t.Fatalf("Candidates as_of: %v", err)
	}
	gotCurrent := candidateIDs(t, current)
	gotAsOf := candidateIDs(t, asOf)
	if pos(gotCurrent, sourceB) > pos(gotCurrent, target) {
		t.Errorf("current order = %v, want %s ahead of %s: the co-present live edge demotes the target", gotCurrent, sourceB, target)
	}
	if pos(gotAsOf, sourceB) > pos(gotAsOf, target) {
		t.Errorf("as_of order = %v, want %s ahead of %s: the co-present live edge demotes the target at T too", gotAsOf, sourceB, target)
	}
}

// TestCandidatesAsOfIgnoresScopeConflictingSuperseder: a live edge whose
// endpoint scopes conflict marks nothing on the present path, and the historical
// path uses the same rule on the current rows' scope (scope is not versioned).
// A conflicting source present in the answer must not demote the target; the
// matching-scope source is outside the keyword answer.
func TestCandidatesAsOfIgnoresScopeConflictingSuperseder(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	at := asOfAt(t, "2030-01-01 00:00:00")

	target, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "checkpoint interval target", Source: "manual", Importance: 0.9,
		Scope: map[string]string{"environment": "prod"},
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	dev, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "checkpoint interval dev", Source: "manual", Importance: 0.5,
		Scope: map[string]string{"environment": "dev"},
	})
	if err != nil {
		t.Fatalf("create dev: %v", err)
	}
	prod, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "unrelated newest prod", Source: "manual", Importance: 0.5,
		Scope: map[string]string{"environment": "prod"},
	})
	if err != nil {
		t.Fatalf("create prod: %v", err)
	}
	if err := s.CreateLink(ctx, dev, target, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("link dev: %v", err)
	}
	if err := s.CreateLink(ctx, prod, target, "supersedes", 1.0, "auto"); err != nil {
		t.Fatalf("link prod: %v", err)
	}

	row := asOfContentByID(t, mustAsOf(t, s, asOfStampFarFuture))[target]
	if row.SupersededBy != prod {
		t.Errorf("SupersededBy at T = %q, want the non-conflicting source %s", row.SupersededBy, prod)
	}
	if len(row.SupersededByAll) != 1 || row.SupersededByAll[0] != prod {
		t.Errorf("SupersededByAll at T = %v, want [%s]: the conflicting source marks nothing", row.SupersededByAll, prod)
	}

	req := CandidateRequest{
		ProjectID: testProject, Mode: ProjectScoped,
		Query: "checkpoint interval", Condition: CondFTSOnly,
		Params: DefaultSearchParams(), Now: at,
		Fetch: Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 10},
	}
	current, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates current: %v", err)
	}
	asOfReq := req
	asOfReq.AsOf = &at
	asOf, err := s.Candidates(ctx, asOfReq)
	if err != nil {
		t.Fatalf("Candidates as_of: %v", err)
	}
	gotCurrent := candidateIDs(t, current)
	gotAsOf := candidateIDs(t, asOf)
	if pos(gotCurrent, target) > pos(gotCurrent, dev) {
		t.Errorf("current order = %v, want %s ahead of %s: the conflicting scope exempts the edge", gotCurrent, target, dev)
	}
	if pos(gotAsOf, target) > pos(gotAsOf, dev) {
		t.Errorf("as_of order = %v, want %s ahead of %s: the conflicting scope exempts the edge at T too", gotAsOf, target, dev)
	}
}

func pos(list []string, id string) int {
	for i, got := range list {
		if got == id {
			return i
		}
	}
	return -1
}

func TestCandidatesAsOfAppliesCategoryBeforeWindowing(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 10 {
		if _, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact",
			fmt.Sprintf("deploy runbook step %d", i), "mcp", 0.9, nil, Provenance{}); err != nil {
			t.Fatalf("save fact %d: %v", i, err)
		}
	}
	gotchaID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "gotcha",
		"deploy fails when cache cold", "mcp", 0.1, nil, Provenance{})
	if err != nil {
		t.Fatalf("save gotcha: %v", err)
	}
	at := asOfAt(t, asOfStampFarFuture)
	set, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject,
		Mode:      ProjectScoped,
		Query:     "deploy",
		Category:  "gotcha",
		Condition: CondFTSOnly,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 1},
	})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, gotchaID) {
		t.Fatalf("category-filtered as_of search returned %v, want %s: a non-matching row filled the window before the category filter ran", candidateIDs(t, set), gotchaID)
	}
}

func TestCandidatesAsOfCategoryFilterKeepsOverallRank(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 10 {
		if _, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact",
			fmt.Sprintf("deploy runbook step %d", i), "mcp", 0.9, nil, Provenance{}); err != nil {
			t.Fatalf("save fact %d: %v", i, err)
		}
	}
	gotchaID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "gotcha",
		"deploy fails when cache cold", "mcp", 0.1, nil, Provenance{})
	if err != nil {
		t.Fatalf("save gotcha: %v", err)
	}
	at := asOfAt(t, asOfStampFarFuture)
	set, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject,
		Mode:      ProjectScoped,
		Query:     "deploy",
		Category:  "gotcha",
		Condition: CondFTSOnly,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 5},
	})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, gotchaID) {
		t.Fatalf("returned %v, want %s", candidateIDs(t, set), gotchaID)
	}
	for _, c := range set.Rows {
		if c.ID == gotchaID {
			if c.FTSRank != 10 {
				t.Fatalf("gotcha FTSRank = %d, want 10 (overall rank before category filtering)", c.FTSRank)
			}
			return
		}
	}
	t.Fatalf("gotcha %s not found in rows", gotchaID)
}

func TestCandidatesAsOfAppliesScopeBeforeWindowing(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 10 {
		if _, err := s.Create(ctx, testProject, Memory{
			Category: "fact", Content: fmt.Sprintf("deploy runbook step %d", i), Source: "mcp", Importance: 0.9,
			Scope: map[string]string{"environment": "staging"},
		}); err != nil {
			t.Fatalf("save staging %d: %v", i, err)
		}
	}
	prodID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "deploy runbook production", Source: "mcp", Importance: 0.1,
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatalf("save production: %v", err)
	}
	at := asOfAt(t, asOfStampFarFuture)
	set, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject,
		Mode:      ProjectScoped,
		Query:     "deploy",
		Scope:     map[string]string{"environment": "production"},
		Condition: CondFTSOnly,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 1},
	})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, prodID) {
		t.Fatalf("scope-filtered as_of search returned %v, want %s: an out-of-scope row filled the window before the scope filter ran", candidateIDs(t, set), prodID)
	}
}

func TestCandidatesAsOfScopeExcludedReportsAllOutOfScope(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 3 {
		if _, err := s.Create(ctx, testProject, Memory{
			Category: "fact", Content: fmt.Sprintf("deploy runbook step %d", i), Source: "mcp", Importance: 0.9,
			Scope: map[string]string{"environment": "staging"},
		}); err != nil {
			t.Fatalf("save staging %d: %v", i, err)
		}
	}
	at := asOfAt(t, asOfStampFarFuture)
	set, err := s.Candidates(ctx, CandidateRequest{
		ProjectID: testProject,
		Mode:      ProjectScoped,
		Query:     "deploy",
		Scope:     map[string]string{"environment": "production"},
		Condition: CondFTSOnly,
		Params:    DefaultSearchParams(),
		Now:       at,
		AsOf:      &at,
		Fetch:     Fetch{FTSTopK: 20, VectorTopK: 20, Limit: 1},
	})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if len(set.Rows) != 0 {
		t.Fatalf("rows = %v, want none: every matching row is out of scope", candidateIDs(t, set))
	}
	if set.ScopeExcluded == 0 {
		t.Fatalf("ScopeExcluded = 0, want out-of-scope historical matches counted so the outcome reports all_out_of_scope")
	}
}

func TestCandidatesAsOfSearchCarriesSupersededBy(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	oldID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "old deploy note zebra", "mcp", 0.8, nil, Provenance{})
	if err != nil {
		t.Fatalf("save old: %v", err)
	}
	newID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "new deploy note zebra", "mcp", 0.7, nil, Provenance{})
	if err != nil {
		t.Fatalf("save new: %v", err)
	}
	if err := s.CreateLink(ctx, newID, oldID, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	for _, id := range []string{oldID, newID} {
		entries, err := s.MemoryHistory(ctx, id, 0)
		if err != nil {
			t.Fatalf("MemoryHistory(%s): %v", id, err)
		}
		stamps := make([]string, len(entries))
		for i := range stamps {
			stamps[i] = asOfStampSave
		}
		stampHistory(t, s, id, stamps...)
	}

	set := asOfSearch(t, s, testProject, "zebra", asOfStampFarFuture)
	if len(set.Rows) < 2 {
		t.Fatalf("rows = %d, want 2: %v", len(set.Rows), candidateIDs(t, set))
	}
	byID := map[string]Candidate{}
	for _, r := range set.Rows {
		byID[r.ID] = r
	}
	old, ok := byID[oldID]
	if !ok {
		t.Fatalf("old row missing: %v", candidateIDs(t, set))
	}
	newRow, ok := byID[newID]
	if !ok {
		t.Fatalf("new row missing: %v", candidateIDs(t, set))
	}
	if len(old.SupersededBy) != 1 || old.SupersededBy[0] != newID {
		t.Fatalf("old SupersededBy = %v, want [%s]", old.SupersededBy, newID)
	}
	if len(newRow.SupersededBy) != 0 {
		t.Fatalf("new SupersededBy = %v, want empty", newRow.SupersededBy)
	}
}

func TestCandidatesAsOfSearchCarriesOlderSupersederWhenNewestMissing(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	oldID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "old deploy note zebra", "mcp", 0.8, nil, Provenance{})
	if err != nil {
		t.Fatalf("save old: %v", err)
	}
	olderSourceID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "older replacement zebra", "mcp", 0.7, nil, Provenance{})
	if err != nil {
		t.Fatalf("save older source: %v", err)
	}
	newestSourceID, _, _, err := s.UpsertWithProvenance(ctx, testProject, "fact", "newest replacement qux", "mcp", 0.6, nil, Provenance{})
	if err != nil {
		t.Fatalf("save newest source: %v", err)
	}
	if err := s.CreateLink(ctx, olderSourceID, oldID, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink older: %v", err)
	}
	if err := s.CreateLink(ctx, newestSourceID, oldID, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink newest: %v", err)
	}
	for _, id := range []string{oldID, olderSourceID, newestSourceID} {
		entries, err := s.MemoryHistory(ctx, id, 0)
		if err != nil {
			t.Fatalf("MemoryHistory(%s): %v", id, err)
		}
		stamps := make([]string, len(entries))
		for i := range stamps {
			stamps[i] = asOfStampSave
		}
		stampHistory(t, s, id, stamps...)
	}

	set := asOfSearch(t, s, testProject, "zebra", asOfStampFarFuture)
	byID := map[string]Candidate{}
	for _, r := range set.Rows {
		byID[r.ID] = r
	}
	if _, ok := byID[newestSourceID]; ok {
		t.Fatalf("newest source should not match query: %v", candidateIDs(t, set))
	}
	old, ok := byID[oldID]
	if !ok {
		t.Fatalf("old row missing: %v", candidateIDs(t, set))
	}
	if _, ok := byID[olderSourceID]; !ok {
		t.Fatalf("older source missing: %v", candidateIDs(t, set))
	}
	foundOlder := false
	for _, id := range old.SupersededBy {
		if id == olderSourceID {
			foundOlder = true
		}
	}
	if !foundOlder {
		t.Fatalf("old SupersededBy = %v, want it to include older source %s", old.SupersededBy, olderSourceID)
	}
}
