package memory

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"
)

type countingQueryer struct {
	db *sql.DB
	n  *int
}

func (c countingQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	*c.n++
	return c.db.QueryContext(ctx, query, args...)
}

func (c countingQueryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	*c.n++
	return c.db.QueryRowContext(ctx, query, args...)
}

func linkDuplicate(t *testing.T, st *Store, source, target string) {
	t.Helper()
	if err := st.CreateLink(context.Background(), source, target, "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink %s -> %s: %v", source, target, err)
	}
}

// TestCandidatesPassiveRefillQueriesDoNotGrowWithRounds: duplicates of one hub
// enter the window one at a time, so every extra one costs a refill round. The
// statements issued must not grow with them.
func TestCandidatesPassiveRefillQueriesDoNotGrowWithRounds(t *testing.T) {
	queries := func(dups int) int {
		st := newPassiveRefillStore(t)
		insertPassiveRefillRow(t, st, "hub", "preference", 0.99, false)
		for i := 0; i < 14; i++ {
			insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.95-float64(i)*0.001, false)
		}
		for i := 0; i < dups; i++ {
			id := fmt.Sprintf("dup%03d", i)
			insertPassiveRefillRow(t, st, id, "preference", 0.80-float64(i)*0.001, false)
			linkDuplicate(t, st, id, "hub")
		}
		for i := 0; i < 40; i++ {
			insertPassiveRefillRow(t, st, fmt.Sprintf("tail%02d", i), "fact", 0.30-float64(i)*0.001, false)
		}
		n := 0
		st.snapshot = countingQueryer{db: st.db, n: &n}
		set, err := st.candidatesPassive(context.Background(), passiveRequest("proj", passiveRefillPolicy()), &CandidateSet{})
		if err != nil {
			t.Fatalf("candidatesPassive: %v", err)
		}
		if len(set.DroppedLosers) != dups {
			t.Fatalf("DroppedLosers = %d, want %d", len(set.DroppedLosers), dups)
		}
		return n
	}
	if few, many := queries(5), queries(100); few != many {
		t.Errorf("queries = %d for 5 duplicates and %d for 100, want the same", few, many)
	}
}

// TestCandidatesPassiveRefillDropsARestatementOfADroppedRow: a duplicate chain
// straddles the window edge. A row entering on refill restates a row that was
// already dropped, so it is dropped too, as it would be inside one window.
func TestCandidatesPassiveRefillDropsARestatementOfADroppedRow(t *testing.T) {
	st := newPassiveRefillStore(t)
	for i := 0; i < 20; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("c%02d", i), "fact", 0.95-float64(i)*0.001, false)
		if i > 0 {
			linkDuplicate(t, st, fmt.Sprintf("c%02d", i), fmt.Sprintf("c%02d", i-1))
		}
	}
	for i := 0; i < 40; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("pref%02d", i), "preference", 0.50-float64(i)*0.001, false)
	}
	set, err := st.Candidates(context.Background(), passiveRequest("proj", passiveRefillPolicy()))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	for _, id := range passiveIDs(set) {
		if id != "c00" && id[0] == 'c' {
			t.Errorf("%s restates a dropped row and is still shown: %v", id, passiveIDs(set))
		}
	}
	if len(set.DroppedLosers) != 19 {
		t.Errorf("DroppedLosers = %d, want c01..c19", len(set.DroppedLosers))
	}
}

// TestCandidatesPassiveRefillKeepsAProtectedRestatement: an entering restatement
// stays when it contradicts a shown or a dropped row, when its scope conflicts
// with the dropped row it restates, when it is keep-forever, and when it replaces
// that row.
func TestCandidatesPassiveRefillKeepsAProtectedRestatement(t *testing.T) {
	for _, name := range []string{"contradicts", "contradicts a dropped row", "scope conflict", "keep-forever", "replacement"} {
		t.Run(name, func(t *testing.T) {
			st := newPassiveRefillStore(t)
			for i := 0; i < 16; i++ {
				insertPassiveRefillRow(t, st, fmt.Sprintf("c%02d", i), "fact", 0.95-float64(i)*0.001, false)
				if i > 0 {
					linkDuplicate(t, st, fmt.Sprintf("c%02d", i), "c00")
				}
			}
			insertPassiveRefillRow(t, st, "late", "fact", 0.70, false)
			insertPassiveRefillRow(t, st, "other", "fact", 0.60, false)
			linkDuplicate(t, st, "late", "c15")
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := st.db.Exec(query, args...); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
			}
			contradicts := func(target string) {
				t.Helper()
				if err := st.CreateLink(context.Background(), "late", target, "contradicts", 1, "manual"); err != nil {
					t.Fatalf("CreateLink: %v", err)
				}
			}
			switch name {
			case "contradicts":
				contradicts("other")
			case "contradicts a dropped row":
				contradicts("c03")
			case "scope conflict":
				exec("UPDATE memories SET scope = ? WHERE id = 'late'", `{"os":"linux"}`)
				exec("UPDATE memories SET scope = ? WHERE id = 'c15'", `{"os":"darwin"}`)
			case "keep-forever":
				exec("UPDATE memories SET retention = ? WHERE id = 'late'", RetentionPersistent)
			case "replacement":
				exec("UPDATE memories SET content = ? WHERE id = 'c15'", demotePgxV4)
				exec("UPDATE memories SET content = ?, created_at = '2026-01-03 00:00:00' WHERE id = 'late'", demotePgxV5)
			}
			set, err := st.Candidates(context.Background(), passiveRequest("proj", passiveRefillPolicy()))
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			if !slices.Contains(passiveIDs(set), "late") {
				t.Errorf("late is protected and must be shown: %v", passiveIDs(set))
			}
		})
	}
}

// TestCandidatesPassiveDropsANearDuplicateOutsideTheSelectionPool: a window
// wider than the two-pass pool leaves rows outside the pool, and one of them
// that restates a chosen row is dropped like any other.
func TestCandidatesPassiveDropsANearDuplicateOutsideTheSelectionPool(t *testing.T) {
	st := newPassiveRefillStore(t)
	for i := 0; i < 8; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("r%d", i), "preference", 0.90-float64(i)*0.001, false)
	}
	linkDuplicate(t, st, "r7", "r0")
	pol := passiveRefillPolicy()
	pol.OverFetch, pol.ItemCap, pol.BehaviorFloor = 8, 2, 1
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if slices.Contains(passiveIDs(set), "r7") {
		t.Errorf("r7 is outside the pool and restates r0, want it dropped: %v", passiveIDs(set))
	}
	if len(set.DroppedLosers) != 1 || set.DroppedLosers[0].ID != "r7" {
		t.Errorf("DroppedLosers = %+v, want only r7", set.DroppedLosers)
	}
}
