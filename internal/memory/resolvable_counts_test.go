package memory

import (
	"context"
	"testing"
)

func TestResolvableConsolidatableCountsRequireResolutionKeyword(t *testing.T) {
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
	add := func(m Memory) string {
		t.Helper()
		id, err := store.Create(ctx, "p", m)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		return id
	}
	add(Memory{Category: "fact", Content: "the sky over the bay is blue", Source: "mcp", Importance: 0.5})
	add(Memory{Category: "fact", Content: "The cache was Removed from the build", Source: "mcp", Importance: 0.5})
	add(Memory{Category: "convention", Content: "the old rule was removed", Source: "mcp", Importance: 0.5})
	pinnedID := add(Memory{Category: "fact", Content: "the cache was removed", Source: "mcp", Importance: 0.5})
	if err := store.TogglePin(ctx, pinnedID, true); err != nil {
		t.Fatalf("TogglePin: %v", err)
	}
	add(Memory{Category: "fact", Content: "the cache was removed", Source: "manual", Importance: 0.5})
	add(Memory{Category: "fact", Content: "the cache was removed", Source: "mcp", Importance: 0.5, Retention: RetentionPersistent})

	total, err := store.ConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ConsolidatableCounts: %v", err)
	}
	if total["p"] != 3 {
		t.Fatalf("ConsolidatableCounts[p] = %d, want 3", total["p"])
	}
	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if resolvable["p"] != 1 {
		t.Fatalf("ResolvableConsolidatableCounts[p] = %d, want 1", resolvable["p"])
	}
}

func TestResolvableConsolidatableCountsIncludeSupersedesLinkTargets(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	for _, project := range []string{"linked", "scope-conflict"} {
		if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
			t.Fatal(err)
		}
	}
	add := func(projectID, content string, scope map[string]string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, Memory{
			Category: "fact", Content: content, Source: "mcp", Importance: 0.5, Scope: scope,
		})
		if err != nil {
			t.Fatalf("Create %s: %v", projectID, err)
		}
		return id
	}
	older := add("linked", "the sky over the bay is blue", nil)
	newer := add("linked", "the bay colour note was rewritten", nil)
	if err := store.CreateLink(ctx, newer, older, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink linked: %v", err)
	}
	dev := add("scope-conflict", "the dev cache port is 4311", map[string]string{"environment": "development"})
	prod := add("scope-conflict", "the prod cache port is 4311", map[string]string{"environment": "production"})
	if err := store.CreateLink(ctx, dev, prod, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink scope-conflict: %v", err)
	}

	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if resolvable["linked"] != 1 {
		t.Errorf("ResolvableConsolidatableCounts[linked] = %d, want 1 (the superseded older endpoint)", resolvable["linked"])
	}
	if resolvable["scope-conflict"] != 0 {
		t.Errorf("ResolvableConsolidatableCounts[scope-conflict] = %d, want 0", resolvable["scope-conflict"])
	}
}
