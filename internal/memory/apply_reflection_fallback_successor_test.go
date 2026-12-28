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

			_, promoted, kept, _, _, _, _, _, err := f.s.ApplyReflection(ctx, testProject,
				[]Memory{f.unrelatedProjectMm}, []Memory{f.candidate}, "", true, nil, nil)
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

	_, promoted, kept, _, _, _, _, _, err := f.s.ApplyReflection(ctx, testProject,
		[]Memory{f.unrelatedProjectMm}, []Memory{candidate}, "", true, nil, nil)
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

	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{emission}, []Memory{returned}, "", true, nil, nil)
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

	_, _, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
		[]Memory{returned}, "", true, nil, nil)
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

// When several stored rows hold the returned candidate's text under different
// scopes, the fallback reuses a scope-compatible one instead of deleting it
// behind a freshly inserted successor.
func TestAFailedPromotionFallbackReusesAScopeCompatibleRow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const sharedText = "a merge text held by rows in two scopes"
	staging, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	production, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET created_at = datetime('now', '-1 day'), scope = ? WHERE id = ?`,
		`{"environment":"staging"}`, staging); err != nil {
		t.Fatalf("stamp the staging row: %v", err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET scope = ? WHERE id = ?`,
		`{"environment":"production"}`, production); err != nil {
		t.Fatalf("set the production row scope: %v", err)
	}
	source, _, _, err := s.UpsertWithOptions(ctx, testProject, "fact", "a source with the inherited production scope", "mcp", 0.5, nil, UpsertOptions{
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatal(err)
	}
	padEvidence(t, s, source, 2)
	if _, err := s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	returned := reflectionMemory("fact", sharedText)
	returned.ReplacesIDs = []string{source}

	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
		[]Memory{returned}, "", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(kept) != 1 {
		t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(kept))
	}
	if !rowExists(t, s, production) {
		t.Fatalf("scope-compatible row %s was deleted instead of reused", production)
	}
	if !rowExists(t, s, staging) {
		t.Fatalf("scope-incompatible row %s was deleted", staging)
	}
	if got := getOne(t, s, staging); got.Scope["environment"] != "staging" {
		t.Errorf("staging row scope = %v, want it untouched", got.Scope)
	}
	if got := getOne(t, s, production); got.Scope["environment"] != "production" {
		t.Errorf("production row scope = %v, want it kept", got.Scope)
	}
	if hist := successorsOf(t, s, source); len(hist) != 1 || hist[0] != production {
		t.Errorf("delete history of %s names %v, want the reused row %s", source, hist, production)
	}
	if counts := carriedCounts(t, s, production); counts[source] != 2 {
		t.Errorf("carried evidence on %s = %v, want 2 from %s", production, counts, source)
	}
	var rowsHolding int
	if err := s.db.QueryRow(`SELECT count(*) FROM memories WHERE project_id = ? AND content = ?`,
		testProject, sharedText).Scan(&rowsHolding); err != nil {
		t.Fatal(err)
	}
	if rowsHolding != 2 {
		t.Errorf("rows holding the merge text = %d, want the two stored rows", rowsHolding)
	}
}

// fallbackTriggers are the two ways a promotion beside a project replace ends
// up written back into the project: the _global project cannot be ensured, or
// the insert of the candidate's text into it fails.
func fallbackTriggers(content string) map[string]string {
	return map[string]string{
		"global project insert aborts": `
			CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
			WHEN NEW.id = '_global'
			BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
		`,
		"global memory insert aborts": fmt.Sprintf(`
			CREATE TRIGGER fail_global_memory BEFORE INSERT ON memories
			WHEN NEW.project_id = '_global' AND NEW.content = '%s'
			BEGIN SELECT RAISE(ABORT, 'injected global memory failure'); END
		`, content),
	}
}

