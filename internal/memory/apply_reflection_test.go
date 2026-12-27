package memory

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func reflectionMemory(category, content string) Memory {
	return Memory{Category: category, Content: content, Source: "reflection", Importance: 0.7, Tags: []string{}}
}

// TestApplyReflectionReportsAnOverflowDropApartFromAGuardDrop is #1228 at the
// apply boundary: the split the store makes has to reach the caller, because the
// caller's report and its skip-fingerprint decision are what the issue names.
// One emission is refused for each reason in the same round, and the two counts
// must name them separately rather than as one total that reads as "a row
// changed underneath".
func TestApplyReflectionReportsAnOverflowDropApartFromAGuardDrop(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	var mems []string
	for i := 0; i < 13; i++ {
		_, mem, _, err := s.RecordDecision(ctx, testProject, fmt.Sprintf("Decision %d", i), fmt.Sprintf("choice %d", i), "because", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		mems = append(mems, mem)
	}
	fresh := reflectionMemory("fact", "a brand new consolidated fact")

	_, _, _, projectDropped, globalDropped, _, _, _, err := s.ApplyReflection(ctx, testProject, []Memory{
		{Category: "decision", Content: "Thirteen decisions in one", Importance: 0.9, ReplacesIDs: mems},
		fresh,
	}, nil, "", false, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if projectDropped.Overflow != 1 || projectDropped.OverflowLinks != 13 {
		t.Errorf("project overflow = %+v, want 1 emission over 13 decision links", projectDropped)
	}
	if projectDropped.Changed != 0 {
		t.Errorf("project guard drops = %d, want 0: nothing changed under this pass", projectDropped.Changed)
	}
	if globalDropped.Total() != 0 {
		t.Errorf("global drops = %+v, want none", globalDropped)
	}
}

func TestApplyReflectionRecoveryUsesProjectDedupSemantics(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.Create(ctx, testProject, reflectionMemory("preference", "duplicate candidate")); err != nil {
		t.Fatalf("seed project memory: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_dedup BEFORE INSERT ON memories
		WHEN NEW.project_id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	if _, _, _, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, nil, []Memory{reflectionMemory("preference", "duplicate candidate")}, "", true, nil, nil); err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	var links int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM memory_links
		WHERE relation = 'duplicate' AND source_id != target_id
	`).Scan(&links); err != nil {
		t.Fatalf("count duplicate links: %v", err)
	}
	if links == 0 {
		t.Fatal("recovery wrote a duplicate without the normal duplicate link")
	}
}

func TestApplyReflectionRollsBackWhenFailedGlobalCannotBeReturned(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.Create(ctx, testProject, reflectionMemory("fact", "old project memory")); err != nil {
		t.Fatalf("seed project memory: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_and_recovery BEFORE INSERT ON memories
		WHEN NEW.content = 'global candidate'
		BEGIN SELECT RAISE(ABORT, 'injected global and recovery failure'); END
	`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, []Memory{reflectionMemory("fact", "new project memory")}, []Memory{reflectionMemory("preference", "global candidate")}, "", true, nil, nil)

	if err == nil {
		t.Fatal("ApplyReflection succeeded despite both promotion and recovery failing")
	}
	if promoted != 0 || len(kept) != 0 {
		t.Errorf("result promoted=%d kept=%d, want zero on rollback", promoted, len(kept))
	}
	project, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatalf("GetAll project: %v", err)
	}
	if len(project) != 1 || project[0].Content != "old project memory" {
		t.Fatalf("project memories after rollback = %+v, want the original row", project)
	}
	globals, err := s.GetAll(ctx, "_global", -1)
	if err != nil {
		t.Fatalf("GetAll global: %v", err)
	}
	if len(globals) != 0 {
		t.Fatalf("global memories after rollback = %+v, want none", globals)
	}
}

func TestApplyReflectionKeepsCandidatesWhenGlobalProjectCannotBeEnsured(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatalf("create project failure trigger: %v", err)
	}

	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, nil, []Memory{reflectionMemory("preference", "global candidate")}, "", true, nil, nil)

	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if promoted != 0 || len(kept) != 1 {
		t.Fatalf("result promoted=%d kept=%d, want 0/1", promoted, len(kept))
	}
	project, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatalf("GetAll project: %v", err)
	}
	if len(project) != 1 || project[0].Content != "global candidate" {
		t.Fatalf("project memories = %+v, want the fallback candidate", project)
	}
}

