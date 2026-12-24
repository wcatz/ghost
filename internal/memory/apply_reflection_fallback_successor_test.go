package memory

import (
	"context"
	"fmt"
	"testing"
)

// A candidate whose global promotion fails is written back into its project as
// the consolidation successor of the rows it replaces, by the same rule the
// project replace follows: carried evidence, inherited claims and tier, the
// folded scope, and delete history naming the successor.
func TestAFailedPromotionReturnsASuccessorThatInherits(t *testing.T) {
	triggers := []struct {
		name string
		sql  string
	}{
		{
			name: "global insert of the merged content aborts",
			sql: fmt.Sprintf(`
				CREATE TRIGGER fail_global_merge BEFORE INSERT ON memories
				WHEN NEW.project_id = '_global' AND NEW.content = '%s'
				BEGIN SELECT RAISE(ABORT, 'injected global merge failure'); END
			`, issueMergeText),
		},
		{
			name: "global project insert aborts",
			sql: `
				CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
				WHEN NEW.id = '_global'
				BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
			`,
		},
	}
	for _, tc := range triggers {
		t.Run(tc.name, func(t *testing.T) {
			f := newIssueFixture(t)
			ctx := context.Background()
			const scopeJSON = `{"environment":"production"}`
			for _, id := range []string{f.comp, f.save} {
				if _, err := f.s.db.Exec(`
					UPDATE memories
					SET scope = ?, confidence = 0.8, retention = ?, expires_at = datetime('now', '+7 days')
					WHERE id = ?`, scopeJSON, RetentionSession, id); err != nil {
					t.Fatalf("stamp source %s: %v", id, err)
				}
			}
			if _, err := f.s.db.Exec(tc.sql); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}

			_, promoted, kept, _, _, _, _, err := f.s.ApplyReflection(ctx, testProject,
				[]Memory{f.unrelatedProjectMm}, []Memory{f.candidate}, "", true, nil)
			if err != nil {
				t.Fatalf("ApplyReflection: %v", err)
			}
			if promoted != 0 || len(kept) != 1 {
				t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(kept))
			}
			row := readPromotedRow(t, f.s, issueMergeText)
			if row.project != testProject {
				t.Errorf("successor project = %q, want %q", row.project, testProject)
			}
			if row.retention != RetentionSession {
				t.Errorf("successor retention = %q, want %q", row.retention, RetentionSession)
			}
			if !sourceRefNamesDecision(row.sourceRef.String, f.decisionID) {
				t.Errorf("successor source_ref = %q, want decision %s", row.sourceRef.String, f.decisionID)
			}
			if row.validFrom.String != "2026-01-01 00:00:00" {
				t.Errorf("successor valid_from = %q, want the source's window", row.validFrom.String)
			}
			if row.verifiedAt.String != "2026-02-01 00:00:00" {
				t.Errorf("successor verified_at = %q, want the source's verification", row.verifiedAt.String)
			}
			counts := carriedCounts(t, f.s, row.id)
			if counts[f.comp] != 3 || counts[f.save] != 2 {
				t.Errorf("carried evidence = %v, want 3 from %s and 2 from %s", counts, f.comp, f.save)
			}
			got := getOne(t, f.s, row.id)
			if got.Scope["environment"] != "production" {
				t.Errorf("successor scope = %v, want the source scope", got.Scope)
			}
			if got.Confidence == nil || *got.Confidence != 0.8 {
				t.Errorf("successor confidence = %v, want the source confidence 0.8", got.Confidence)
			}
			for _, src := range []string{f.comp, f.save} {
				if rowExists(t, f.s, src) {
					t.Errorf("source %s survived the replace", src)
				}
				if hist := successorsOf(t, f.s, src); len(hist) != 1 || hist[0] != row.id {
					t.Errorf("delete history of %s names %v, want %s", src, hist, row.id)
				}
			}
			report := f.supersede(t)
			if len(report.Retired) != 1 || report.Retired[0] != row.id {
				t.Errorf("supersede report = %+v, want the successor %s retired", report, row.id)
			}
		})
	}
}