// A returned candidate that restates a row keeps that row's id and evidence,
// whichever of the rows holding its text comes first in storage order.
func TestAFailedPromotionFallbackClaimsTheRestatedRow(t *testing.T) {
	const sharedText = "a merge text held by two rows of one project"
	for name, trigger := range fallbackTriggers(sharedText) {
		for restated, which := range []string{"older row", "newer row"} {
			t.Run(name+"/"+which, func(t *testing.T) {
				s := testStore(t)
				ctx := context.Background()
				var ids [2]string
				for i := range ids {
					id, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.db.Exec(`UPDATE memories SET created_at = datetime('now', ?) WHERE id = ?`,
						fmt.Sprintf("-%d days", 2-i), id); err != nil {
						t.Fatal(err)
					}
					padEvidence(t, s, id, 2)
					ids[i] = id
				}
				if _, err := s.db.Exec(trigger); err != nil {
					t.Fatalf("create failure trigger: %v", err)
				}
				returned := reflectionMemory("fact", sharedText)
				returned.RestatesID = ids[restated]

				_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
					[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
					[]Memory{returned}, "", true, nil, nil)
				if err != nil {
					t.Fatalf("ApplyReflection: %v", err)
				}
				if promoted != 0 || len(kept) != 1 {
					t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(kept))
				}
				if !rowExists(t, s, ids[restated]) {
					t.Fatalf("restated row %s was deleted", ids[restated])
				}
				if n := ownEvidence(t, s, ids[restated]); n != 2 {
					t.Errorf("restated row holds %d records, want its 2", n)
				}
				if other := ids[1-restated]; rowExists(t, s, other) {
					t.Errorf("row %s the candidate does not restate survived", other)
				}
			})
		}
	}
}

// The claim is by id, so a returned candidate whose text differs from the row
// it restates rewrites that row, as a project emission does.
func TestAFailedPromotionFallbackClaimsARestatedRowOfOtherText(t *testing.T) {
	const newText = "the restated wording of a stored fact"
	for name, trigger := range fallbackTriggers(newText) {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			stored, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "the stored wording of a fact", Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}
			padEvidence(t, s, stored, 2)
			if _, err := s.db.Exec(trigger); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}
			returned := reflectionMemory("fact", newText)
			returned.RestatesID = stored

			_, _, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
				[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
				[]Memory{returned}, "", true, nil, nil)
			if err != nil {
				t.Fatalf("ApplyReflection: %v", err)
			}
			if len(kept) != 1 {
				t.Fatalf("kept = %d, want 1", len(kept))
			}
			if !rowExists(t, s, stored) {
				t.Fatalf("restated row %s was deleted", stored)
			}
			if got := getOne(t, s, stored); got.Content != newText {
				t.Errorf("restated row content = %q, want %q", got.Content, newText)
			}
		})
	}
}

// A returned candidate with no sources whose text is already on a row a
// refusal kept writes nothing, as the same project emission would.
func TestAFailedPromotionFallbackDoesNotDuplicateARefusalKeptRow(t *testing.T) {
	const keptText = "a text a scope refusal left on its stored row"
	for name, trigger := range fallbackTriggers(keptText) {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			stored, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: keptText, Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}
			var sources []string
			for _, env := range []string{"staging", "production"} {
				id, _, _, err := s.UpsertWithOptions(ctx, testProject, "fact", "a source scoped to "+env, "mcp", 0.5, nil, UpsertOptions{
					Scope: map[string]string{"environment": env},
				})
				if err != nil {
					t.Fatal(err)
				}
				sources = append(sources, id)
			}
			if _, err := s.db.Exec(trigger); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}
			refused := reflectionMemory("fact", keptText)
			refused.ReplacesIDs = sources

			_, _, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
				[]Memory{refused}, []Memory{reflectionMemory("fact", keptText)}, "", true, nil, nil)
			if err != nil {
				t.Fatalf("ApplyReflection: %v", err)
			}
			if len(kept) != 1 {
				t.Fatalf("kept = %d, want 1", len(kept))
			}
			if got := onlyMemoryWithContent(t, s, keptText); got != stored {
				t.Errorf("row holding the text = %s, want the stored %s", got, stored)
			}
		})
	}
}

