package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestParsePruneArgsIsDryRunByDefault: the default is the whole safety argument of
// this command. It deletes, so the shape that runs without an explicit --apply
// has to be the one that reports.
func TestParsePruneArgsIsDryRunByDefault(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"--project", "ghost"}, {"--grace", "48h"}, {"--grace=30m", "--project=ghost"}} {
		opts, err := parsePruneArgs(args)
		if err != nil {
			t.Fatalf("parsePruneArgs(%v): %v", args, err)
		}
		if opts.Apply {
			t.Errorf("parsePruneArgs(%v) = apply, want the dry run: nothing deletes without --apply", args)
		}
	}
}

// TestParsePruneArgsReadsTheFlags: the three flags, in both spellings, and the
// grace's two states — asked for and not asked for — which are different requests
// (prune anything expired vs. wait a week) and not the same zero.
func TestParsePruneArgsReadsTheFlags(t *testing.T) {
	opts, err := parsePruneArgs([]string{"--apply", "--grace", "48h", "--project", "ghost"})
	if err != nil {
		t.Fatalf("parsePruneArgs: %v", err)
	}
	if !opts.Apply || opts.Grace != 48*time.Hour || opts.Project != "ghost" {
		t.Errorf("parsed %+v, want apply + 48h + ghost", opts)
	}

	// A zero grace is REFUSED rather than folded into the default. The store
	// resolves 0 to the documented week, so honouring an explicit zero would
	// silently run a different command than the one that was asked for — and the
	// report would carry the default's number, so the substitution would be
	// invisible in the output too.
	if _, err := parsePruneArgs([]string{"--grace=0s"}); err == nil {
		t.Error("--grace=0s was accepted, and will be answered with the default week")
	} else if !strings.Contains(err.Error(), "1s") || !strings.Contains(err.Error(), "168h0m0s") {
		t.Errorf("the zero-grace refusal does not name the shortest accepted grace and the default: %v", err)
	}

	// A bare --grace with no value is a mistake, and the message says what a value
	// looks like rather than reporting a parse error about "".
	if _, err := parsePruneArgs([]string{"--grace"}); err == nil {
		t.Error("--grace with no value was accepted")
	} else if !strings.Contains(err.Error(), "duration") {
		t.Errorf("--grace with no value says %q, want it to name the unit", err)
	}
	if _, err := parsePruneArgs([]string{"--grace", "7d"}); err == nil {
		t.Error("--grace 7d was accepted; \"d\" is not a Go duration unit")
	}
	if _, err := parsePruneArgs([]string{"--grace", "-1h"}); err == nil {
		t.Error("a negative grace was accepted")
	}
	if _, err := parsePruneArgs([]string{"--project", "ghost", "--project", "other"}); err == nil {
		t.Error("--project twice was accepted; the second scope would silently win")
	}
}

// TestParsePruneArgsRefusesWhatItDoesNotUnderstand: a mistyped flag has to be an
// error. An ignored --aply would report a deletion that did not happen, and an
// ignored positional would silently drop the scope the operator asked for.
func TestParsePruneArgsRefusesWhatItDoesNotUnderstand(t *testing.T) {
	for _, args := range [][]string{
		{"--aply"},
		{"--dry-run"},
		{"ghost"},
		{"--project"},
		{"-h"},
	} {
		if opts, err := parsePruneArgs(args); err == nil {
			t.Errorf("parsePruneArgs(%v) was accepted as %+v", args, opts)
		}
	}
}

