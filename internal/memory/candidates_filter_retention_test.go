package memory

import (
	"context"
	"testing"
	"time"
)

// TestCandidatesRetentionFilterTakesSlotBeforeWindowing is the retention
// counterpart of TestCandidatesCategoryFilterTakesSlotBeforeWindowing.
func TestCandidatesRetentionFilterTakesSlotBeforeWindowing(t *testing.T) {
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
		Category: "fact", Retention: RetentionSession,
		Content: "sprocket calibration beta relay", Source: "manual", Importance: 0.5,
	})
	if err != nil {
		t.Fatalf("Create low: %v", err)
	}
	req := candidateRequest("sprocket calibration beta relay", 3, time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC))
	req.Retention = RetentionSession
	set, err := s.Candidates(ctx, req)
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsID(set, lowID) {
		t.Fatalf("candidates = %v, want matching row %s beyond the unfiltered window", candidateIDs(t, set), lowID)
	}
}