// A returned candidate that claims the row it restates still leaves a
// same-text row under another scope live, as one that claims no row does.
func TestAFailedPromotionFallbackKeepsAnotherScopeRowBesideTheRestatedRow(t *testing.T) {
	const sharedText = "a merge text held by rows of two scopes"
	for name, trigger := range fallbackTriggers(sharedText) {
		for _, restate := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/restates=%v", name, restate), func(t *testing.T) {
				s := testStore(t)
				ctx := context.Background()
				seed := func(content, env string) string {
					id, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: content, Source: "mcp", Importance: 0.5})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.db.Exec(`UPDATE memories SET scope = ? WHERE id = ?`,
						fmt.Sprintf(`{"environment":%q}`, env), id); err != nil {
						t.Fatalf("stamp the scope: %v", err)
					}
					return id
				}
				kept := seed(sharedText, "production")
				other := seed(sharedText, "staging")
				source := seed("the source the candidate replaces", "production")
				if _, err := s.db.Exec(trigger); err != nil {
					t.Fatalf("create failure trigger: %v", err)
				}
				returned := reflectionMemory("fact", sharedText)
				returned.ReplacesIDs = []string{source}
				if restate {
					returned.RestatesID = kept
				}

				preserved, _, keptMems, projectDropped, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
					[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
					[]Memory{returned}, "", true, nil, nil)
				if err != nil {
					t.Fatalf("ApplyReflection: %v", err)
				}
				if len(keptMems) != 1 {
					t.Fatalf("kept = %d, want 1", len(keptMems))
				}
				if !rowExists(t, s, kept) {
					t.Errorf("same-scope row %s was deleted", kept)
				}
				if !rowExists(t, s, other) {
					t.Fatalf("other-scope row %s was deleted", other)
				}
				preservedSet := make(map[string]bool, len(preserved))
				for _, id := range preserved {
					preservedSet[id] = true
				}
				if !preservedSet[other] {
					t.Errorf("other-scope row %s not in preserved %v", other, preserved)
				}
				if projectDropped.RefusalKept == 0 {
					t.Errorf("projectDropped.RefusalKept = 0, want > 0 (scope-mismatch row kept must not count as concurrent edit)")
				}
				if got := getOne(t, s, other); got.Scope["environment"] != "staging" {
					t.Errorf("other-scope row scope = %v, want it untouched", got.Scope)
				}
				if rowExists(t, s, source) {
					t.Errorf("replaced source %s survived", source)
				}
			})
		}
	}
}

// A restatement-only fallback (RestatesID set, no ReplacesIDs) inherits scope
// from the restated row. A same-text row under a different scope must be left
// live and untouched, not deleted by the replace.
func TestAFailedPromotionRestatementOnlyFallbackKeepsMismatchedScopeRow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const sharedText = "a restated fact that also exists under another scope"
	restated, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET scope = ? WHERE id = ?`, `{"environment":"staging"}`, restated); err != nil {
		t.Fatalf("stamp the restated row scope: %v", err)
	}
	other, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET scope = ? WHERE id = ?`, `{"environment":"production"}`, other); err != nil {
		t.Fatalf("stamp the other-scope row: %v", err)
	}
	if _, err := s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	returned := reflectionMemory("fact", sharedText)
	returned.RestatesID = restated
	// No ReplacesIDs: restatement-only.

	preserved, promoted, keptMems, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
		[]Memory{returned}, "", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(keptMems) != 1 {
		t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(keptMems))
	}
	if !rowExists(t, s, restated) {
		t.Fatalf("restated row %s was deleted", restated)
	}
	if !rowExists(t, s, other) {
		t.Fatalf("mismatched-scope row %s was deleted; should be left live and untouched", other)
	}
	preservedSet := make(map[string]bool, len(preserved))
	for _, id := range preserved {
		preservedSet[id] = true
	}
	if !preservedSet[other] {
		t.Errorf("mismatched-scope row %s not in preserved %v", other, preserved)
	}
	gotOther := getOne(t, s, other)
	if gotOther.Scope["environment"] != "production" {
		t.Errorf("mismatched-scope row scope = %v, want production untouched", gotOther.Scope)
	}
	gotRestated := getOne(t, s, restated)
	if gotRestated.Scope["environment"] != "staging" {
		t.Errorf("restated row scope = %v, want staging", gotRestated.Scope)
	}
}

