package memory

import (
	"context"
	"fmt"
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

func TestResolvableConsolidatableCountsAgreeWithHasResolutionKeyword(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	contents := []string{
		"SH\u0130PPED the thing",
		"\u212Aill experiment ended",
		"a\x00 removed",
		"REMOVED",
	}
	projects := make([]string, len(contents))
	for i, content := range contents {
		if !HasResolutionKeyword(content) {
			t.Fatalf("HasResolutionKeyword(%q) = false, want true", content)
		}
		project := fmt.Sprintf("kw-%d", i)
		projects[i] = project
		if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Create(ctx, project, Memory{
			Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
		}); err != nil {
			t.Fatalf("Create %q: %v", content, err)
		}
	}

	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	for i, project := range projects {
		if resolvable[project] != 1 {
			t.Errorf("ResolvableConsolidatableCounts[%s] for %q = %d, want 1", project, contents[i], resolvable[project])
		}
	}
}

func TestResolvableConsolidatableCountsExcludeVetoKeepRows(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	for _, project := range []string{"veto-only", "clearable", "vetoed-linked"} {
		if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
			t.Fatal(err)
		}
	}
	add := func(projectID, content string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, Memory{
			Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
		})
		if err != nil {
			t.Fatalf("Create %s: %v", projectID, err)
		}
		return id
	}
	add("veto-only", "resolved: never run migrations without a backup")
	add("veto-only", "Fixed in commit abc1234: the cache was removed from the build")
	add("clearable", "the cache was removed from the build")
	vetoedTarget := add("vetoed-linked", "resolved: never run migrations without a backup")
	newer := add("vetoed-linked", "the bay colour note was rewritten")
	if err := store.CreateLink(ctx, newer, vetoedTarget, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if resolvable["veto-only"] != 0 {
		t.Errorf("ResolvableConsolidatableCounts[veto-only] = %d, want 0 (the KEEP veto settles every row)", resolvable["veto-only"])
	}
	if resolvable["clearable"] != 1 {
		t.Errorf("ResolvableConsolidatableCounts[clearable] = %d, want 1", resolvable["clearable"])
	}
	if resolvable["vetoed-linked"] != 1 {
		t.Errorf("ResolvableConsolidatableCounts[vetoed-linked] = %d, want 1 (the supersedes link retires its older endpoint)", resolvable["vetoed-linked"])
	}
}

func TestResolvableConsolidatableCountsIncludeCorrectionConfirmedVetoedRow(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "correction", "/tmp/correction", "correction"); err != nil {
		t.Fatal(err)
	}
	targetID, err := store.Create(ctx, "correction", Memory{
		Category: "fact", Content: "resolved: never restart mithril-sync without backup", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create target: %v", err)
	}
	correctionID, err := store.Create(ctx, "correction", Memory{
		Category: "gotcha", Content: "correction: mithril-sync restart backup note retired", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create correction: %v", err)
	}
	if _, err := db.Exec(`UPDATE memories SET updated_at = '2026-01-01 00:00:00' WHERE id = ?`, targetID); err != nil {
		t.Fatalf("stamp target: %v", err)
	}
	if _, err := db.Exec(`UPDATE memories SET updated_at = '2026-01-02 00:00:00' WHERE id = ?`, correctionID); err != nil {
		t.Fatalf("stamp correction: %v", err)
	}

	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if resolvable["correction"] != 1 {
		t.Errorf("ResolvableConsolidatableCounts[correction] = %d, want 1 (the correction pairing confirms the vetoed older row)", resolvable["correction"])
	}
}

func TestResolvableConsolidatableCountsFilterSupersedeLinks(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	for _, project := range []string{
		"non-supersedes", "manual-source", "invalidated", "cross-project",
		"global-source", "third", GlobalProjectID,
	} {
		if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
			t.Fatal(err)
		}
	}
	add := func(projectID, content string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, Memory{
			Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
		})
		if err != nil {
			t.Fatalf("Create %s: %v", projectID, err)
		}
		return id
	}
	linkPair := func(projectID, relation, source, sourceProject string) (string, string) {
		t.Helper()
		target := add(projectID, "the sky over the bay is blue")
		linkSource := add(sourceProject, "the bay colour note was rewritten")
		if err := store.CreateLink(ctx, linkSource, target, relation, 0.95, source); err != nil {
			t.Fatalf("CreateLink %s: %v", projectID, err)
		}
		return linkSource, target
	}

	linkPair("non-supersedes", "related", "llm", "non-supersedes")
	linkPair("manual-source", "supersedes", "manual", "manual-source")
	invalidSource, invalidTarget := linkPair("invalidated", "supersedes", "llm", "invalidated")
	if _, err := store.InvalidateLink(ctx, invalidSource, invalidTarget, "supersedes"); err != nil {
		t.Fatalf("InvalidateLink: %v", err)
	}
	linkPair("cross-project", "supersedes", "llm", "third")
	globalSource := add(GlobalProjectID, "global note without a keyword")
	globalTarget := add("global-source", "the sky over the bay is blue")
	if err := store.CreateLink(ctx, globalSource, globalTarget, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink global-source: %v", err)
	}

	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	for _, project := range []string{"non-supersedes", "manual-source", "invalidated", "cross-project"} {
		if resolvable[project] != 0 {
			t.Errorf("ResolvableConsolidatableCounts[%s] = %d, want 0", project, resolvable[project])
		}
	}
	if resolvable["global-source"] != 1 {
		t.Errorf("ResolvableConsolidatableCounts[global-source] = %d, want 1", resolvable["global-source"])
	}
}