// A global-only apply runs no project replace, so a promotion it cannot make
// writes the candidate back without consuming the rows it names.
func TestGlobalOnlyFailedPromotionConsumesNothing(t *testing.T) {
	f := newIssueFixture(t)
	ctx := context.Background()
	if _, err := f.s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	_, promoted, kept, _, _, deleted, _, err := f.s.ApplyReflection(ctx, testProject,
		nil, []Memory{f.candidate}, "", true, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(kept) != 1 || deleted != 0 {
		t.Fatalf("promoted=%d kept=%d deleted=%d, want 0/1/0", promoted, len(kept), deleted)
	}
	for _, src := range []string{f.comp, f.save} {
		if !rowExists(t, f.s, src) {
			t.Errorf("global-only fallback consumed %s", src)
		}
		if hist := successorsOf(t, f.s, src); len(hist) != 0 {
			t.Errorf("global-only fallback wrote delete history for %s: %v", src, hist)
		}
	}
	row := readPromotedRow(t, f.s, issueMergeText)
	if row.id == f.comp || row.id == f.save {
		t.Errorf("fallback successor reused a source id %s", row.id)
	}
}

// A returned candidate whose text matches one of its sources reuses that row
// rather than inserting a second row with the same id-bearing history.
func TestAFailedPromotionFallbackReusesASourceRow(t *testing.T) {
	f := newIssueFixture(t)
	ctx := context.Background()
	const scopeJSON = `{"environment":"production"}`
	for _, id := range []string{f.comp, f.save} {
		if _, err := f.s.db.Exec(`
			UPDATE memories
			SET scope = ?, retention = ?, expires_at = datetime('now', '+7 days')
			WHERE id = ?`, scopeJSON, RetentionSession, id); err != nil {
			t.Fatalf("stamp source %s: %v", id, err)
		}
	}
	if _, err := f.s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	candidate := f.candidate
	candidate.Content = f.compText

	_, promoted, kept, _, _, _, _, err := f.s.ApplyReflection(ctx, testProject,
		[]Memory{f.unrelatedProjectMm}, []Memory{candidate}, "", true, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(kept) != 1 {
		t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(kept))
	}
	if !rowExists(t, f.s, f.comp) {
		t.Fatalf("source row %s was not reused as the successor", f.comp)
	}
	if got := getOne(t, f.s, f.comp); got.Content != f.compText {
		t.Fatalf("reused row content = %q, want %q", got.Content, f.compText)
	}
	if rowExists(t, f.s, f.save) {
		t.Errorf("the other source %s survived the merge", f.save)
	}
	counts := carriedCounts(t, f.s, f.comp)
	if counts[f.comp] != 0 || counts[f.save] != 2 {
		t.Errorf("carried evidence = %v, want nothing carried from %s and 2 from %s", counts, f.comp, f.save)
	}
	if ownEvidence(t, f.s, f.comp) != 3 {
		t.Errorf("own evidence of %s = %d, want its 3 unchanged", f.comp, ownEvidence(t, f.s, f.comp))
	}
	if hist := successorsOf(t, f.s, f.save); len(hist) != 1 || hist[0] != f.comp {
		t.Errorf("delete history of %s names %v, want %s", f.save, hist, f.comp)
	}
	if hist := successorsOf(t, f.s, f.comp); len(hist) != 0 {
		t.Errorf("delete history of reused row %s = %v, want none", f.comp, hist)
	}
}

// A returned candidate whose text matches a row another emission already took
// does not steal that row or its successor link from the earlier emission.
func TestAFailedPromotionFallbackSkipsARowAnotherEmissionConsumed(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const takenText = "the stored row another emission already consumed"
	taken, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: takenText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "an independent source for the returned merge", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	padEvidence(t, s, taken, 2)
	padEvidence(t, s, other, 2)
	if _, err := s.db.Exec(fmt.Sprintf(`
		CREATE TRIGGER fail_global_taken BEFORE INSERT ON memories
		WHEN NEW.project_id = '_global' AND NEW.content = '%s'
		BEGIN SELECT RAISE(ABORT, 'injected global merge failure'); END
	`, takenText)); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	emission := reflectionMemory("fact", "the project emission that consumed the stored row")
	emission.ReplacesIDs = []string{taken}
	returned := reflectionMemory("fact", takenText)
	returned.ReplacesIDs = []string{other}

	_, promoted, kept, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{emission}, []Memory{returned}, "", true, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(kept) != 1 {
		t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(kept))
	}
	emissionRow := onlyMemoryWithContent(t, s, emission.Content)
	if emissionRow == taken {
		t.Fatalf("the earlier emission reused the taken row instead of inserting %q", emission.Content)
	}
	successor := readPromotedRow(t, s, takenText)
	if successor.id == taken || successor.id == emissionRow {
		t.Errorf("returned row id = %s, want a fresh row beside %s and the earlier emission %s", successor.id, taken, emissionRow)
	}
	if rowExists(t, s, taken) {
		t.Errorf("the taken row %s survived", taken)
	}
	if hist := successorsOf(t, s, taken); len(hist) != 1 || hist[0] != emissionRow {
		t.Errorf("delete history of %s names %v, want the earlier emission %s", taken, hist, emissionRow)
	}
	if hist := successorsOf(t, s, other); len(hist) != 1 || hist[0] != successor.id {
		t.Errorf("delete history of %s names %v, want the returned row %s", other, hist, successor.id)
	}
	if counts := carriedCounts(t, s, successor.id); counts[other] != 2 || counts[taken] != 0 {
		t.Errorf("carried evidence = %v, want only %s from %s", counts, other, other)
	}
}