// TestApplyReflectionPromotionScopeRefusalIsNotASurvivor is #1492 on the
// promotion half: a cross-project candidate refused over its sources' scopes
// keeps those sources through the shared view, and the project replace must not
// then report them as preserved survivors — they did not move, and every later
// run refuses the same candidate again. The kept sources are reported as
// preserved (contract) and counted as refusal-kept so the caller does not
// suppress the skip fingerprint on the --promote-globals path.
func TestApplyReflectionPromotionScopeRefusalIsNotASurvivor(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	src1, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "production fact", Source: "mcp", Importance: 0.5,
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatalf("create src1: %v", err)
	}
	src2, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "staging fact", Source: "mcp", Importance: 0.5,
		Scope: map[string]string{"environment": "staging"},
	})
	if err != nil {
		t.Fatalf("create src2: %v", err)
	}

	projectMems := []Memory{{Category: "fact", Content: "an unrelated project fact", Source: "reflection", Importance: 0.4}}
	preserved, _, _, projectDropped, globalDropped, _, _, _, err := s.ApplyReflection(ctx, testProject, projectMems, []Memory{
		{Category: "fact", Content: "a cross-project fact", Source: "reflection", Importance: 0.6, ReplacesIDs: []string{src1, src2}},
	}, "", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}
	if globalDropped.Scope != 1 || globalDropped.Changed != 0 || projectDropped.Total() != 0 {
		t.Errorf("drops = project %+v / global %+v, want one global scope refusal and nothing else", projectDropped, globalDropped)
	}
	got := map[string]bool{}
	for _, id := range preserved {
		got[id] = true
	}
	if len(got) != 2 || !got[src1] || !got[src2] {
		t.Errorf("preserved = %v, want scope-refusal-kept sources %q and %q", preserved, src1, src2)
	}
	if globalDropped.RefusalKept+projectDropped.RefusalKept != 2 {
		t.Errorf("RefusalKept = project %d + global %d, want 2", projectDropped.RefusalKept, globalDropped.RefusalKept)
	}
	project, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatalf("GetAll project: %v", err)
	}
	assertMemoryScope(t, project, "production fact", map[string]string{"environment": "production"})
	assertMemoryScope(t, project, "staging fact", map[string]string{"environment": "staging"})
}

// assertMemoryScope fails unless memories holds exactly one row with content and
// its scope equals want (nil means unscoped). A refused candidate must leave its
// sources in place, scopes and all, so this pins both halves of that: the row is
// still there, and it still says what it said.
func assertMemoryScope(t *testing.T, memories []Memory, content string, want map[string]string) {
	t.Helper()
	for _, m := range memories {
		if m.Content != content {
			continue
		}
		if !ScopeEquals(m.Scope, want) {
			t.Errorf("%q scope = %v, want %v", content, m.Scope, want)
		}
		return
	}
	t.Errorf("%q not found in %+v — a refused candidate must keep its sources", content, memories)
}

