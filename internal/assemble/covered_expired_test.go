package assemble

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestCoveredBesideExpiredDoesNotClaimEveryCandidate: the passive fetch removes
// an expired row before the assembler sees it, so a bucket holding one beside a
// covered row cannot say every candidate restates a rule.
func TestCoveredBesideExpiredDoesNotClaimEveryCandidate(t *testing.T) {
	ctx := context.Background()
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := memory.NewStore(db, nil)
	if err := s.EnsureProject(ctx, "proj", "/src/proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	past := "2001-01-01 00:00:00"
	for _, m := range []memory.Memory{
		{Content: "production schema changes require explicit approval"},
		{Content: "the old endpoint answers on the legacy port", ValidUntil: &past},
	} {
		m.Category, m.Source, m.Importance = "fact", "manual", 0.7
		if _, err := s.Create(ctx, "proj", m); err != nil {
			t.Fatalf("Create(%q): %v", m.Content, err)
		}
	}

	req := passiveRequest()
	req.Now = time.Now().UTC()
	req.Budget.Slices = []Slice{{
		Bucket: "proj", MaxItems: 3, OverFetch: 16, Order: memory.OrderDecay,
	}}
	req.Covered = func(memory.Candidate) bool { return true }
	res := run(t, s, req)

	if res.Outcome != OutcomeEmpty || res.Reason != ReasonHostInstructions {
		t.Fatalf("outcome, reason = %q, %q, want %q, %q", res.Outcome, res.Reason, OutcomeEmpty, ReasonHostInstructions)
	}
	for name, text := range map[string]string{
		"Abstention": res.Abstention,
		"Response":   res.Response,
		"EmptyNote":  EmptyNote(res),
	} {
		if strings.Contains(text, "Every candidate") || !strings.Contains(text, "Some candidates") {
			t.Errorf("%s = %q, want the mixed host-instruction sentence", name, text)
		}
	}
}

// TestCoveredQueryDoesNotClaimEveryCandidate: a query retrieval counts expired
// matches only when a leg returns nothing, so it cannot rule one out beside a
// covered row.
func TestCoveredQueryDoesNotClaimEveryCandidate(t *testing.T) {
	ctx := context.Background()
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := memory.NewStore(db, nil)
	if err := s.EnsureProject(ctx, "proj", "/src/proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	past := "2001-01-01 00:00:00"
	for _, m := range []memory.Memory{
		{Content: "schema changes require explicit approval"},
		{Content: "schema changes used to be applied by hand", ValidUntil: &past},
	} {
		m.Category, m.Source, m.Importance = "fact", "manual", 0.7
		if _, err := s.Create(ctx, "proj", m); err != nil {
			t.Fatalf("Create(%q): %v", m.Content, err)
		}
	}

	req := baseRequest()
	req.Query = "schema changes"
	req.Now = time.Now().UTC()
	req.Covered = func(memory.Candidate) bool { return true }
	res := run(t, s, req)

	if res.Outcome != OutcomeEmpty || res.Reason != ReasonHostInstructions {
		t.Fatalf("outcome, reason = %q, %q, want %q, %q", res.Outcome, res.Reason, OutcomeEmpty, ReasonHostInstructions)
	}
	if strings.Contains(res.Response, "Every candidate") {
		t.Errorf("Response = %q, want the mixed host-instruction sentence", res.Response)
	}
}
