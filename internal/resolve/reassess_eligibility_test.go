package resolve

import (
	"context"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestReassessRechecksEligibilityAtClearTime drives the issue's exact sequence:
// a row is in the resolved pool, then the classifier recategorizes it into a
// standing category or promotes it to the persistent tier while judging it.
// ClearResolved must re-check both predicates at write time, leave resolved_at
// stamped, and not count the row as cleared.
func TestReassessRechecksEligibilityAtClearTime(t *testing.T) {
	cases := []struct {
		name   string
		mutate string
		check  func(t *testing.T, m memory.Memory)
	}{
		{
			name:   "persistent_tier",
			mutate: `UPDATE memories SET retention = 'persistent', expires_at = NULL WHERE id = ?`,
			check: func(t *testing.T, m memory.Memory) {
				if m.Retention != memory.RetentionPersistent {
					t.Errorf("retention = %q, want %q", m.Retention, memory.RetentionPersistent)
				}
			},
		},
		{
			name:   "standing_category",
			mutate: `UPDATE memories SET category = 'convention' WHERE id = ?`,
			check: func(t *testing.T, m memory.Memory) {
				if m.Category != "convention" {
					t.Errorf("category = %q, want convention", m.Category)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, db, ctx, project := newFreshnessStoreWithDB(t)
			id := mustCreate(t, s, ctx, project, "the migration was shipped in v2 and is closed")
			if n, err := s.SetResolved(ctx, []string{id}); err != nil || n != 1 {
				t.Fatalf("SetResolved = (%d, %v), want (1, nil)", n, err)
			}
			cls := &duringClassify{fn: func(ctx context.Context) error {
				_, err := db.ExecContext(ctx, tc.mutate, id)
				return err
			}}

			res, reKept, err := Reassess(ctx, s, cls, project, true, Scope{}, nil)
			if err != nil {
				t.Fatalf("Reassess: %v", err)
			}
			if cls.calls != 1 {
				t.Fatalf("classifier calls = %d, want 1", cls.calls)
			}
			if res.Pool != 1 {
				t.Errorf("Pool = %d, want 1", res.Pool)
			}
			if res.Cleared != 0 {
				t.Errorf("Cleared = %d, want 0: the row left the repair pool during classification", res.Cleared)
			}
			if res.ReKept != 0 || len(reKept) != 0 {
				t.Errorf("ReKept=%d len(reKept)=%d, want 0: a row not actually cleared must not be reported as cleared", res.ReKept, len(reKept))
			}
			rows, err := s.GetByIDs(ctx, []string{id})
			if err != nil || len(rows) != 1 {
				t.Fatalf("GetByIDs: %v (%d rows)", err, len(rows))
			}
			if rows[0].ResolvedAt == nil {
				t.Error("resolved_at = NULL, want it still stamped: a standing or persistent row must not return to ranked injection")
			}
			tc.check(t, rows[0])
		})
	}
}