// TestApplyReflectionFoldsParaphrasesIntoOneGlobalRow is the #544 regression at
// the level that actually runs it. The option existed and was unit-tested, but
// promoteReflectionCandidate never passed it, so FoldOnly had no production
// caller and the default fold stored every paraphrase as its own row — the exact
// shape issue #544 measured, 68 redundant rows in 19 clusters with nine
// paraphrases of a single gouroboros fact.
//
// Two promotions of the same fact, in separate rounds, must leave one _global
// row. Asserted against a real store because the wiring, not the option, is what
// is under test.
func TestApplyReflectionFoldsParaphrasesIntoOneGlobalRow(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "promote.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	store := NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "proj", "/tmp/proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	// The same fact as two different projects' reflect passes would phrase it.
	// The same sentence, re-cased and re-punctuated by a different project's
	// reflect pass: the shape FoldOnly is defined to collapse.
	first := Memory{Category: "preference", Content: "run the gouroboros release checklist from the ops runbook", Source: "reflection", Importance: 0.6}
	second := Memory{Category: "preference", Content: "Run The Gouroboros Release Checklist From The Ops Runbook.", Source: "reflection", Importance: 0.6}

	if _, promoted, _, _, _, _, _, _, err := store.ApplyReflection(ctx, "proj", nil, []Memory{first}, "", true, nil, nil); err != nil {
		t.Fatalf("first ApplyReflection: %v", err)
	} else if promoted != 1 {
		t.Fatalf("first promotion = %d, want 1", promoted)
	}
	if _, _, _, _, _, _, _, _, err := store.ApplyReflection(ctx, "proj", nil, []Memory{second}, "", true, nil, nil); err != nil {
		t.Fatalf("second ApplyReflection: %v", err)
	}

	var n int
	if err := db.QueryRow(`SELECT count(*) FROM memories WHERE project_id = '_global'`).Scan(&n); err != nil {
		t.Fatalf("count _global: %v", err)
	}
	if n != 1 {
		rows, _ := store.GetAll(ctx, "_global", 10)
		t.Errorf("_global holds %d rows, want 1 — FoldOnly is not reaching the promotion path: %+v", n, rows)
	}
}

// TestApplyReflectionReportsWhetherReplaceRan pins the store as the single
// definition of whether a replace ran: only a project emission, including a
// cross-project candidate folded into the project replace, reports true. A
// global-only promotion runs no replace.
func TestApplyReflectionReportsWhetherReplaceRan(t *testing.T) {
	ctx := context.Background()
	globalCandidate := Memory{
		Category: "preference", Content: "always use tabs", Source: "reflection", Importance: 0.6, Tags: []string{},
	}

	t.Run("project emission runs a replace", func(t *testing.T) {
		s := testStore(t)
		_, _, _, _, _, _, _, replaceRan, err := s.ApplyReflection(ctx, testProject,
			[]Memory{reflectionMemory("fact", "a project fact")}, nil, "", false, nil, nil)
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if !replaceRan {
			t.Error("replaceRan = false, want true for a project emission")
		}
	})

	t.Run("global-only promotion runs no replace", func(t *testing.T) {
		s := testStore(t)
		_, promoted, _, _, _, _, _, replaceRan, err := s.ApplyReflection(ctx, testProject,
			nil, []Memory{globalCandidate}, "", true, nil, nil)
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if replaceRan {
			t.Error("replaceRan = true, want false when only _global promotion runs")
		}
		if promoted != 1 {
			t.Errorf("promoted = %d, want 1", promoted)
		}
	})

	t.Run("folded cross-project candidate runs a project replace", func(t *testing.T) {
		s := testStore(t)
		_, _, _, _, _, _, _, replaceRan, err := s.ApplyReflection(ctx, testProject,
			nil, []Memory{globalCandidate}, "", false, nil, nil)
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if !replaceRan {
			t.Error("replaceRan = false, want true when promotion off folds the candidate into the project")
		}
		rows, err := s.GetAll(ctx, testProject, -1)
		if err != nil {
			t.Fatalf("GetAll: %v", err)
		}
		if len(rows) != 1 || rows[0].Content != globalCandidate.Content {
			t.Errorf("project rows = %+v, want the folded candidate", rows)
		}
	})

	t.Run("reflecting _global folds the candidate into its replace", func(t *testing.T) {
		s := testStore(t)
		if err := s.EnsureProject(ctx, GlobalProjectID, "/tmp/global", "global"); err != nil {
			t.Fatalf("EnsureProject: %v", err)
		}
		_, _, _, _, _, _, _, replaceRan, err := s.ApplyReflection(ctx, GlobalProjectID,
			nil, []Memory{globalCandidate}, "", true, nil, nil)
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if !replaceRan {
			t.Error("replaceRan = false, want true when reflecting _global folds into the replace")
		}
	})

	t.Run("empty input runs no replace", func(t *testing.T) {
		s := testStore(t)
		_, _, _, _, _, _, _, replaceRan, err := s.ApplyReflection(ctx, testProject, nil, nil, "", false, nil, nil)
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if replaceRan {
			t.Error("replaceRan = true, want false for empty input")
		}
	})
}

