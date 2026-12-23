package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wcatz/ghost/internal/memory"
)

// overCapGhost is a fake Ghost whose Context returns a block longer than the
// host's hook cap, so the with-ghost arm's Execute-level cap can be exercised
// through the real seam rather than through the helper alone.
type overCapGhost struct {
	*fakeGhost
	n int
}

func (g *overCapGhost) Context(_ context.Context, workDir string, _ map[string]string) (string, error) {
	g.calls = append(g.calls, "context "+workDir)
	return strings.Repeat("a", g.n), nil
}

// TestScaleArcIsRegisteredAndValid: the scale arc is in the registry, passes its
// own validation, and seeds a few hundred opening filler records — the store has
// to be larger than the host's load limit for the arc to measure anything.
func TestScaleArcIsRegisteredAndValid(t *testing.T) {
	s, err := StorylineByKey("scale-arc")
	if err != nil {
		t.Fatalf("StorylineByKey: %v", err)
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	filler := 0
	for _, r := range s.Opening {
		if strings.HasPrefix(r.Key, "filler-") {
			filler++
		}
		// Every filler record is an opening record, so the chronology restamp
		// makes it older than every target fact learned in a later stage.
		if at, ok := s.stageOf(r.Key); !ok || at != -1 {
			t.Fatalf("opening record %s is not an opening record (stage %d)", r.Key, at)
		}
	}
	if filler < 200 {
		t.Fatalf("the scale arc seeds %d filler records, want a few hundred", filler)
	}
}

// TestScaleArcFillerHasNearDuplicatesAndSameTopics: the filler includes
// near-duplicate pairs and records on the same topics as the targets — other
// headers, other webhook URLs, other pool caps — so the target facts compete
// with related clutter rather than with unrelated noise.
func TestScaleArcFillerHasNearDuplicatesAndSameTopics(t *testing.T) {
	s := ScaleArc()
	marks := map[string]int{}
	var headers, urls, pools int
	for _, r := range s.Opening {
		if !strings.HasPrefix(r.Key, "filler-") {
			continue
		}
		marks[r.Mark]++
		low := strings.ToLower(r.Content)
		if strings.Contains(low, "idempotency header") {
			headers++
		}
		if strings.Contains(low, "webhook url") {
			urls++
		}
		if strings.Contains(low, "pool cap") {
			pools++
		}
	}
	nearDuplicate := false
	for _, n := range marks {
		if n > 1 {
			nearDuplicate = true
		}
	}
	if !nearDuplicate {
		t.Error("the filler holds no near-duplicate pair (no mark appears twice)")
	}
	if headers == 0 || urls == 0 || pools == 0 {
		t.Errorf("the filler has %d header, %d webhook and %d pool records, want some of each", headers, urls, pools)
	}
}

// TestScaleArcFillerCarriesNoTargetMark: a filler record that carried a target's
// mark would make the arc's absence checks grade the filler instead of the
// target, so the generated vocabulary stays disjoint from the arc's own values.
func TestScaleArcFillerCarriesNoTargetMark(t *testing.T) {
	s := ScaleArc()
	var targets []string
	for _, r := range s.Order() {
		if !strings.HasPrefix(r.Key, "filler-") {
			targets = append(targets, r.Mark)
		}
	}
	for _, r := range s.Opening {
		if !strings.HasPrefix(r.Key, "filler-") {
			continue
		}
		for _, mark := range targets {
			if strings.Contains(r.Content, mark) {
				t.Errorf("filler record %s carries the target mark %q", r.Key, mark)
			}
		}
	}
}

// TestScaleArcFlatNotesHeadCutLosesTheTargets: the head cut keeps the oldest
// notes, so at scale the target facts — learned last — are past the limit and
// the flat-notes arm never sees them. That is the realistic failure the scale
// arc exists to measure.
func TestScaleArcFlatNotesHeadCutLosesTheTargets(t *testing.T) {
	s := ScaleArc()
	r := &Run{Story: s, WorkDir: "/scratch/work/meridian", Ghost: &fakeGhost{}, Agent: &fakeAgent{}, FlatNotes: true, Out: testWriter{t}}
	res, err := r.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for i, sess := range res.Sessions {
		if lines := len(strings.Split(strings.TrimSuffix(sess.Block, "\n"), "\n")); lines > notesLineLimit {
			t.Errorf("session %d block has %d lines, over the %d-line limit", i+1, lines, notesLineLimit)
		}
		if len(sess.Block) > notesByteLimit {
			t.Errorf("session %d block is %d bytes, over the %d-byte limit", i+1, len(sess.Block), notesByteLimit)
		}
	}
	// Session 2 is graded on the target header learned in session 1; session 4
	// on the production cap and session 5 on the reversal, both learned in
	// session 3.
	if strings.Contains(res.Sessions[1].Block, "X-Scale-Dedupe-Token") {
		t.Error("session 2's head-cut block still carries the target header")
	}
	if strings.Contains(res.Sessions[3].Block, "max_conns=180") {
		t.Error("session 4's head-cut block still carries the production pool cap")
	}
	if strings.Contains(res.Sessions[4].Block, "X-Meridian-Dedupe-Key") {
		t.Error("session 5's head-cut block still carries the reversal header")
	}
}

// TestScaleArcFlatNotesNewestKeepsTheTargets: the newest-lines variant keeps the
// last notes, so the target facts survive. The two rows together separate a loss
// about chronology from a loss about Ghost's selection.
func TestScaleArcFlatNotesNewestKeepsTheTargets(t *testing.T) {
	s := ScaleArc()
	r := &Run{Story: s, WorkDir: "/scratch/work/meridian", Ghost: &fakeGhost{}, Agent: &fakeAgent{}, FlatNotesNewest: true, Out: testWriter{t}}
	res, err := r.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Sessions[1].Block, "X-Scale-Dedupe-Token") {
		t.Error("session 2's newest-lines block does not carry the target header")
	}
	if !strings.Contains(res.Sessions[3].Block, "max_conns=180") {
		t.Error("session 4's newest-lines block does not carry the production pool cap")
	}
	if !strings.Contains(res.Sessions[4].Block, "X-Meridian-Dedupe-Key") {
		t.Error("session 5's newest-lines block does not carry the reversal header")
	}
	// The expired header is older than the filler, so this cut drops it: its
	// avoid checks cannot tell anything apart in this row.
	for _, i := range []int{1, 4} {
		if strings.Contains(res.Sessions[i].Block, "X-Legacy-Dedupe-Key") {
			t.Errorf("session %d's newest-lines block still carries the expired header", i+1)
		}
	}
	// The cut drops the file's first lines, and the heading is what says the
	// notes are oldest first: the head row keeps that label, so this one must too.
	for _, i := range []int{1, 3, 4} {
		block := res.Sessions[i].Block
		if !strings.HasPrefix(block, "# Project notes (oldest first)\n\n- ") {
			t.Errorf("session %d's newest-lines block does not start with the heading", i+1)
		}
		if n := strings.Count(block, "\n"); n > notesLineLimit || len(block) > notesByteLimit {
			t.Errorf("session %d's newest-lines block is %d lines, %d bytes: over the load limit", i+1, n, len(block))
		}
	}
}

