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
		for _, withProject := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/project-half=%v", tc.name, withProject), func(t *testing.T) {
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
				var projectMems []Memory
				if withProject {
					projectMems = []Memory{f.unrelatedProjectMm}
				}

				_, promoted, kept, _, _, _, _, err := f.s.ApplyReflection(ctx, testProject,
					projectMems, []Memory{f.candidate}, "", true, nil)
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
}
