package memory

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestCandidatesPassiveRefillKeepsARuleRowTheFloorRanksAhead: a rule row that
// restates a dropped fact holds a floor slot ahead of it inside one window, so
// it is shown on either side of the window edge.
func TestCandidatesPassiveRefillKeepsARuleRowTheFloorRanksAhead(t *testing.T) {
	for name, imp := range map[string]float64{"inside the window": 0.9455, "past the edge": 0.7995} {
		t.Run(name, func(t *testing.T) {
			st := newPassiveRefillStore(t)
			for i := 0; i < 15; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("clu%02d", i), "fact", 0.950-float64(i)*0.001, false)
				if i > 0 {
					passiveLink1(t, st, fmt.Sprintf("clu%02d", i), "clu00", "duplicate", 1)
				}
			}
			insertPassiveRefillRow(t, st, "late", "preference", imp, false)
			for i := 0; i < 30; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("fill%02d", i), "fact", 0.80-float64(i)*0.001, false)
			}
			passiveLink1(t, st, "late", "clu07", "duplicate", 1)

			set := passiveSet(t, st, passiveRefillPolicy())
			if got := passiveIDs(set); len(got) == 0 || got[0] != "late" {
				t.Errorf("late must be shown first: %v, dropped %v", got, passiveLost(set))
			}
		})
	}
}

// TestCandidatesPassiveRefillKeepsARowRankedAboveASupersededRow: a superseded
// row sinks below every current row inside one window, so a row restating it is
// shown on either side of the window edge.
func TestCandidatesPassiveRefillKeepsARowRankedAboveASupersededRow(t *testing.T) {
	for name, imp := range map[string]float64{"inside the window": 0.965, "just past the edge": 0.8875} {
		t.Run(name, func(t *testing.T) {
			st := newPassiveRefillStore(t)
			insertPassiveRefillRow(t, st, "old", "fact", 0.99, false)
			insertPassiveRefillRow(t, st, "twin", "fact", 0.98, false)
			insertPassiveRefillRow(t, st, "new", "fact", 0.97, false)
			insertPassiveRefillRow(t, st, "late", "fact", imp, false)
			for i := 0; i < 30; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.90-float64(i)*0.001, false)
			}
			passiveLink1(t, st, "new", "old", "supersedes", 1)
			passiveLink1(t, st, "twin", "old", "duplicate", 1)
			passiveLink1(t, st, "late", "old", "duplicate", 1)
			pol := passiveRefillPolicy()
			pol.ItemCap = pol.OverFetch

			set := passiveSet(t, st, pol)
			if got := passiveLost(set); !slices.Equal(got, []string{"old"}) {
				t.Errorf("DroppedLosers = %v, want [old]", got)
			}
			if !slices.Contains(passiveIDs(set), "late") {
				t.Errorf("late ranks above the superseded row and must be shown: %v", passiveIDs(set))
			}
		})
	}
}

type recordingQueryer struct {
	db    *sql.DB
	query *string
	args  *[]any
}

func (r recordingQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	*r.query, *r.args = query, args
	return r.db.QueryContext(ctx, query, args...)
}

func (r recordingQueryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return r.db.QueryRowContext(ctx, query, args...)
}

// TestPassiveReplacementsLookupSeeksByID: the superseder lookup is driven by the
// ids the links name, never by a walk of the bucket.
func TestPassiveReplacementsLookupSeeksByID(t *testing.T) {
	for name, includeGlobal := range map[string]bool{"one bucket": false, "with global": true} {
		t.Run(name, func(t *testing.T) {
			st := newPassiveRefillStore(t)
			cols, err := passiveColumnsFor(st)
			if err != nil {
				t.Fatalf("passiveColumnsFor: %v", err)
			}
			var query string
			var args []any
			st.snapshot = recordingQueryer{db: st.db, query: &query, args: &args}
			pol := passiveRefillPolicy()
			if includeGlobal {
				pol.Bucket, pol.IncludeGlobal = "proj", true
			}
			pinned := []Memory{{ID: "pin", Pinned: true}}
			if _, err := st.passiveReplacementsOfPinned(context.Background(), passiveRequest("proj", pol), pol, cols, pinned, nil); err != nil {
				t.Fatalf("passiveReplacementsOfPinned: %v", err)
			}
			rows, err := st.db.Query("EXPLAIN QUERY PLAN "+query, args...)
			if err != nil {
				t.Fatalf("explain: %v", err)
			}
			defer func() { _ = rows.Close() }()
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatalf("scan plan: %v", err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("plan rows: %v", err)
			}
			got := strings.Join(plan, "\n")
			if !strings.Contains(got, "SEARCH memories USING INDEX sqlite_autoindex_memories_1 (id=?)") {
				t.Errorf("plan does not seek memories by id:\n%s", got)
			}
		})
	}
}