// TestApplyReflectionProtectsIDsWithoutEmissions pins that protected source ids
// stay live through a replace without being emitted as synthetic rows, and
// that protection alone never forces a replace.
func TestApplyReflectionProtectsIDsWithoutEmissions(t *testing.T) {
	ctx := context.Background()

	t.Run("protected ids survive a project replace and are reported preserved", func(t *testing.T) {
		s := testStore(t)
		alpha, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "alpha fact", Source: "mcp", Importance: 0.5, Tags: []string{}})
		if err != nil {
			t.Fatalf("Create alpha: %v", err)
		}
		beta, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "beta fact", Source: "mcp", Importance: 0.5, Tags: []string{}})
		if err != nil {
			t.Fatalf("Create beta: %v", err)
		}
		gamma, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "gamma fact", Source: "mcp", Importance: 0.5, Tags: []string{}})
		if err != nil {
			t.Fatalf("Create gamma: %v", err)
		}
		fed := corpusRows(t, s, alpha, beta, gamma)

		preserved, _, _, projectDropped, globalDropped, deleted, applied, replaceRan, err := s.ApplyReflection(ctx, testProject,
			[]Memory{{Category: "fact", Content: "gamma fact", Source: "reflection", Importance: 0.5, Tags: []string{}, RestatesID: gamma}},
			nil, "", false, fed, []string{alpha, beta})
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if !replaceRan {
			t.Fatal("replaceRan = false, want true")
		}
		if projectDropped.Total() != 0 || globalDropped.Total() != 0 {
			t.Errorf("drops = project %+v / global %+v, want none", projectDropped, globalDropped)
		}
		if deleted != 0 {
			t.Errorf("deleted = %d, want 0 for protected ids", deleted)
		}
		if applied["fact"] != 1 {
			t.Errorf("applied = %v, want only the kept gamma emission counted", applied)
		}
		kept := map[string]bool{}
		for _, id := range preserved {
			kept[id] = true
		}
		if !kept[alpha] || !kept[beta] {
			t.Errorf("preserved = %v, want both protected ids %s and %s", preserved, alpha, beta)
		}
		rows, err := s.GetByIDs(ctx, []string{alpha, beta, gamma})
		if err != nil {
			t.Fatalf("GetByIDs: %v", err)
		}
		if len(rows) != 3 {
			t.Errorf("rows = %d, want all three preserved", len(rows))
		}
	})

	t.Run("protected ids alone do not force a replace", func(t *testing.T) {
		s := testStore(t)
		alpha, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "alpha fact", Source: "mcp", Importance: 0.5, Tags: []string{}})
		if err != nil {
			t.Fatalf("Create alpha: %v", err)
		}
		_, _, _, _, _, deleted, _, replaceRan, err := s.ApplyReflection(ctx, testProject, nil, nil, "", false, nil, []string{alpha})
		if err != nil {
			t.Fatalf("ApplyReflection: %v", err)
		}
		if replaceRan || deleted != 0 {
			t.Errorf("replaceRan=%v deleted=%d, want neither", replaceRan, deleted)
		}
		rows, err := s.GetByIDs(ctx, []string{alpha})
		if err != nil || len(rows) != 1 {
			t.Errorf("protected row missing: rows=%v err=%v", rows, err)
		}
	})
}
