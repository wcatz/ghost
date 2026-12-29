package memory

import (
	"context"
	"fmt"
	"testing"
)

func TestConsolidatableStandingCount(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p", "/tmp/p", "p"); err != nil {
		t.Fatal(err)
	}
	add := func(m Memory) {
		t.Helper()
		if _, err := store.Create(ctx, "p", m); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	gotCount := func(label string) int {
		t.Helper()
		n, err := store.ConsolidatableStandingCount(ctx, "p")
		if err != nil {
			t.Fatalf("ConsolidatableStandingCount (%s): %v", label, err)
		}
		return n
	}

	if got := gotCount("empty"); got != 0 {
		t.Fatalf("empty project count = %d, want 0", got)
	}
	add(Memory{Category: "convention", Content: "always run go vet", Source: "mcp", Importance: 0.5})
	add(Memory{Category: "preference", Content: "prefer explicit errors", Source: "mcp", Importance: 0.5})
	if got := gotCount("two standing"); got != 2 {
		t.Fatalf("two standing rows count = %d, want 2", got)
	}
	add(Memory{Category: "fact", Content: "the relay listens on port 2222", Source: "mcp", Importance: 0.5})
	if got := gotCount("standing plus fact"); got != 2 {
		t.Fatalf("standing plus fact count = %d, want 2 (fact is not standing)", got)
	}
	add(Memory{Category: "preference", Content: "session standing rule", Source: "mcp", Importance: 0.5, Retention: RetentionSession})
	if got := gotCount("standing plus session"); got != 2 {
		t.Fatalf("standing plus session row count = %d, want 2 (session rows can be pruned)", got)
	}
}

func TestConsolidatableStandingCountMixedCorpusOverBound(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	const project = "mixed"
	if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxConsolidationInput+1; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'convention', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			project, fmt.Sprintf("standing rule %05d", i)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert standing row %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'fact', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			project, fmt.Sprintf("fact %05d", i)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert fact row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := store.ConsolidatableStandingCount(ctx, project)
	if err != nil {
		t.Fatalf("ConsolidatableStandingCount: %v", err)
	}
	if got != MaxConsolidationInput+1 {
		t.Fatalf("mixed corpus standing count = %d, want %d", got, MaxConsolidationInput+1)
	}
}

// TestConsolidatableStandingCountMatchesGoPredicateForEveryCategoryAndRetention
// runs the SQL count and the Go StandingNotSessionRetained predicate over the
// same rows for every valid category at project and session retention, and an
// empty project, so the two forms of the predicate cannot disagree.
func TestConsolidatableStandingCountMatchesGoPredicateForEveryCategoryAndRetention(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()

	empty, err := store.ConsolidatableStandingCount(ctx, "missing")
	if err != nil {
		t.Fatalf("ConsolidatableStandingCount (empty): %v", err)
	}
	if empty != 0 {
		t.Fatalf("empty project count = %d, want 0", empty)
	}

	for category := range validCategories {
		for _, retention := range []string{RetentionProject, RetentionSession} {
			name := category + "/" + retention
			t.Run(name, func(t *testing.T) {
				project := "p-" + category + "-" + retention
				if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
					t.Fatalf("EnsureProject: %v", err)
				}
				if _, err := store.Create(ctx, project, Memory{
					Category: category, Content: "row about " + name, Source: "mcp",
					Importance: 0.5, Retention: retention,
				}); err != nil {
					t.Fatalf("Create: %v", err)
				}
				got, err := store.ConsolidatableStandingCount(ctx, project)
				if err != nil {
					t.Fatalf("ConsolidatableStandingCount: %v", err)
				}
				want := 0
				if StandingNotSessionRetained(category, retention) {
					want = 1
				}
				if got != want {
					t.Errorf("ConsolidatableStandingCount = %d for category %q retention %q, want Go predicate count %d",
						got, category, retention, want)
				}
				if want == 1 && !StandingCategory(category) {
					t.Errorf("StandingNotSessionRetained(%q, %q) = true, want false because StandingCategory is false", category, retention)
				}
				cands, err := store.ResolveCandidates(ctx, project)
				if err != nil {
					t.Fatalf("ResolveCandidates: %v", err)
				}
				listed := false
				for _, m := range cands {
					if m.Category == category {
						listed = true
					}
				}
				if listed == StandingCategory(category) {
					t.Errorf("ResolveCandidates lists %q = %v, want the opposite of StandingCategory = %v", category, listed, StandingCategory(category))
				}
			})
		}
	}
}
