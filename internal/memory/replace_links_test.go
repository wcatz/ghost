package memory

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

// TestReplaceNonManualRewriteCarriesMemoryLinks pins that a rewrite's fresh
// successor receives the replaced row's live edges on either endpoint, so a
// supersedes or contradicts judgement recorded earlier keeps applying.
func TestReplaceNonManualRewriteCarriesMemoryLinks(t *testing.T) {
	for _, tc := range []struct {
		name        string
		relation    string
		oldIsSource bool
	}{
		{name: "outgoing supersedes", relation: "supersedes", oldIsSource: true},
		{name: "incoming supersedes", relation: "supersedes", oldIsSource: false},
		{name: "outgoing contradicts", relation: "contradicts", oldIsSource: true},
		{name: "incoming contradicts", relation: "contradicts", oldIsSource: false},
		{name: "related", relation: "related", oldIsSource: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			oldID, err := s.Create(ctx, testProject, Memory{
				Category: "fact", Content: "the old reflection fact about a retired port",
				Source: "reflection", Importance: 0.5, Tags: []string{},
			})
			if err != nil {
				t.Fatalf("Create old: %v", err)
			}
			otherID, err := s.Create(ctx, testProject, Memory{
				Category: "fact", Content: "a manual note beside the reflection fact",
				Source: "manual", Importance: 0.7, Tags: []string{},
			})
			if err != nil {
				t.Fatalf("Create other: %v", err)
			}
			sourceID, targetID := oldID, otherID
			if !tc.oldIsSource {
				sourceID, targetID = otherID, oldID
			}
			if err := s.CreateLink(ctx, sourceID, targetID, tc.relation, 0.9, "llm"); err != nil {
				t.Fatalf("CreateLink: %v", err)
			}

			if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
				Category: "fact", Content: "the new consolidated reflection fact",
				Importance: 0.6, Tags: []string{}, ReplacesIDs: []string{oldID},
			}}, "", nil); err != nil {
				t.Fatalf("ReplaceNonManual: %v", err)
			}
			if rowExists(t, s, oldID) {
				t.Fatal("replaced row still exists")
			}
			successorID := memoryIDWithContent(t, s, "the new consolidated reflection fact")

			wantSource, wantTarget := successorID, otherID
			if !tc.oldIsSource {
				wantSource, wantTarget = otherID, successorID
			}
			if tc.relation == "related" && wantSource > wantTarget {
				wantSource, wantTarget = wantTarget, wantSource
			}
			for _, id := range []string{successorID, otherID} {
				links, err := s.GetLinks(ctx, id)
				if err != nil {
					t.Fatalf("GetLinks(%s): %v", id, err)
				}
				if len(links) != 1 {
					t.Fatalf("GetLinks(%s) = %+v, want one %s edge", id, links, tc.relation)
				}
				got := links[0]
				if got.SourceID != wantSource || got.TargetID != wantTarget ||
					got.Relation != tc.relation || got.Source != "llm" ||
					math.Abs(float64(got.Strength-0.9)) > 1e-6 {
					t.Errorf("GetLinks(%s) = %+v, want %s %s->%s strength 0.9 llm",
						id, got, tc.relation, wantSource, wantTarget)
				}
			}
		})
	}
}

// TestReplaceNonManualMergeCarriesAndFoldsMemoryLinks pins that a merge moves
// every absorbed row's live edges to one successor, keeping crossing edges out
// as self-links and folding two edges onto one key at the stronger strength.
func TestReplaceNonManualMergeCarriesAndFoldsMemoryLinks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	firstID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "the worker retries a failed job",
		Source: "reflection", Importance: 0.5, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create first: %v", err)
	}
	secondID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "the worker parks a failed job",
		Source: "reflection", Importance: 0.5, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create second: %v", err)
	}
	otherID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "a manual note about the worker queue",
		Source: "manual", Importance: 0.7, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create other: %v", err)
	}
	if err := s.CreateLink(ctx, firstID, secondID, "supersedes", 0.8, "llm"); err != nil {
		t.Fatalf("CreateLink crossing: %v", err)
	}
	if err := s.CreateLink(ctx, firstID, otherID, "supersedes", 0.4, "llm"); err != nil {
		t.Fatalf("CreateLink first: %v", err)
	}
	if err := s.CreateLink(ctx, secondID, otherID, "supersedes", 0.9, "manual"); err != nil {
		t.Fatalf("CreateLink second: %v", err)
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "fact", Content: "the worker retries then parks a failed job",
		Importance: 0.6, Tags: []string{}, ReplacesIDs: []string{firstID, secondID},
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}
	if rowExists(t, s, firstID) || rowExists(t, s, secondID) {
		t.Fatal("merged rows still exist")
	}
	successorID := memoryIDWithContent(t, s, "the worker retries then parks a failed job")
	links, err := s.GetLinks(ctx, successorID)
	if err != nil {
		t.Fatalf("GetLinks: %v", err)
	}
	if len(links) != 1 {
		t.Fatalf("GetLinks(successor) = %+v, want the one folded edge to the manual note", links)
	}
	got := links[0]
	if got.SourceID != successorID || got.TargetID != otherID || got.Relation != "supersedes" {
		t.Errorf("link = %+v, want supersedes %s->%s", got, successorID, otherID)
	}
	if math.Abs(float64(got.Strength-0.9)) > 1e-6 {
		t.Errorf("strength = %v, want the stronger 0.9", got.Strength)
	}
}