// A failed-promotion fallback must prefer a row named as its own source over an
// older same-text row that is not a source, matching the project emission path.
func TestAFailedPromotionFallbackPrefersOwnSourceRow(t *testing.T) {
	const sharedText = "a merge text that already exists in two rows"
	for name, trigger := range fallbackTriggers(sharedText) {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()

			x, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`UPDATE memories SET created_at = datetime('now', '-2 hours'), updated_at = datetime('now', '-2 hours'), valid_until = ? WHERE id = ?`, "2020-01-01", x); err != nil {
				t.Fatalf("age X: %v", err)
			}
			y, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}
			z, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "source z to be merged away", Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}

			if _, err := s.db.Exec(trigger); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}

			returned := reflectionMemory("fact", sharedText)
			returned.ReplacesIDs = []string{y, z}

			_, promoted, keptMems, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
				[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
				[]Memory{returned}, "", true, nil, nil)
			if err != nil {
				t.Fatalf("ApplyReflection: %v", err)
			}
			if promoted != 0 || len(keptMems) != 1 {
				t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(keptMems))
			}
			if !rowExists(t, s, y) {
				t.Fatalf("own-source row Y %s was deleted; want it reused as survivor", y)
			}
			if rowExists(t, s, x) {
				t.Fatalf("non-source row X %s survived; want it deleted like on project path", x)
			}
			gotY := getOne(t, s, y)
			if gotY.ValidUntil != nil && *gotY.ValidUntil != "" {
				t.Errorf("Y valid_until = %q, want empty (inherited/cleared by merge, not X's expired claim)", *gotY.ValidUntil)
			}
		})
	}
}

// A restatement-only fallback whose restated row cannot be reused (pinned) must
// still insert the candidate under its inherited scope, even when a same-text row
// exists under another scope. The other-scope row must stay live and untouched.
func TestAFailedPromotionRestatementOnlyFallbackInsertsWhenRestatedRowPinned(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const sharedText = "a restated fact whose pinned row cannot be reused"
	restated, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET scope = ?, pinned = 1 WHERE id = ?`, `{"environment":"staging"}`, restated); err != nil {
		t.Fatalf("pin restated row: %v", err)
	}
	other, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET scope = ? WHERE id = ?`, `{"environment":"production"}`, other); err != nil {
		t.Fatalf("stamp other-scope row: %v", err)
	}
	if _, err := s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	returned := reflectionMemory("fact", sharedText)
	returned.RestatesID = restated
	// No ReplacesIDs: restatement-only.

	preserved, promoted, keptMems, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
		[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
		[]Memory{returned}, "", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(keptMems) != 1 {
		t.Fatalf("promoted=%d kept=%d, want 0/1", promoted, len(keptMems))
	}
	if !rowExists(t, s, restated) {
		t.Fatalf("restated pinned row %s was deleted", restated)
	}
	if !rowExists(t, s, other) {
		t.Fatalf("other-scope row %s was deleted; should be left live and untouched", other)
	}
	gotOther := getOne(t, s, other)
	if gotOther.Scope["environment"] != "production" {
		t.Errorf("other-scope row scope = %v, want production untouched", gotOther.Scope)
	}
	// A new staging row must have been inserted (the pinned restated row cannot be reused).
	var stagingCount int
	if err := s.db.QueryRow(`SELECT count(*) FROM memories WHERE project_id = ? AND content = ? AND scope = ?`,
		testProject, sharedText, `{"environment":"staging"}`).Scan(&stagingCount); err != nil {
		t.Fatal(err)
	}
	if stagingCount < 2 {
		t.Errorf("staging rows with shared text = %d, want >= 2 (pinned restated + newly inserted successor)", stagingCount)
	}
	preservedSet := make(map[string]bool, len(preserved))
	for _, id := range preserved {
		preservedSet[id] = true
	}
	if !preservedSet[other] {
		t.Errorf("other-scope row %s not in preserved %v", other, preserved)
	}
}

// Two returned candidates, each with its own same-text source under a matching
// scope: each must reuse its own source, never treat the other candidate's
// source as a scope-mismatch kept row.
func TestAFailedPromotionFallbackTwoScopesReuseTheirOwnSources(t *testing.T) {
	const sharedText = "a merge text held by two scoped source rows"
	for name, trigger := range fallbackTriggers(sharedText) {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			seed := func(env string) string {
				id, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(`UPDATE memories SET scope = ? WHERE id = ?`,
					fmt.Sprintf(`{"environment":%q}`, env), id); err != nil {
					t.Fatalf("stamp scope: %v", err)
				}
				return id
			}
			x := seed("staging")
			y := seed("production")
			if _, err := s.db.Exec(trigger); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}
			c1 := reflectionMemory("fact", sharedText)
			c1.ReplacesIDs = []string{x}
			c2 := reflectionMemory("fact", sharedText)
			c2.ReplacesIDs = []string{y}

			_, promoted, kept, projectDropped, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
				[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
				[]Memory{c1, c2}, "", true, nil, nil)
			if err != nil {
				t.Fatalf("ApplyReflection: %v", err)
			}
			if promoted != 0 || len(kept) != 2 {
				t.Fatalf("promoted=%d kept=%d, want 0/2", promoted, len(kept))
			}
			if !rowExists(t, s, x) || !rowExists(t, s, y) {
				t.Fatalf("own sources x=%v y=%v, want both live and reused", rowExists(t, s, x), rowExists(t, s, y))
			}
			var rows int
			if err := s.db.QueryRow(`SELECT count(*) FROM memories WHERE project_id = ? AND content = ?`,
				testProject, sharedText).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 2 {
				t.Errorf("rows holding shared text = %d, want 2 (x and y reused, no duplicate)", rows)
			}
			if projectDropped.RefusalKept != 0 {
				t.Errorf("projectDropped.RefusalKept = %d, want 0 (nothing refused)", projectDropped.RefusalKept)
			}
		})
	}
}

