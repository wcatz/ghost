package supersede

import (
	"context"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestMovedSupersedesEdgeRejudgedAfterReplace(t *testing.T) {
	store, db := seed(t)
	ctx := context.Background()
	mk := func(content string) string {
		id, err := store.Create(ctx, "p", memory.Memory{Category: "fact", Content: content, Importance: 0.5, Source: "reflection", Tags: []string{}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	aID := mk("alpha relay note")
	bID := mk("beta relay note")
	cID := mk("gamma relay note")
	for id, stamp := range map[string]string{
		aID: "2026-01-01 00:00:00",
		bID: "2026-01-02 00:00:00",
		cID: "2026-01-03 00:00:00",
	} {
		if _, err := db.ExecContext(ctx, `UPDATE memories SET created_at=?, updated_at=? WHERE id=?`, stamp, stamp, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.CreateLinkJudged(ctx, cID, bID, "supersedes", 0.9, "llm", "2026-02-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, err := store.ReplaceNonManual(ctx, "p", []memory.Memory{
		{Category: "fact", Content: "alpha relay note", Importance: 0.5, RestatesID: aID, ReplacesIDs: []string{bID}},
		{Category: "fact", Content: "gamma relay note", Importance: 0.5, RestatesID: cID},
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	a, err := store.GetByIDs(ctx, []string{aID})
	if err != nil || len(a) != 1 {
		t.Fatalf("GetByIDs(a): %v len=%d", err, len(a))
	}
	links, err := store.GetLinks(ctx, aID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].TargetID != aID || links[0].SourceID != cID {
		t.Fatalf("expected moved C->A link, got %+v", links)
	}

	cls := &mockClassifier{verdict: func(_, _ string) Relation { return RelationNeither }}
	res, _, err := RunWith(ctx, store, cls, "p", Options{Threshold: 0.9, Apply: false}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cls.batchCalls == 0 {
		t.Fatalf("moved supersedes edge C->A was not re-judged: batchCalls=%d Candidates=%d Skipped=%d A.updated_at=%q moved.created_at=%q",
			cls.batchCalls, res.Candidates, res.Skipped, a[0].UpdatedAt, links[0].CreatedAt)
	}
}