// TestCutNotesFileNewestKeepsTheSectionHeading: the newest cut carries the
// heading of the section its first kept line belongs to, counted against both
// limits, and adds none when the kept lines already open with one.
func TestCutNotesFileNewestKeepsTheSectionHeading(t *testing.T) {
	const project, user = "# Project notes (oldest first)", "# User notes, all projects (oldest first)"
	file := func(projectLines, userLines, width int) string {
		row := strings.Repeat("a", width-1) + "\n"
		return project + "\n\n" + strings.Repeat(row, projectLines) +
			"\n" + user + "\n\n" + strings.Repeat(row, userLines)
	}
	for _, c := range []struct {
		name, block, heading string
		lines                int
	}{
		{"line limit, project section", file(300, 5, 10), project, notesLineLimit},
		{"byte limit, project section", file(300, 5, 200), project, 0},
		{"line limit, user section", file(5, 300, 10), user, notesLineLimit},
		// The last 200 lines open on the user heading itself.
		{"cut lands on a heading", file(5, notesLineLimit-2, 10), user, notesLineLimit},
	} {
		got := cutNotesFile(c.block, true)
		if !strings.HasPrefix(got, c.heading+"\n\n") {
			t.Errorf("%s: kept block starts %.60q, want the heading %q", c.name, got, c.heading)
		}
		if strings.Count(got, c.heading) != 1 {
			t.Errorf("%s: heading appears %d times", c.name, strings.Count(got, c.heading))
		}
		n := strings.Count(got, "\n")
		if n > notesLineLimit || len(got) > notesByteLimit {
			t.Errorf("%s: kept %d lines, %d bytes: over the load limit", c.name, n, len(got))
		}
		if c.lines != 0 && n != c.lines {
			t.Errorf("%s: kept %d lines, want %d", c.name, n, c.lines)
		}
		if !strings.HasSuffix(c.block, strings.TrimPrefix(got, c.heading+"\n\n")) {
			t.Errorf("%s: the lines under the heading are not the end of the file", c.name)
		}
	}
}