// An earlier returned candidate must not take by text the row a later returned
// candidate restates: all restates are claimed before any own-source or text
// reuse, matching the project emission path.
func TestAFailedPromotionFallbackRestateClaimedBeforeEarlierCandidateText(t *testing.T) {
	const sharedText = "a merge text restated by a later returned candidate"
	for name, trigger := range fallbackTriggers(sharedText) {
		t.Run(name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			y, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: sharedText, Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}
			padEvidence(t, s, y, 2)
			x, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "an independent source replaced by the earlier returned candidate", Source: "mcp", Importance: 0.5})
			if err != nil {
				t.Fatal(err)
			}
			padEvidence(t, s, x, 1)
			if _, err := s.db.Exec(trigger); err != nil {
				t.Fatalf("create failure trigger: %v", err)
			}
			c1 := reflectionMemory("fact", sharedText)
			c1.ReplacesIDs = []string{x}
			c2 := reflectionMemory("fact", sharedText)
			c2.RestatesID = y

			_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
				[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
				[]Memory{c1, c2}, "", true, nil, nil)
			if err != nil {
				t.Fatalf("ApplyReflection: %v", err)
			}
			if promoted != 0 || len(kept) != 2 {
				t.Fatalf("promoted=%d kept=%d, want 0/2", promoted, len(kept))
			}
			if !rowExists(t, s, y) {
				t.Fatalf("restated row Y %s was deleted", y)
			}
			if hist := successorsOf(t, s, x); len(hist) != 1 || hist[0] == y {
				t.Errorf("delete history of %s names %v, want the earlier candidate's fresh row, not restated Y %s", x, hist, y)
			}
			if counts := carriedCounts(t, s, y); counts[x] != 0 {
				t.Errorf("restated Y carried evidence %v from %s, want none (Y was taken by the earlier candidate)", counts, x)
			}
			if own := ownEvidence(t, s, y); own != 2 {
				t.Errorf("restated Y own evidence = %d, want 2 unchanged", own)
			}
			var rows int
			if err := s.db.QueryRow(`SELECT count(*) FROM memories WHERE project_id = ? AND content = ?`,
				testProject, sharedText).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 2 {
				t.Errorf("rows holding shared text = %d, want 2 (restated Y plus earlier candidate's fresh row)", rows)
			}
		})
	}
}