// TestRenderApplyFailureShowsWhatActuallyLanded: PruneSessionMemories returns
// its report alongside the error so a half-finished prune is visible, and the
// handler must print the batches that committed before it exits non-zero — a
// failure that removed rows in two batches and then hit a busy database would
// otherwise tell the operator nothing but the error, leaving the destruction
// visible only as tombstones nobody knew to look for. The report is filtered to
// the rows that LANDED: the candidate list is the full selection, and the
// headline counts candidates, so printing the raw report would headline a
// removal count no one actually performed.
func TestRenderApplyFailureShowsWhatActuallyLanded(t *testing.T) {
	report := memory.PruneReport{
		Applied: true,
		Grace:   168 * time.Hour,
		Candidates: []memory.PruneCandidate{
			{ID: "row-1", ProjectID: "p", Category: "fact", Content: "the first batch", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
			{ID: "row-2", ProjectID: "p", Category: "fact", Content: "the second batch", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
			{ID: "row-3", ProjectID: "p", Category: "fact", Content: "the batch that never committed", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
		},
		Removed:    2,
		RemovedIDs: []string{"row-1", "row-2"},
	}
	var out bytes.Buffer
	if err := renderApplyFailure(&out, report, "ghost"); err != nil {
		t.Fatalf("renderApplyFailure: %v", err)
	}
	for _, want := range []string{"2 session memories removed", "row-1", "row-2", "the first batch"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the failed apply does not report %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "row-3") || strings.Contains(out.String(), "the batch that never committed") {
		t.Errorf("the failed apply names a row the failed batch never removed:\n%s", out.String())
	}
	if strings.Contains(out.String(), "3 session memories") {
		t.Errorf("the failed apply headlines the candidate count, not the rows that landed:\n%s", out.String())
	}

	// Nothing landed: the failure changed nothing in the store, and the error
	// line already says the run failed — an empty render keeps that path clean.
	out.Reset()
	if err := renderApplyFailure(&out, memory.PruneReport{Applied: true}, "ghost"); err != nil {
		t.Fatalf("renderApplyFailure(empty): %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("a failed apply that landed nothing printed: %q", out.String())
	}
}

// TestPrintPruneReportsOnlyWhatItRemoved: on an apply the candidate list is what
// the PREVIEW selected, while every batch is re-derived from the same predicate
// under the write lock — so a row a concurrent save pinned, re-tiered or re-saved
// between the preview and its own batch is correctly spared, and it is still in
// that list. Headlining len(Candidates) on the success path therefore counted
// rows the run never removed: measured 3050 in the headline against 3049 removed,
// with the spared row still live in the store. The applied report counts and
// lists RemovedIDs, and the rest are named as spared rather than dropped
// silently — a row the operator asked about has to be accounted for either way.
//
// This is the same filter renderApplyFailure applies, one path earlier: without
// RemovedIDs the renderer cannot tell a removal from a prediction, so the split
// is the renderer's own and both call sites inherit it.
func TestPrintPruneReportsOnlyWhatItRemoved(t *testing.T) {
	candidates := []memory.PruneCandidate{
		{ID: "row-1", ProjectID: "p", Category: "fact", Content: "the row the run removed", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
		{ID: "row-2", ProjectID: "p", Category: "fact", Content: "the row a concurrent save pinned", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
	}
	var out bytes.Buffer
	if err := printPrune(&out, pruneView{
		Applied: true, Candidates: candidates, Removed: 1, RemovedIDs: []string{"row-1"}, Grace: 168 * time.Hour,
	}); err != nil {
		t.Fatalf("printPrune: %v", err)
	}
	report := out.String()
	for _, want := range []string{"1 session memory removed", "row-1", "the row the run removed"} {
		if !strings.Contains(report, want) {
			t.Errorf("the applied report does not say %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "2 session memories") || strings.Contains(report, "removed 2 memories") {
		t.Errorf("the applied report headlines or closes with the candidate count, not the rows it removed:\n%s", report)
	}
	// The spared row is named, with the reason it was spared, and it sits BELOW the
	// removed listing: an operator reading top to bottom has to be able to tell
	// which rows are gone from the ones that are still there.
	spared := strings.Index(report, "spared:")
	if spared < 0 {
		t.Errorf("the applied report does not name the row it spared:\n%s", report)
	} else {
		if !strings.Contains(report[spared:], "spared: 1 row") {
			t.Errorf("the spared line does not count what it spared:\n%s", report)
		}
		if strings.Contains(report[:spared], "the row a concurrent save pinned") {
			t.Errorf("the spared row is listed among the removals:\n%s", report)
		}
		if !strings.Contains(report[spared:], "row-2") {
			t.Errorf("the spared row is not named under the spared line:\n%s", report)
		}
	}

	// Every selected row spared: the headline says nothing was removed, and the
	// closing line must NOT claim there was nothing to remove — this run did
	// select a row, and it stopped matching while the run was walking the batches.
	out.Reset()
	if err := printPrune(&out, pruneView{
		Applied: true, Candidates: candidates[:1], Grace: 168 * time.Hour,
	}); err != nil {
		t.Fatalf("printPrune(all spared): %v", err)
	}
	if !strings.Contains(out.String(), "0 session memories removed") || !strings.Contains(out.String(), "spared: 1 row") {
		t.Errorf("a run where the only candidate was spared does not say so:\n%s", out.String())
	}
	if strings.Contains(out.String(), "no expired session memories") {
		t.Errorf("a run that selected a row and spared it claims nothing was ever prunable:\n%s", out.String())
	}
}

// TestPrintPruneListsEveryRemovedRowEvenWhenItWasNotAScannedCandidate: an apply
// reports what its batches actually removed. A row that became eligible after
// the preview scan, such as an expired session row a concurrent write unpinned
// between batches, is in RemovedIDs and was never in Candidates. Headlining the
// filtered candidate list omitted that row from the count and listing while the
// closing line reported the full Removed count, so one report gave two answers.
// The applied report is counted and listed from RemovedIDs.
func TestPrintPruneListsEveryRemovedRowEvenWhenItWasNotAScannedCandidate(t *testing.T) {
	candidates := []memory.PruneCandidate{
		{ID: "row-1", ProjectID: "p", Category: "fact", Content: "the scanned row", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
	}
	var out bytes.Buffer
	if err := printPrune(&out, pruneView{
		Applied:    true,
		Grace:      168 * time.Hour,
		Candidates: candidates,
		Removed:    2,
		RemovedIDs: []string{"row-1", "row-9"},
	}); err != nil {
		t.Fatalf("printPrune: %v", err)
	}
	report := out.String()
	for _, want := range []string{"2 session memories removed", "row-1", "the scanned row", "row-9", "removed 2 memories"} {
		if !strings.Contains(report, want) {
			t.Errorf("the applied report does not say %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "1 session memory removed") {
		t.Errorf("the applied report counts the scanned candidates rather than the removed rows:\n%s", report)
	}
	if strings.Contains(report, "spared:") {
		t.Errorf("the applied report names a spared row when every candidate was removed:\n%s", report)
	}
}

// TestRenderApplyFailureListsARemovedRowOutsideTheScannedCandidates: a failure
// after some batches committed reports every row those batches removed,
// including one that entered a later batch after matching the prune, not only
// the rows the optimistic preview scan happened to list.
func TestRenderApplyFailureListsARemovedRowOutsideTheScannedCandidates(t *testing.T) {
	report := memory.PruneReport{
		Applied: true,
		Grace:   168 * time.Hour,
		Candidates: []memory.PruneCandidate{
			{ID: "row-1", ProjectID: "p", Category: "fact", Content: "the landed candidate", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"},
		},
		Removed:    2,
		RemovedIDs: []string{"row-1", "row-9"},
	}
	var out bytes.Buffer
	if err := renderApplyFailure(&out, report, "ghost"); err != nil {
		t.Fatalf("renderApplyFailure: %v", err)
	}
	rendered := out.String()
	for _, want := range []string{"2 session memories removed", "row-1", "the landed candidate", "row-9", "removed 2 memories"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("the failed apply report does not say %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "spared:") {
		t.Errorf("the failed apply report calls a removed row spared:\n%s", rendered)
	}
}

// TestPrintPruneStatesAnAbsentDatabase: a machine that has never run Ghost has
// nothing to prune, and "0 session memories would be removed" there reads as a
// measurement of a store that does not exist.
func TestPrintPruneStatesAnAbsentDatabase(t *testing.T) {
	var out bytes.Buffer
	if err := printPrune(&out, pruneView{NoDatabase: true}); err != nil {
		t.Fatalf("printPrune: %v", err)
	}
	if !strings.Contains(out.String(), "no Ghost database") {
		t.Errorf("the no-database report does not say so:\n%s", out.String())
	}
	if strings.Contains(out.String(), "0 session") {
		t.Errorf("the no-database report counts rows of a store it never opened:\n%s", out.String())
	}
}

// TestPrintPruneNamesTheGraceBasisWithoutClaimingItWasATouch is the renderer half
// of #772. Putting expires_at into prune's activity term made the grace basis and
// the row's last real activity two different values, and a report that projects
// the first under the name "last touched" claims an event that did not happen: the
// expiry is derived FORWARD at save time, so on a row never edited since its save
// the two are the same instant and the line carries one timestamp twice under two
// labels.
//
// Both directions are checked, because the fix is not "print more". When the two
// agree there is nothing for a second label to add, so the line must not repeat
// the stamp; when they differ — a row EDITED after its save, which is what makes
// it eligible now rather than a month ago — the basis has to be there. The case
// that is NOT here is a folded row: a fold refreshes expires_at and leaves
// updated_at alone, so its basis is the expiry and the label is omitted anyway.
// TestPruneReportsTheGraceBasisSeparatelyFromActivity pins that, and it is why
// printPruneRow's condition compares stamp VALUES rather than asking what
// touched the row.
func TestPrintPruneNamesTheGraceBasisWithoutClaimingItWasATouch(t *testing.T) {
	t.Run("agrees with the expiry, so the stamp is not repeated", func(t *testing.T) {
		// A row saved and never touched since: the ordinary shape, and the one the
		// save's own derived expiry makes self-referential.
		const expiry = "2026-09-01 10:00:00"
		c := memory.PruneCandidate{
			ID: "abc123", ProjectID: "p", Category: "fact", Content: "a session note nobody has touched",
			Retention:  memory.RetentionSession,
			ExpiresAt:  expiry,
			ActivityAt: "2026-08-20 09:00:00",
			GraceFrom:  expiry,
		}
		var out bytes.Buffer
		if err := printPruneRow(&out, c, "  "); err != nil {
			t.Fatalf("printPruneRow: %v", err)
		}
		line := strings.SplitN(out.String(), "\n", 2)[0]
		if got := strings.Count(line, expiry); got != 1 {
			t.Errorf("the expiry %s appears %d times in %q, want once: the grace basis IS the expiry here, and repeating it reads as two events",
				expiry, got, line)
		}
		if !strings.Contains(line, "last touched 2026-08-20 09:00:00") {
			t.Errorf("the line does not carry the row's real last-touched stamp: %q", line)
		}
		if strings.Contains(line, "grace from") {
			t.Errorf("the line names a grace basis that adds nothing over the expiry it repeats: %q", line)
		}
	})

	t.Run("differs from the expiry, so the basis is named", func(t *testing.T) {
		// A row EDITED after its save, so updated_at is later than the expiry the
		// save derived. The grace then runs from the edit rather than from the
		// expiry, which is the whole reason the two are separate facts: this row is
		// eligible now because of something that happened, not because a value ran
		// out.
		c := memory.PruneCandidate{
			ID: "def456", ProjectID: "p", Category: "fact", Content: "a session note edited after its save",
			Retention:  memory.RetentionSession,
			ExpiresAt:  "2026-09-01 10:00:00",
			ActivityAt: "2026-09-05 09:00:00",
			GraceFrom:  "2026-09-05 09:00:00",
		}
		var out bytes.Buffer
		if err := printPruneRow(&out, c, "  "); err != nil {
			t.Fatalf("printPruneRow: %v", err)
		}
		line := strings.SplitN(out.String(), "\n", 2)[0]
		if !strings.Contains(line, "grace from 2026-09-05 09:00:00") {
			t.Errorf("the line does not name the instant the grace was measured from: %q", line)
		}
		if strings.Count(line, "2026-09-05 09:00:00") != 2 {
			t.Errorf("the line does not carry both readings — the last write and the grace basis are the same instant HERE, and only one of them is the expiry: %q", line)
		}
	})
}

// TestPruneReportDoesNotPromiseEveryTombstoneSurvivesTheHistoryCap: the applied
// report and the usage text used to say ghost history still reports every
// removed row. memory_history keeps only its newest 20000 rows, so a prune that
// removes more than that evicts its own oldest delete tombstones in the same
// run, and ghost history then reports the no-record/pruned message for them.
// The report must keep the phase=delete wording and name the cap rather than
// promise something the table cannot keep.
func TestPruneReportDoesNotPromiseEveryTombstoneSurvivesTheHistoryCap(t *testing.T) {
	var out bytes.Buffer
	if err := printPrune(&out, pruneView{
		Applied:    true,
		Grace:      168 * time.Hour,
		Candidates: []memory.PruneCandidate{{ID: "row-1", ProjectID: "p", Category: "fact", Content: "an expired session note", Retention: memory.RetentionSession, ExpiresAt: "2026-09-01 10:00:00", ActivityAt: "2026-08-20 09:00:00"}},
		Removed:    1,
		RemovedIDs: []string{"row-1"},
	}); err != nil {
		t.Fatalf("printPrune: %v", err)
	}
	report := out.String()
	if strings.Contains(report, "still reports each one") {
		t.Errorf("the applied report promises every removed row remains in history:\n%s", report)
	}
	for _, want := range []string{"phase=delete", "20000"} {
		if !strings.Contains(report, want) {
			t.Errorf("the applied report does not say %q:\n%s", want, report)
		}
	}
	for _, want := range []string{"20000", "evict"} {
		if !strings.Contains(pruneUsage, want) {
			t.Errorf("pruneUsage does not say %q:\n%s", want, pruneUsage)
		}
	}
	if strings.Contains(pruneUsage, "still reports what was lost") {
		t.Errorf("pruneUsage promises ghost history still reports what was lost:\n%s", pruneUsage)
	}
}
