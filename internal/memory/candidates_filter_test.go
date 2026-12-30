package memory

import (
	"context"
	"testing"
	"time"
)

// seedNearDuplicatePair writes two rows that share the query terms and one
// created_at, with the higher-importance row ranked first, and links them at
// the near-duplicate threshold. Both rows carry their own category and tier so
// a test can filter for the lower-ranked one.
func seedNearDuplicatePair(t *testing.T, s *Store, content string, high, low Memory) (string, string) {
	t.Helper()
	ctx := context.Background()
	contentStamp := "2026-10-12 12:00:00"
	for _, m := range []*Memory{&low, &high} {
		if m.Content == "" {
			m.Content = content
		}
		if m.Source == "" {
			m.Source = "manual"
		}
	}
	lowID, err := s.Create(ctx, testProject, low)
	if err != nil {
		t.Fatalf("Create low: %v", err)
	}
	highID, err := s.Create(ctx, testProject, high)
	if err != nil {
		t.Fatalf("Create high: %v", err)
	}
	for _, id := range []string{lowID, highID} {
		if _, err := s.db.ExecContext(ctx, `UPDATE memories SET created_at = ? WHERE id = ?`, contentStamp, id); err != nil {
			t.Fatalf("pin created_at for %s: %v", id, err)
		}
	}
	if err := s.CreateLink(ctx, highID, lowID, "related", 0.95, "auto"); err != nil {
		t.Fatalf("CreateLink(related): %v", err)
	}
	return highID, lowID
}

// TestCandidatesCategoryFilterSurvivesNearDuplicateRemoval: a matching row
// linked to a higher-ranked row of another category must not lose to that row
// before the category filter runs. The assembler would otherwise drop the
// non-matching winner and report all_out_of_category with the matching row
// already gone.
func TestCandidatesCategoryFilterSurvivesNearDuplicateRemoval(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	query := "sprocket calibration beta relay"
	highID, lowID := seedNearDuplicatePair(t, s,
		"sprocket calibration beta relay",
		Memory{Category: "fact", Importance: 0.95},
		Memory{Category: "gotcha", Importance: 0.2},
	)
	req := candidateRequest(query, 5, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
	req.Category = "gotcha"
	set, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, lowID) {
		t.Fatalf("candidates = %v, want matching gotcha row %s (the non-matching rank winner %s must not remove it as a near-duplicate)",
			candidateIDs(t, set), lowID, highID)
	}
}

// TestCandidatesCategoryFilterTakesSlotBeforeWindowing: a matching row
// ranked below the requested window still takes a slot, because the filter is
// applied to the fused pool before window selection closes.
func TestCandidatesCategoryFilterTakesSlotBeforeWindowing(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for i := range 5 {
		if _, err := s.Create(ctx, testProject, Memory{
			Category: "fact", Retention: RetentionProject,
			Content:    "sprocket calibration beta relay",
			Source:     "manual",
			Importance: float32(0.9 - float64(i)*0.01),
		}); err != nil {
			t.Fatalf("Create high %d: %v", i, err)
		}
	}
	lowID, err := s.Create(ctx, testProject, Memory{
		Category: "gotcha", Retention: RetentionProject,
		Content: "sprocket calibration beta relay", Source: "manual", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create low: %v", err)
	}
	req := candidateRequest("sprocket calibration beta relay", 3, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
	req.Category = "gotcha"
	set, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, lowID) {
		t.Fatalf("candidates = %v, want matching row %s beyond the unfiltered window", candidateIDs(t, set), lowID)
	}
}

// TestCandidatesRetentionFilterSurvivesNearDuplicateRemoval is the retention
// counterpart: a session-tier row below a higher-ranked project-tier row linked
// as a near-duplicate must reach the assembler's retention filter.
func TestCandidatesRetentionFilterSurvivesNearDuplicateRemoval(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	query := "sprocket calibration beta relay"
	highID, lowID := seedNearDuplicatePair(t, s,
		"sprocket calibration beta relay",
		Memory{Category: "fact", Retention: RetentionProject, Importance: 0.95},
		Memory{Category: "fact", Retention: RetentionSession, Importance: 0.2},
	)
	req := candidateRequest(query, 5, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
	req.Retention = RetentionSession
	set, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, lowID) {
		t.Fatalf("candidates = %v, want matching session-tier row %s (the non-matching rank winner %s must not remove it as a near-duplicate)",
			candidateIDs(t, set), lowID, highID)
	}
}

// TestCandidatesFiltersCategoryAndRetentionBeforeWindowing: a matching row
// ranked below the requested window still takes a slot, because the filter is
// applied to the fused pool before window selection closes.
func TestCandidatesFiltersCategoryAndRetentionBeforeWindowing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*CandidateRequest)
		high   Memory
		low    Memory
	}{
		{
			name:   "category",
			mutate: func(r *CandidateRequest) { r.Category = "gotcha" },
			high:   Memory{Category: "fact", Retention: RetentionProject, Importance: 0.9},
			low:    Memory{Category: "gotcha", Retention: RetentionProject, Importance: 0.1},
		},
		{
			name:   "retention",
			mutate: func(r *CandidateRequest) { r.Retention = RetentionSession },
			high:   Memory{Category: "fact", Retention: RetentionProject, Importance: 0.9},
			low:    Memory{Category: "fact", Retention: RetentionSession, Importance: 0.1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()
			for i := range 10 {
				if _, err := s.Create(ctx, testProject, Memory{
					Category: tc.high.Category, Retention: tc.high.Retention,
					Content:    "sprocket calibration beta relay",
					Source:     "manual",
					Importance: tc.high.Importance - float32(i)*0.01,
				}); err != nil {
					t.Fatalf("Create high %d: %v", i, err)
				}
			}
			lowID, err := s.Create(ctx, testProject, Memory{
				Category: tc.low.Category, Retention: tc.low.Retention,
				Content:    "sprocket calibration beta relay with a longer trailing clause",
				Source:     "manual",
				Importance: tc.low.Importance,
			})
			if err != nil {
				t.Fatalf("Create low: %v", err)
			}
			req := candidateRequest("sprocket calibration beta relay", 1, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
			req.Fetch.FTSTopK = 20
			req.Fetch.VectorTopK = 20
			tc.mutate(&req)
			set, err := s.Candidates(ctx, req)
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			if !containsID(set, lowID) {
				t.Fatalf("candidates = %v, want matching row %s beyond the unfiltered window", candidateIDs(t, set), lowID)
			}
		})
	}
}

// TestCandidatesKeepsMismatchesWhenNoRowMatchesTheFilter is a non-regression
// guard: it passes on origin/main by design and pins that a mismatching row
// still reaches the predicate stage, so the empty reason names the filter.
// Guard test (no red-on-main proof required); the #2461 repro tests cover the
// origin/main dedup-before-filter loss.
func TestCandidatesKeepsMismatchesWhenNoRowMatchesTheFilter(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Retention: RetentionProject,
		Content: "sprocket calibration beta relay", Source: "manual", Importance: 0.7,
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*CandidateRequest)
	}{
		{"category", func(r *CandidateRequest) { r.Category = "gotcha" }},
		{"retention", func(r *CandidateRequest) { r.Retention = RetentionSession }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := candidateRequest("sprocket calibration beta relay", 5, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
			tc.mutate(&req)
			set, err := s.Candidates(ctx, req)
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			if len(set.Rows) == 0 {
				t.Fatal("Candidates returned no rows: a mismatching row must reach the predicate stage so the empty reason names the filter")
			}
		})
	}
}