func TestFoldRowsCarriesMemoryLinksToSurvivor(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	foldRow := func(content string) FoldRow {
		t.Helper()
		id, err := s.Create(ctx, testProject, Memory{
			Category: "fact", Content: content, Source: "reflection",
			Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		row := FoldRow{ID: id}
		if err := s.db.QueryRowContext(ctx,
			`SELECT content, updated_at FROM memories WHERE id = ?`, id).
			Scan(&row.Content, &row.UpdatedAt); err != nil {
			t.Fatalf("read row: %v", err)
		}
		return row
	}
	folded := foldRow("the worker retries then parks a failed job")
	survivor := foldRow("the worker retries a failed job")
	otherID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "a manual note about the worker queue",
		Source: "manual", Importance: 0.7, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create other: %v", err)
	}
	if err := s.CreateLink(ctx, folded.ID, otherID, "contradicts", 0.8, "llm"); err != nil {
		t.Fatalf("CreateLink folded: %v", err)
	}
	if err := s.CreateLink(ctx, folded.ID, survivor.ID, "related", 0.9, "auto"); err != nil {
		t.Fatalf("CreateLink survivor: %v", err)
	}

	if _, err := s.FoldRows(ctx, testProject, []FoldCluster{{
		Survivor: survivor, Folded: []FoldRow{folded},
	}}, ""); err != nil {
		t.Fatalf("FoldRows: %v", err)
	}
	if rowExists(t, s, folded.ID) {
		t.Fatal("folded row still exists")
	}
	links, err := s.GetLinks(ctx, survivor.ID)
	if err != nil {
		t.Fatalf("GetLinks: %v", err)
	}
	if len(links) != 1 || links[0].SourceID != survivor.ID ||
		links[0].TargetID != otherID || links[0].Relation != "contradicts" ||
		math.Abs(float64(links[0].Strength-0.8)) > 1e-6 {
		t.Errorf("GetLinks(survivor) = %+v, want only contradicts %s->%s strength 0.8",
			links, survivor.ID, otherID)
	}
}

func TestReplaceNonManualDropsMovedLinkWhenSuccessorScopeConflicts(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	oldID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "the old reflection fact about a port",
		Source: "reflection", Importance: 0.5, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create old: %v", err)
	}
	devID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "dev endpoint note",
		Source: "manual", Importance: 0.7, Tags: []string{},
		Scope: map[string]string{"environment": "development"},
	})
	if err != nil {
		t.Fatalf("Create dev: %v", err)
	}
	prodID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "prod endpoint note",
		Source: "manual", Importance: 0.7, Tags: []string{},
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatalf("Create prod: %v", err)
	}
	if err := s.CreateLink(ctx, oldID, devID, "supersedes", 0.9, "llm"); err != nil {
		t.Fatalf("CreateLink conflicting: %v", err)
	}
	if err := s.CreateLink(ctx, oldID, prodID, "supersedes", 0.8, "llm"); err != nil {
		t.Fatalf("CreateLink compatible: %v", err)
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "fact", Content: "the new consolidated reflection fact",
		Importance: 0.6, Tags: []string{}, ReplacesIDs: []string{oldID},
		Scope: map[string]string{"environment": "production"},
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}
	successorID := memoryIDWithContent(t, s, "the new consolidated reflection fact")

	links, err := s.GetLinks(ctx, devID)
	if err != nil {
		t.Fatalf("GetLinks(dev): %v", err)
	}
	if len(links) != 0 {
		t.Fatalf("GetLinks(dev) = %+v, want moved conflicting edge dropped", links)
	}

	links, err = s.GetLinks(ctx, successorID)
	if err != nil {
		t.Fatalf("GetLinks(successor): %v", err)
	}
	if len(links) != 1 {
		t.Fatalf("GetLinks(successor) = %+v, want only the compatible edge carried", links)
	}
	got := links[0]
	if got.SourceID != successorID || got.TargetID != prodID || got.Relation != "supersedes" {
		t.Fatalf("GetLinks(successor) = %+v, want supersedes %s->%s", got, successorID, prodID)
	}
	if math.Abs(float64(got.Strength-0.8)) > 1e-6 {
		t.Errorf("strength = %v, want 0.8", got.Strength)
	}
}