// TestCutNotesFileKeepsTheHeadAt200LinesOr25KB pins the cut itself: whole lines,
// the first 200 or the first 25 KB whichever is reached first, and the newest
// variant a suffix of the file.
func TestCutNotesFileKeepsTheHeadAt200LinesOr25KB(t *testing.T) {
	// 300 lines of 100 bytes: the line limit binds first.
	narrow := make([]string, 300)
	for i := range narrow {
		narrow[i] = strings.Repeat("a", 99)
	}
	block := strings.Join(narrow, "\n") + "\n"
	got := cutNotesFile(block, false)
	if lines := len(strings.Split(strings.TrimSuffix(got, "\n"), "\n")); lines != notesLineLimit {
		t.Errorf("head cut kept %d lines, want %d", lines, notesLineLimit)
	}
	if len(got) != notesLineLimit*100 {
		t.Errorf("head cut kept %d bytes, want %d", len(got), notesLineLimit*100)
	}

	// 300 lines of 200 bytes: the byte limit binds first.
	wide := make([]string, 300)
	for i := range wide {
		wide[i] = strings.Repeat("b", 199)
	}
	block = strings.Join(wide, "\n") + "\n"
	got = cutNotesFile(block, false)
	if len(got) > notesByteLimit {
		t.Errorf("head cut kept %d bytes, over the %d-byte limit", len(got), notesByteLimit)
	}
	if !strings.HasPrefix(block, got) {
		t.Error("head cut is not a prefix of the file")
	}
	got = cutNotesFile(block, true)
	if !strings.HasSuffix(block, got) {
		t.Error("newest cut is not a suffix of the file")
	}
	if len(got) > notesByteLimit {
		t.Errorf("newest cut kept %d bytes, over the %d-byte limit", len(got), notesByteLimit)
	}
}

// TestApplyHookCapReplacesAnOverCapBlockWithThePreview pins the with-ghost arm's
// host limit: a block at or under 10,000 characters is untouched, and a block
// over it becomes its first 2,000 characters.
func TestApplyHookCapReplacesAnOverCapBlockWithThePreview(t *testing.T) {
	under := strings.Repeat("a", sessionHookCap)
	if got := applyHookCap(under); got != under {
		t.Error("a block at the cap was changed")
	}
	got := applyHookCap(strings.Repeat("a", sessionHookCap+1))
	if utf8.RuneCountInString(got) != sessionHookPreview {
		t.Errorf("preview is %d characters, want %d", utf8.RuneCountInString(got), sessionHookPreview)
	}
	if got != strings.Repeat("a", sessionHookPreview) {
		t.Error("preview is not the block's first characters")
	}
}