func TestResolvableConsolidatableCountsExcludeCachedKeepRows(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "cached", "/tmp/cached", "cached"); err != nil {
		t.Fatal(err)
	}
	content := "The cache was removed from the build in 2025"
	id, err := store.Create(ctx, "cached", Memory{
		Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts before cache: %v", err)
	}
	if resolvable["cached"] != 1 {
		t.Fatalf("before cache: got %d, want 1", resolvable["cached"])
	}
	if err := store.MarkResolveKept(ctx, "cached", map[string]string{id: ContentHash(content)}); err != nil {
		t.Fatalf("MarkResolveKept: %v", err)
	}
	resolvable, err = store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts after cache: %v", err)
	}
	if resolvable["cached"] != 0 {
		t.Errorf("after cached KEEP: got %d, want 0 (resolve skips this row)", resolvable["cached"])
	}
}

func TestResolvableConsolidatableCountsCountCachedKeepCorrectionTarget(t *testing.T) {
	db, err := OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "correction-cached", "/tmp/correction-cached", "correction-cached"); err != nil {
		t.Fatal(err)
	}
	targetContent := "resolved: mithril-sync restart backup note stands"
	targetID, err := store.Create(ctx, "correction-cached", Memory{
		Category: "fact", Content: targetContent, Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create target: %v", err)
	}
	correctionID, err := store.Create(ctx, "correction-cached", Memory{
		Category: "gotcha", Content: "correction: mithril-sync restart backup note retired", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create correction: %v", err)
	}
	if _, err := db.Exec(`UPDATE memories SET updated_at = '2026-01-01 00:00:00' WHERE id = ?`, targetID); err != nil {
		t.Fatalf("stamp target: %v", err)
	}
	if _, err := db.Exec(`UPDATE memories SET updated_at = '2026-01-02 00:00:00' WHERE id = ?`, correctionID); err != nil {
		t.Fatalf("stamp correction: %v", err)
	}

	resolvable, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts before cache: %v", err)
	}
	if resolvable["correction-cached"] != 1 {
		t.Fatalf("before cached KEEP: got %d, want 1", resolvable["correction-cached"])
	}
	// The correction pairing confirms the target before resolve reaches the
	// cache match, so a matching cached KEEP stamp must not subtract it.
	if err := store.MarkResolveKept(ctx, "correction-cached", map[string]string{targetID: ContentHash(targetContent)}); err != nil {
		t.Fatalf("MarkResolveKept: %v", err)
	}
	resolvable, err = store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts after cache: %v", err)
	}
	if resolvable["correction-cached"] != 1 {
		t.Errorf("cached KEEP on a correction target: got %d, want 1 (resolve confirms the pairing before the cache match)", resolvable["correction-cached"])
	}
}