// A fallback whose inherited scope disagrees with a stored row holding the same
// text leaves that stored row live and untouched, as the project emission path
// refuses to reuse it.
func TestAFailedPromotionFallbackDoesNotRescopeAStoredRow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const sharedText = "a row whose stored scope disagrees with the inherited one"
	stored, _, _, err := s.UpsertWithOptions(ctx, testProject, "fact", sharedText, "mcp", 0.5, nil, UpsertOptions{
		Scope: map[string]string{"environment": "staging"},
	})
	if err != nil {
		t.Fatal(err)
	}
	source, _, _, err := s.UpsertWithOptions(ctx, testProject, "fact", "a source with the inherited production scope", "mcp", 0.5, nil, UpsertOptions{
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	returned := reflectionMemory("fact", sharedText)
	returned.ReplacesIDs = []string{source}

	_, _, kept, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
		[]Memory{returned}, "", true, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if len(kept) != 1 {
		t.Fatalf("kept = %d, want 1", len(kept))
	}
	if !rowExists(t, s, stored) {
		t.Fatalf("stored row %s was deleted by the fallback", stored)
	}
	gotStored := getOne(t, s, stored)
	if gotStored.Scope["environment"] != "staging" {
		t.Errorf("stored row scope = %v, want its staging scope untouched", gotStored.Scope)
	}
	var successorID string
	if err := s.db.QueryRow(`SELECT id FROM memories WHERE project_id = ? AND content = ? AND id != ?`,
		testProject, sharedText, stored).Scan(&successorID); err != nil {
		t.Fatalf("find the returned successor beside %s: %v", stored, err)
	}
	gotSuccessor := getOne(t, s, successorID)
	if gotSuccessor.Scope["environment"] != "production" {
		t.Errorf("successor scope = %v, want the inherited production scope", gotSuccessor.Scope)
	}
	if hist := successorsOf(t, s, source); len(hist) != 1 || hist[0] != successorID {
		t.Errorf("delete history of %s names %v, want %s", source, hist, successorID)
	}
}