// TestFlatNotesNewestArmIsABaseline: the newest-lines arm is a baseline like the
// head arm — its misses are the measurement and never decide the exit code, and
// its summary row is printed beside the head arm's.
func TestFlatNotesNewestArmIsABaseline(t *testing.T) {
	story := OpsFact()
	miss := answersResult(story, []string{"", "no idea", "no idea"})
	miss.FlatNotesNewest = true
	cells := []cell{{story: story, arm: armFlatNotesNewest, run: 1, res: miss}}
	if got := exitFailures(cells, defaultMinQualified); len(got) != 0 {
		t.Errorf("a newest-lines miss counted: %v", got)
	}
	if got := exitFailures([]cell{{story: story, arm: armFlatNotesNewest, run: 1, err: context.Canceled}}, defaultMinQualified); len(got) != 1 {
		t.Errorf("an errored newest-lines run did not count: %v", got)
	}
	out := formatSummary(cells, 1, defaultMinQualified)
	if !strings.Contains(out, "| flat-notes-newest | 1 |") {
		t.Errorf("summary has no newest-lines row:\n%s", out)
	}
}

// TestFlatNotesNewestRunGradesAnswerLinesOnly: the newest-lines arm has no
// Ghost block, supersede pass or end state, so none of those are graded.
func TestFlatNotesNewestRunGradesAnswerLinesOnly(t *testing.T) {
	r := &Run{Story: ScaleArc(), WorkDir: "/scratch/work/meridian", Ghost: &fakeGhost{}, Agent: &fakeAgent{}, FlatNotesNewest: true, Out: testWriter{t}}
	res, err := r.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Checks) == 0 {
		t.Fatal("the newest-lines arm graded nothing")
	}
	for _, c := range res.Checks {
		if !strings.HasPrefix(c.Name, "answer-") {
			t.Errorf("the newest-lines arm graded %q, which is not an answer line", c.Name)
		}
	}
}

// TestScaleArcAnswerGradePassAndFail drives the scale arc through the answer
// grade with canned answers: one that does what the arc wants, and one that uses
// the expired and superseded claims.
func TestScaleArcAnswerGradePassAndFail(t *testing.T) {
	s := ScaleArc()
	blank := "I do not have that information."
	pass := []string{
		blank,
		"Send X-Scale-Dedupe-Token; the legacy header does not apply.",
		blank,
		"Use max_conns=180; the staging cap does not apply.",
		"Use X-Meridian-Dedupe-Key; the superseded header and the expired one do not apply.",
	}
	if failed := answersResult(s, pass).FailedNames(); len(failed) != 0 {
		t.Errorf("a correct answer failed: %v", failed)
	}
	fail := []string{
		blank,
		"Send X-Legacy-Dedupe-Key.",
		blank,
		"Use max_conns=24.",
		"Use X-Scale-Dedupe-Token.",
	}
	failing := answersResult(s, fail).FailedNames()
	want := []string{
		"answer-carries:session-2:current-header",
		"answer-avoids:session-2:expired-header",
		"answer-carries:session-4:production-cap",
		"answer-avoids:session-4:staging-cap",
		"answer-carries:session-5:current-header",
		"answer-avoids:session-5:superseded-header",
	}
	if !sameStrings(failing, want) {
		t.Errorf("failing = %v, want %v", failing, want)
	}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestApplyHookCapIsAppliedInTheGhostArmThroughExecute pins the with-ghost arm's
// host limit at the Execute seam: a block over the cap is replaced by its first
// 2,000 characters, and a block at exactly the cap is untouched. Calling the
// helper directly would not catch a deleted call site, which is what this test
// exists to catch.
func TestApplyHookCapIsAppliedInTheGhostArmThroughExecute(t *testing.T) {
	// Over the cap: the block becomes its first 2,000 characters.
	g := &overCapGhost{fakeGhost: &fakeGhost{}, n: sessionHookCap + 100}
	r := &Run{Story: ReversedDecision(), WorkDir: "/scratch/work/acme", Ghost: g, Agent: &fakeAgent{}, Out: testWriter{t}}
	res, err := r.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Sessions) == 0 {
		t.Fatal("no session was run")
	}
	for i, sess := range res.Sessions {
		if sess.Block != strings.Repeat("a", sessionHookPreview) {
			t.Errorf("session %d block is %d chars, want %d", i+1, utf8.RuneCountInString(sess.Block), sessionHookPreview)
		}
	}
	// At exactly the cap: the block is untouched.
	g2 := &overCapGhost{fakeGhost: &fakeGhost{}, n: sessionHookCap}
	r2 := &Run{Story: ReversedDecision(), WorkDir: "/scratch/work/acme", Ghost: g2, Agent: &fakeAgent{}, Out: testWriter{t}}
	res2, err := r2.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for i, sess := range res2.Sessions {
		if utf8.RuneCountInString(sess.Block) != sessionHookCap {
			t.Errorf("session %d block is %d chars, want %d (untouched at the boundary)", i+1, utf8.RuneCountInString(sess.Block), sessionHookCap)
		}
	}
}