func TestReplaceNonManualCapsRelatedDegreeAfterMovingLinks(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	survivorID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "the survivor reflection fact",
		Source: "reflection", Importance: 0.5, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create survivor: %v", err)
	}
	replacedID, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "the replaced reflection fact",
		Source: "reflection", Importance: 0.5, Tags: []string{},
	})
	if err != nil {
		t.Fatalf("Create replaced: %v", err)
	}

	for i := 0; i < 15; i++ {
		peerID, err := s.Create(ctx, testProject, Memory{
			Category: "fact", Content: fmt.Sprintf("survivor peer %d", i),
			Source: "manual", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create survivor peer: %v", err)
		}
		if err := s.CreateLink(ctx, survivorID, peerID, "related", 0.5, "auto"); err != nil {
			t.Fatalf("CreateLink survivor peer %d: %v", i, err)
		}
	}
	for i := 0; i < 10; i++ {
		peerID, err := s.Create(ctx, testProject, Memory{
			Category: "fact", Content: fmt.Sprintf("replaced peer %d", i),
			Source: "manual", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create replaced peer: %v", err)
		}
		if err := s.CreateLink(ctx, replacedID, peerID, "related", 0.5, "auto"); err != nil {
			t.Fatalf("CreateLink replaced peer %d: %v", i, err)
		}
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "fact", Content: "the survivor reflection fact",
		Importance: 0.5, Tags: []string{}, ReplacesIDs: []string{replacedID},
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}
	if rowExists(t, s, replacedID) {
		t.Fatal("replaced row still exists")
	}
	links, err := s.GetLinks(ctx, survivorID)
	if err != nil {
		t.Fatalf("GetLinks: %v", err)
	}
	if len(links) > MaxRelatedDegree {
		t.Fatalf("survivor has %d related links, want <= %d", len(links), MaxRelatedDegree)
	}
	if len(links) != MaxRelatedDegree {
		t.Fatalf("survivor has %d related links, want %d", len(links), MaxRelatedDegree)
	}
}

func TestReplaceNonManualMovedSupersedeEdgeRecordsHistory(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	mk := func(content string) string {
		id, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: content, Source: "reflection", Importance: 0.5, Tags: []string{}})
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
		if _, err := s.db.ExecContext(ctx, `UPDATE memories SET created_at=?, updated_at=? WHERE id=?`, stamp, stamp, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateLinkJudged(ctx, cID, bID, "supersedes", 0.9, "llm", "2026-02-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{
		{Category: "fact", Content: "alpha relay note", Importance: 0.5, RestatesID: aID, ReplacesIDs: []string{bID}},
		{Category: "fact", Content: "gamma relay note", Importance: 0.5, RestatesID: cID},
	}, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	links, err := s.GetLinks(ctx, aID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].SourceID != cID || links[0].TargetID != aID || links[0].Relation != "supersedes" {
		t.Fatalf("GetLinks(aID) = %+v, want moved supersedes %s->%s", links, cID, aID)
	}

	hist, err := s.MemoryHistory(ctx, aID, 0)
	if err != nil {
		t.Fatal(err)
	}
	hasSupersede := false
	for _, h := range hist {
		if h.Phase == "supersede" && h.RelatedID == cID {
			hasSupersede = true
		}
	}
	if !hasSupersede {
		t.Fatalf("history for moved target missing supersede row for %s->%s: %+v", cID, aID, hist)
	}

	asOf, err := s.MemoriesAsOf(ctx, testProject, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range asOf.Rows {
		if r.ID == aID {
			if r.SupersededBy != cID {
				t.Fatalf("as_of superseded_by = %q, want %q (all=%v)", r.SupersededBy, cID, r.SupersededByAll)
			}
			return
		}
	}
	t.Fatalf("as_of missing row for moved target %s", aID)
}
func memoryIDWithContent(t *testing.T, s *Store, content string) string {
	t.Helper()
	all, err := s.GetAll(context.Background(), testProject, -1)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	for _, m := range all {
		if m.Content == content {
			return m.ID
		}
	}
	t.Fatalf("no memory with content %q", content)
	return ""
}
