package memory

import (
	"context"
	"io"
	"log/slog"
	"testing"
)

// StandingCategory is the Go form of the category exclusion ResolveCandidates
// states in SQL, so every category is put through both.
func TestStandingCategoryAgreesWithResolveCandidates(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p", "/tmp/p", "p"); err != nil {
		t.Fatal(err)
	}
	categories := []string{"architecture", "decision", "pattern", "convention", "gotcha", "dependency", "preference", "fact"}
	for _, c := range categories {
		if _, err := store.Create(ctx, "p", Memory{Category: c, Content: "row about " + c, Importance: 0.5, Source: "mcp"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.ResolveCandidates(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, m := range got {
		listed[m.Category] = true
	}
	for _, c := range categories {
		if StandingCategory(c) == listed[c] {
			t.Errorf("StandingCategory(%q) = %v, but ResolveCandidates lists it = %v", c, StandingCategory(c), listed[c])
		}
	}
}
