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

func TestRunKeepsVetoedRowAndResolvableCountExcludesIt(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "vetoed", "/tmp/vetoed", "vetoed"); err != nil {
		t.Fatal(err)
	}
	content := "resolved: never run migrations without a backup"
	if _, err := store.Create(ctx, "vetoed", memory.Memory{
		Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	cls := &fakeClassifier{drop: map[string]bool{content: true}}
	res, confirmed, err := Run(ctx, store, cls, "vetoed", true, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cls.calls != 0 {
		t.Errorf("classifier calls = %d, want 0 (the KEEP veto settles the row)", cls.calls)
	}
	if res.Loaded != 1 || res.Candidates != 1 || res.Vetoed != 1 {
		t.Errorf("result = %+v, want loaded=1 candidates=1 vetoed=1", res)
	}
	if len(confirmed) != 0 || res.Resolved != 0 {
		t.Errorf("confirmed = %v, resolved = %d, want none", confirmed, res.Resolved)
	}
	active, err := store.CountActiveMemories(ctx, "vetoed")
	if err != nil {
		t.Fatalf("CountActiveMemories: %v", err)
	}
	if active != 1 {
		t.Errorf("active memories = %d, want 1 (the vetoed row stays unresolved)", active)
	}
	counts, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if counts["vetoed"] != 0 {
		t.Errorf("ResolvableConsolidatableCounts[vetoed] = %d, want 0", counts["vetoed"])
	}
}

func TestRunCorrectionPairingConfirmsVetoedTargetAndCountIncludesIt(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "correction-paired", "/tmp/correction-paired", "correction-paired"); err != nil {
		t.Fatal(err)
	}
	targetID, err := store.Create(ctx, "correction-paired", memory.Memory{
		Category: "fact", Content: "resolved: never restart mithril-sync without backup", Source: "mcp", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create target: %v", err)
	}
	correctionID, err := store.Create(ctx, "correction-paired", memory.Memory{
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

	cls := &fakeClassifier{}
	res, confirmed, err := Run(ctx, store, cls, "correction-paired", false, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Corrected != 1 || res.Vetoed != 0 {
		t.Fatalf("result = %+v, want the correction pairing to confirm the target before the veto", res)
	}
	if cls.calls != 0 {
		t.Errorf("classifier calls = %d, want 0", cls.calls)
	}
	if len(confirmed) != 1 || confirmed[0].ID != targetID {
		t.Fatalf("confirmed = %v, want the correction target %s", confirmed, targetID)
	}
	counts, err := store.ResolvableConsolidatableCounts(ctx)
	if err != nil {
		t.Fatalf("ResolvableConsolidatableCounts: %v", err)
	}
	if counts["correction-paired"] != 1 {
		t.Fatalf("ResolvableConsolidatableCounts[correction-paired] = %d, Run confirmed %d row(s)", counts["correction-paired"], len(confirmed))
	}
}