// A returned candidate must not rewrite a row an overflow-at-write refusal just
// kept live: the refused merge's text must remain on that row.
// A returned candidate must not absorb a row that a later returned candidate
// reuses: all reused rows are marked live before any write, so an earlier plan
// cannot carry evidence from a row that survives as a later plan's successor.
func TestAFailedPromotionFallbackDoesNotAbsorbRowALaterCandidateReuses(t *testing.T) {
	const newText = "a merged fact produced from A and B"
	triggers := map[string]string{
		"global project insert aborts": `
			CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
			WHEN NEW.id = '_global'
			BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
		`,
		"global memory insert aborts": `
			CREATE TRIGGER fail_global_memory BEFORE INSERT ON memories
			WHEN NEW.project_id = '_global'
			BEGIN SELECT RAISE(ABORT, 'injected global memory failure'); END
		`,
	}
	for name, trigger := range triggers {
		for _, mode := range []string{"restate", "own-source", "text"} {
			mode := mode
			t.Run(name+"/"+mode, func(t *testing.T) {
				s := testStore(t)
				ctx := context.Background()
				a, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "text A", Source: "mcp", Importance: 0.5})
				if err != nil {
					t.Fatal(err)
				}
				padEvidence(t, s, a, 2)
				b, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "text B", Source: "mcp", Importance: 0.5})
				if err != nil {
					t.Fatal(err)
				}
				c, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "text C", Source: "mcp", Importance: 0.5})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.db.Exec(trigger); err != nil {
					t.Fatalf("create failure trigger: %v", err)
				}
				k0 := reflectionMemory("fact", newText)
				k0.ReplacesIDs = []string{a, b}
				k1 := reflectionMemory("fact", "text A")
				switch mode {
				case "restate":
					k1.RestatesID = a
					k1.ReplacesIDs = []string{c}
				case "own-source":
					k1.ReplacesIDs = []string{a, c}
				case "text":
					k1.ReplacesIDs = []string{c}
				default:
					t.Fatalf("unknown mode %s", mode)
				}

				_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject,
					[]Memory{reflectionMemory("fact", "an unrelated project fact the replace keeps")},
					[]Memory{k0, k1}, "", true, nil, nil)
				if err != nil {
					t.Fatalf("ApplyReflection: %v", err)
				}
				if promoted != 0 || len(kept) != 2 {
					t.Fatalf("promoted=%d kept=%d, want 0/2", promoted, len(kept))
				}
				if !rowExists(t, s, a) {
					t.Fatalf("row A %s was deleted; later candidate should have reused it", a)
				}
				if got := getOne(t, s, a).Content; got != "text A" {
					t.Fatalf("row A content = %q, want original text", got)
				}
				// k0's successor is the fresh row holding newText.
				var k0Successor string
				if err := s.db.QueryRow(`SELECT id FROM memories WHERE project_id = ? AND content = ?`, testProject, newText).Scan(&k0Successor); err != nil {
					t.Fatalf("find k0 successor: %v", err)
				}
				if counts := carriedCounts(t, s, k0Successor); counts[a] != 0 {
					t.Errorf("k0 successor %s carried evidence %v from live row A %s, want none", k0Successor, counts, a)
				}
				if own := ownEvidence(t, s, a); own != 2 {
					t.Errorf("row A own evidence = %d, want 2 unchanged", own)
				}
				if hist := successorsOf(t, s, c); len(hist) != 1 || hist[0] != a {
					t.Errorf("delete history of C %s names %v, want reused A %s", c, hist, a)
				}
			})
		}
	}
}

func TestAFailedPromotionFallbackDoesNotRewriteOverflowKeptRow(t *testing.T) {
	f := newIssueFixture(t)
	ctx := context.Background()
	overflowingGlobalTarget(t, f)
	holder, err := f.s.Create(ctx, testProject, Memory{Category: "fact", Source: "mcp", Importance: 0.5, Content: issueMergeText})
	if err != nil {
		t.Fatal(err)
	}
	const newText = "a returned restatement with wording the refusal never allowed"
	if _, err := f.s.db.Exec(fmt.Sprintf(`
		CREATE TRIGGER fail_global_memory BEFORE INSERT ON memories
		WHEN NEW.project_id = '_global' AND NEW.content = '%s'
		BEGIN SELECT RAISE(ABORT, 'injected global memory failure'); END
	`, newText)); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	restating := reflectionMemory("fact", newText)
	restating.RestatesID = holder

	preserved, promoted, kept, _, globalDropped, _, _, _, err := f.s.ApplyReflection(ctx, testProject,
		[]Memory{f.unrelatedProjectMm}, []Memory{f.candidate, restating}, "", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(kept) != 1 {
		t.Fatalf("promoted=%d kept=%d, want 0/1 (only the failed restatement returned)", promoted, len(kept))
	}
	if globalDropped.Overflow != 1 {
		t.Fatalf("globalDropped = %+v, want one overflow", globalDropped)
	}
	if !rowExists(t, f.s, holder) {
		t.Fatalf("overflow-kept holder %s was deleted", holder)
	}
	if got := getOne(t, f.s, holder); got.Content != issueMergeText {
		t.Errorf("overflow-kept holder content = %q, want %q untouched", got.Content, issueMergeText)
	}
	found := false
	for _, id := range preserved {
		if id == holder {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("overflow-kept holder %s missing from preserved %v", holder, preserved)
	}
	if !rowExists(t, f.s, f.comp) || !rowExists(t, f.s, f.save) {
		t.Errorf("overflow-kept sources comp=%v save=%v, want both live", rowExists(t, f.s, f.comp), rowExists(t, f.s, f.save))
	}
}