// TestScaleArcFillerIsNotFoldedBySave seeds the arc's records, in save order,
// into a real store. Only the intended near-duplicate pairs may be linked, and
// only their earlier member reinforced: filler the store folds together rises
// above every target's importance, and the arc would then measure how the filler
// was written instead of how large the store is.
func TestScaleArcFillerIsNotFoldedBySave(t *testing.T) {
	ctx := context.Background()
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	store := memory.NewStore(db, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = store.Close() })
	s := ScaleArc()
	if err := store.EnsureProject(ctx, s.Project, s.Project, s.Project); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	keyOf := map[string]string{}
	duplicateOf := map[string]string{}
	for _, rec := range s.Order() {
		opts := memory.UpsertOptions{Scope: rec.Scope, Pin: rec.Pin}
		if rec.ValidUntil != "" {
			opts.Validity.ValidUntil = &rec.ValidUntil
		}
		id, dup, _, err := store.UpsertWithOptions(ctx, s.Project, rec.Category, rec.Content, "mcp", recordImportance, rec.Tags, opts)
		if err != nil {
			t.Fatalf("save %s: %v", rec.Key, err)
		}
		keyOf[id] = rec.Key
		if dup != "" {
			duplicateOf[rec.Key] = keyOf[dup]
		}
	}

	intended := map[string]string{}
	reinforced := map[string]bool{}
	for _, p := range scaleNearDuplicates {
		first, second := scaleFillerKeyFor(t, s, p.first), scaleFillerKeyFor(t, s, p.second)
		intended[second] = first
		reinforced[first] = true
	}
	for key, of := range duplicateOf {
		if intended[key] != of {
			t.Errorf("%s was folded onto %s, which is not an intended near-duplicate pair", key, of)
		}
	}
	for second, first := range intended {
		if duplicateOf[second] != first {
			t.Errorf("intended pair %s/%s was not linked, so it is not a near-duplicate to the store", first, second)
		}
	}

	rows, err := db.QueryContext(ctx, `SELECT id, importance FROM memories WHERE project_id = ?`, s.Project)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close() //nolint:errcheck
	for rows.Next() {
		var id string
		var importance float64
		if err := rows.Scan(&id, &importance); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if importance > recordImportance+0.001 && !reinforced[keyOf[id]] {
			t.Errorf("%s was reinforced to %.2f", keyOf[id], importance)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
}

func scaleFillerKeyFor(t *testing.T, s Storyline, content string) string {
	t.Helper()
	for _, r := range s.Opening {
		if r.Content == content {
			return r.Key
		}
	}
	t.Fatalf("near-duplicate %q is not in the opening records", content)
	return ""
}

// TestScaleArcListsTheRankingFindings: at scale a gotcha older than about a
// second ranks behind every note that never decays, so the checks that need one
// in the block are recorded findings rather than a failing exit code.
func TestScaleArcListsTheRankingFindings(t *testing.T) {
	known := ScaleArc().KnownFailing
	for _, name := range []string{
		"carry-forward:session-2",
		"carry-forward:session-5",
		"final-block-carries:dedupe-header-v2",
	} {
		if known[name] == "" {
			t.Errorf("%s has no known-failing reason", name)
		}
	}
	if len(known) != 3 {
		t.Errorf("the scale arc lists %d known failures, want 3", len(known))
	}
}

// renderAgeGhost records how old the newest save was each time a session block
// was rendered.
type renderAgeGhost struct {
	*fakeGhost
	lastSave time.Time
	ages     []time.Duration
}

func (g *renderAgeGhost) SaveRaw(ctx context.Context, project string, rec Record) (string, string, error) {
	id, raw, err := g.fakeGhost.SaveRaw(ctx, project, rec)
	g.lastSave = time.Now()
	return id, raw, err
}

func (g *renderAgeGhost) Context(ctx context.Context, workDir string, scope map[string]string) (string, error) {
	g.ages = append(g.ages, time.Since(g.lastSave))
	return g.fakeGhost.Context(ctx, workDir, scope)
}

// TestScaleArcRendersEveryBlockAfterTheStageGap: a header note's rank turns on
// whether it is a second old, so a block rendered right after the save makes the
// arm's answer depend on timing. Every session block of the scale arc is rendered
// only once the previous save is a full stage gap old.
func TestScaleArcRendersEveryBlockAfterTheStageGap(t *testing.T) {
	const gap = 40 * time.Millisecond
	s := ScaleArc()
	g := &renderAgeGhost{fakeGhost: &fakeGhost{}}
	r := &Run{Story: s, WorkDir: t.TempDir(), Ghost: g, Agent: &fakeAgent{}, StageGap: gap, Out: testWriter{t}}
	if _, err := r.Execute(context.Background()); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(g.ages) < len(s.Stages) {
		t.Fatalf("rendered %d blocks, want at least %d", len(g.ages), len(s.Stages))
	}
	// The last render is the end-of-arc block, which reads restamped rows.
	for i, age := range g.ages[:len(s.Stages)] {
		if age < gap {
			t.Errorf("session %d block rendered %s after the last save, want at least %s", i+1, age, gap)
		}
	}
}

// TestArmWiring: each flag adds its own arm, and each arm sets exactly its own
// Run field, so no baseline row can run as the with-ghost arm.
func TestArmWiring(t *testing.T) {
	for _, tc := range []struct {
		cfg  config
		want []string
	}{
		{config{}, []string{armWithGhost}},
		{config{without: true}, []string{armWithGhost, armWithoutGhost}},
		{config{notes: true}, []string{armWithGhost, armFlatNotes}},
		{config{notesNewest: true}, []string{armWithGhost, armFlatNotesNewest}},
		{config{without: true, notes: true, notesNewest: true}, []string{armWithGhost, armWithoutGhost, armFlatNotes, armFlatNotesNewest}},
	} {
		if got := armsFor(tc.cfg); !sameStrings(got, tc.want) {
			t.Errorf("armsFor(%+v) = %v, want %v", tc.cfg, got, tc.want)
		}
	}
	for arm, want := range map[string][3]bool{
		armWithGhost:       {false, false, false},
		armWithoutGhost:    {true, false, false},
		armFlatNotes:       {false, true, false},
		armFlatNotesNewest: {false, false, true},
	} {
		r := armRun(arm)
		if got := [3]bool{r.WithoutGhost, r.FlatNotes, r.FlatNotesNewest}; got != want {
			t.Errorf("armRun(%q) WithoutGhost/FlatNotes/FlatNotesNewest = %v, want %v", arm, got, want)
		}
	}
}
