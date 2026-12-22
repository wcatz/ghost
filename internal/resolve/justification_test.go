package resolve

// #1389: a deterministic demotion is stamped on the strength of a signal the
// pass read BEFORE its classify call — a live supersedes edge (mechanism 1) or
// a correction memory (mechanism 2). A repair that lands in that window — a
// withdrawal, or the correction being deleted or rewritten — removes the
// signal, and the write must notice, exactly as #1052 does for a rewritten
// target. The refused row is reported in Stale and stays live.

import (
	"context"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// duringClassify runs fn once, inside the classify call, and answers KEEP for
// everything — the classifier standing in for a concurrent writer.
type duringClassify struct {
	fn    func(ctx context.Context) error
	calls int
}

func (c *duringClassify) IsResolvedBatch(ctx context.Context, contents []string) ([]Verdict, error) {
	c.calls++
	if c.fn != nil {
		if err := c.fn(ctx); err != nil {
			return nil, err
		}
	}
	out := make([]Verdict, len(contents))
	for i := range out {
		out[i] = VerdictKeep
	}
	return out, nil
}

func mustCreate(t *testing.T, s *memory.Store, ctx context.Context, project, content string) string {
	t.Helper()
	id, err := s.Create(ctx, project, memory.Memory{Category: "fact", Content: content, Importance: 0.5, Source: "mcp"})
	if err != nil {
		t.Fatalf("Create %q: %v", content, err)
	}
	return id
}

func resolvedAt(t *testing.T, s *memory.Store, ctx context.Context, id string) *string {
	t.Helper()
	rows, err := s.GetByIDs(ctx, []string{id})
	if err != nil || len(rows) != 1 {
		t.Fatalf("GetByIDs: %v (%d rows)", err, len(rows))
	}
	return rows[0].ResolvedAt
}

const bystander = "the migration was shipped in v2 and is closed"

func TestAWithdrawnSupersedesEdgeDoesNotBuryItsTarget(t *testing.T) {
	s, ctx, project := newFreshnessStore(t)
	older := mustCreate(t, s, ctx, project, "the cache layer uses redis for sessions")
	newer := mustCreate(t, s, ctx, project, "the cache layer now uses memcached for sessions")
	mustCreate(t, s, ctx, project, bystander)
	if err := s.CreateLink(ctx, newer, older, "supersedes", 0.9, "llm"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	cls := &duringClassify{fn: func(ctx context.Context) error {
		n, err := s.InvalidateLink(ctx, newer, older, "supersedes")
		if err == nil && n != 1 {
			t.Errorf("withdrew %d edges, want 1", n)
		}
		return err
	}}

	res, _, err := Run(ctx, s, cls, project, true, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cls.calls != 1 {
		t.Fatalf("classifier calls = %d, want 1 (the window under test)", cls.calls)
	}
	if res.Resolved != 0 || res.Stale != 1 {
		t.Errorf("Resolved=%d Stale=%d, want 0 and 1: the edge was withdrawn before the write", res.Resolved, res.Stale)
	}
	if ra := resolvedAt(t, s, ctx, older); ra != nil {
		t.Errorf("older resolved_at = %q, want NULL: nothing holds it down any more", *ra)
	}
}

const correctionText = "CORRECTION/RESOLUTION: the sessions cache fix zephyrone zephyrtwo zephyrthree is already fixed on main"
const claimText = "sessions cache problem zephyrone zephyrtwo zephyrthree was shipped with a bug"

func correctionFixture(t *testing.T) (*memory.Store, context.Context, string, string, string) {
	t.Helper()
	s, db, ctx, project := newFreshnessStoreWithDB(t)
	// Stamp the rows instead of leaving updated_at to datetime('now'), so the
	// correction is newer than the claim on every run regardless of the host
	// clock. The ids sort claim before correction too, so an equal stamp would
	// still make the correction newer.
	const claim, correction = "m-claim-a", "m-claim-b"
	for _, row := range []struct{ id, content, stamp string }{
		{claim, claimText, "2026-09-01 10:00:01"},
		{correction, correctionText, "2026-09-01 10:00:02"},
	} {
		if _, err := s.CreateWithID(ctx, project, row.id, memory.Memory{Category: "fact", Content: row.content, Importance: 0.5, Source: "mcp"}); err != nil {
			t.Fatalf("CreateWithID %s: %v", row.id, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`, row.stamp, row.stamp, row.id); err != nil {
			t.Fatalf("stamp %s at %s: %v", row.id, row.stamp, err)
		}
	}
	bystanderID := mustCreate(t, s, ctx, project, bystander)
	if _, err := db.ExecContext(ctx, `UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`, "2026-09-01 10:00:03", "2026-09-01 10:00:03", bystanderID); err != nil {
		t.Fatalf("stamp bystander at 2026-09-01 10:00:03: %v", err)
	}
	rows, err := s.GetByIDs(ctx, []string{claim, correction})
	if err != nil || len(rows) != 2 {
		t.Fatalf("GetByIDs: %v (%d rows)", err, len(rows))
	}
	byID := make(map[string]memory.Memory, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	if !isOlder(byID[claim], byID[correction]) {
		t.Fatalf("fixture does not pair: claim %s updated_at=%q, correction %s updated_at=%q (the correction must be newer)",
			claim, byID[claim].UpdatedAt, correction, byID[correction].UpdatedAt)
	}
	return s, ctx, project, claim, correction
}

func TestACorrectionDeletedDuringClassifyDoesNotBuryItsTarget(t *testing.T) {
	s, ctx, project, claim, correction := correctionFixture(t)
	cls := &duringClassify{fn: func(ctx context.Context) error { return s.Delete(ctx, correction) }}
	res, _, err := Run(ctx, s, cls, project, true, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Corrected != 1 {
		t.Fatalf("Corrected = %d, want 1 (the fixture must pair); result=%+v", res.Corrected, res)
	}
	if res.Resolved != 0 || res.Stale != 1 {
		t.Errorf("Resolved=%d Stale=%d, want 0 and 1: the correction was deleted before the write", res.Resolved, res.Stale)
	}
	if ra := resolvedAt(t, s, ctx, claim); ra != nil {
		t.Errorf("claim resolved_at = %q, want NULL", *ra)
	}
}
