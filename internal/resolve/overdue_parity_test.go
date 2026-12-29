package resolve

import (
	"context"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestRunConfirmsSameSupersedeTargetsAsResolvableCount(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	for _, project := range []string{"parity", "third", memory.GlobalProjectID} {
		if err := store.EnsureProject(ctx, project, "/tmp/"+project, project); err != nil {
			t.Fatal(err)
		}
	}
	add := func(projectID, content string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, memory.Memory{
			Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
		})
		if err != nil {
			t.Fatalf("Create %s: %v", projectID, err)
		}
		return id
	}
	link := func(sourceID, targetID, relation, source string) {
		t.Helper()
		if err := store.CreateLink(ctx, sourceID, targetID, relation, 0.95, source); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
	}
	pair := func(projectID, sourceProject, relation, source string) (string, string) {
		t.Helper()
		target := add(projectID, "the sky over the bay is blue")
		sourceID := add(sourceProject, "the bay colour note was rewritten")
		link(sourceID, target, relation, source)
		return sourceID, target
	}

	pair("parity", "parity", "supersedes", "llm")
	pair("parity", "parity", "related", "llm")
	pair("parity", "parity", "supersedes", "manual")
	invalidSource, invalidTarget := pair("parity", "parity", "supersedes", "llm")
	if _, err := store.InvalidateLink(ctx, invalidSource, invalidTarget, "supersedes"); err != nil {
		t.Fatalf("InvalidateLink: %v", err)
	}
	pair("parity", "third", "supersedes", "llm")
	globalSource := add(memory.GlobalProjectID, "global note without a keyword")
	globalTarget := add("parity", "the bay water is green")
	link(globalSource, globalTarget, "supersedes", "llm")
	const keywordContent = "the sky was removed from the build"
	add("parity", keywordContent)

	_, confirmed, err := Run(ctx, store, &fakeClassifier{drop: map[string]bool{keywordContent: true}}, "parity", false, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	counts, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if len(confirmed) != 3 {
		t.Fatalf("confirmed %d rows, want 3", len(confirmed))
	}
	if counts["parity"] != len(confirmed) {
		t.Fatalf("ResolvableConsolidatableCounts[parity] = %d, Run confirmed %d rows", counts["parity"], len(confirmed))
	}
}
