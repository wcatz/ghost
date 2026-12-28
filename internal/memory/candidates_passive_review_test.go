package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func markPassiveFractionalFuture(t *testing.T, st *Store, id string) {
	t.Helper()
	stamp := "2026-02-01 00:00:00.5"
	setRawValidity(t, st, context.Background(), id, &stamp, nil, nil)
}

// TestCandidatesPassiveRefillCountsEligibleRowsForCap: the SQL validity
// predicate admits a fractional valid_from just after the bound second, so Go
// withholds that row. The withheld rows must not count toward the section cap
// when the refill decides whether a drop left the section short.
func TestCandidatesPassiveRefillCountsEligibleRowsForCap(t *testing.T) {
	st := newPassiveRefillStore(t)
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("with%02d", i)
		insertPassiveRefillRow(t, st, id, "fact", 0.99-float64(i)*0.001, false)
		markPassiveFractionalFuture(t, st, id)
	}
	insertPassiveRefillRow(t, st, "keep", "fact", 0.90, false)
	insertPassiveRefillRow(t, st, "lose", "fact", 0.895, false)
	for i := 0; i < 6; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.89-float64(i)*0.001, false)
	}
	insertPassiveRefillRow(t, st, "deep", "fact", 0.10, false)
	passiveLink1(t, st, "lose", "keep", "duplicate", 1)

	set := passiveSet(t, st, passiveRefillPolicy())
	if !slices.Contains(passiveIDs(set), "deep") {
		t.Errorf("deep must refill the slot left short after the withheld rows are excluded: %v", passiveIDs(set))
	}
}

// TestCandidatesPassiveRefillCountsEligibleRowsForFloor: a withheld behavioral
// row must not count toward the behavioral floor that decides whether a dropped
// behavioral row triggers a refill.
func TestCandidatesPassiveRefillCountsEligibleRowsForFloor(t *testing.T) {
	st := newPassiveRefillStore(t)
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("with%02d", i)
		insertPassiveRefillRow(t, st, id, "preference", 0.99-float64(i)*0.001, false)
		markPassiveFractionalFuture(t, st, id)
	}
	for i := 0; i < 5; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("beh%02d", i), "preference", 0.90-float64(i)*0.001, false)
	}
	for i := 0; i < 7; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.80-float64(i)*0.001, false)
	}
	insertPassiveRefillRow(t, st, "deep0", "preference", 0.10, false)
	insertPassiveRefillRow(t, st, "deep1", "preference", 0.09, false)
	passiveLink1(t, st, "beh01", "beh00", "duplicate", 1)

	set := passiveSet(t, st, passiveRefillPolicy())
	if !slices.Contains(passiveIDs(set), "deep0") {
		t.Errorf("deep0 must refill the behavioral floor slot once withheld rows are excluded: %v", passiveIDs(set))
	}
}

func insertPassiveScopedRow(t *testing.T, st *Store, id string, scope string, imp float64, pinned bool) {
	t.Helper()
	if _, err := st.db.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, pinned, scope, created_at, updated_at)
		VALUES (?, '_global', 'fact', ?, 'manual', ?, ?, ?, '2026-01-02 00:00:00', '2026-01-02 00:00:00')`,
		id, "content for "+id, imp, pinned, scope,
	); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}

func scopedPassiveReplacements(t *testing.T, st *Store, scope map[string]string) []Memory {
	t.Helper()
	raw, err := json.Marshal(scope)
	if err != nil {
		t.Fatalf("marshal scope: %v", err)
	}
	insertPassiveScopedRow(t, st, "pin", string(raw), 0.90, true)
	insertPassiveScopedRow(t, st, "new", string(raw), 0.80, false)
	passiveLink1(t, st, "new", "pin", "supersedes", 1)

	cols, err := passiveColumnsFor(st)
	if err != nil {
		t.Fatalf("passiveColumnsFor: %v", err)
	}
	pol := passiveRefillPolicy()
	req := passiveRequest("proj", pol)
	req.Scope = scope
	got, err := st.passiveReplacementsOfPinned(context.Background(), req, pol, cols, []Memory{{ID: "pin", Pinned: true}}, nil)
	if err != nil {
		t.Fatalf("passiveReplacementsOfPinned: %v", err)
	}
	return got
}

// TestPassiveReplacementsKeepsScopeValueLiteralIntact: the project de-indexing
// must not rewrite a scope value that contains the project predicate text.
func TestPassiveReplacementsKeepsScopeValueLiteralIntact(t *testing.T) {
	st := newPassiveRefillStore(t)
	got := scopedPassiveReplacements(t, st, map[string]string{"stage": "prod project_id = x"})
	if !slices.Contains(idsOfMemories(got), "new") {
		t.Errorf("replacement with a matching scope value was dropped: %v", idsOfMemories(got))
	}
}

// TestPassiveReplacementsKeepsScopeKeyLiteralIntact: a conflicting scope value
// must still be excluded when the scope key contains the project predicate text.
func TestPassiveReplacementsKeepsScopeKeyLiteralIntact(t *testing.T) {
	st := newPassiveRefillStore(t)
	scope := map[string]string{"stage project_id = x": "prod"}
	raw, err := json.Marshal(map[string]string{"stage project_id = x": "dev"})
	if err != nil {
		t.Fatalf("marshal scope: %v", err)
	}
	insertPassiveScopedRow(t, st, "pin", string(raw), 0.90, true)
	insertPassiveScopedRow(t, st, "new", string(raw), 0.80, false)
	passiveLink1(t, st, "new", "pin", "supersedes", 1)

	cols, err := passiveColumnsFor(st)
	if err != nil {
		t.Fatalf("passiveColumnsFor: %v", err)
	}
	pol := passiveRefillPolicy()
	req := passiveRequest("proj", pol)
	req.Scope = scope
	got, err := st.passiveReplacementsOfPinned(context.Background(), req, pol, cols, []Memory{{ID: "pin", Pinned: true}}, nil)
	if err != nil {
		t.Fatalf("passiveReplacementsOfPinned: %v", err)
	}
	if slices.Contains(idsOfMemories(got), "new") {
		t.Errorf("replacement with a conflicting scope must be excluded, got %v", idsOfMemories(got))
	}
}

type failNthReplacementQueryer struct {
	db           *sql.DB
	replacements int
	failOn       int
}

func isReplacementLookup(query string) bool {
	return strings.Contains(query, "FROM memories WHERE") &&
		strings.Contains(query, "SELECT source_id FROM memory_links WHERE relation = 'supersedes'")
}

func (q *failNthReplacementQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if isReplacementLookup(query) {
		q.replacements++
		if q.replacements == q.failOn {
			return nil, errors.New("injected replacement lookup failure")
		}
	}
	return q.db.QueryContext(ctx, query, args...)
}

func (q *failNthReplacementQueryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return q.db.QueryRowContext(ctx, query, args...)
}

// TestCandidatesPassiveRefillRecordsALoserFromTheInitialReplacementsLookup:
// the widened superseder lookup can fail after the initial one succeeded, so
// an initial loser from that lookup is absent from the widened read. Recording
// it must keep its row and its supersede edge instead of indexing a zero value.
func TestCandidatesPassiveRefillRecordsALoserFromTheInitialReplacementsLookup(t *testing.T) {
	st := newPassiveRefillStore(t)
	insertPassiveRefillRow(t, st, "pin", "fact", 0.99, true)
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 220; i++ {
		id := fmt.Sprintf("fill%03d", i)
		if _, err := tx.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, '_global', 'fact', ?, 'manual', ?, 0, '2026-01-02 00:00:00', '2026-01-02 00:00:00')`,
			id, "content for "+id, 0.90-float64(i)*0.001,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	if _, err := tx.Exec(`
		INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
		VALUES ('repl', '_global', 'fact', 'content for repl', 'manual', 0.01, 0, '2026-01-02 00:00:00', '2026-01-02 00:00:00')`,
	); err != nil {
		t.Fatalf("insert repl: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	passiveLink1(t, st, "repl", "fill000", "duplicate", 1)
	passiveLink1(t, st, "repl", "pin", "duplicate", 1)
	passiveLink1(t, st, "repl", "pin", "supersedes", 1)

	pol := passiveRefillPolicy()
	pol.ItemCap = pol.OverFetch + 1
	q := &failNthReplacementQueryer{db: st.db, failOn: 2}
	st.snapshot = q
	set, err := st.candidatesPassive(context.Background(), passiveRequest("proj", pol), &CandidateSet{})
	if err != nil {
		t.Fatalf("candidatesPassive: %v", err)
	}
	if q.replacements < 2 {
		t.Fatalf("replacement lookup ran %d times, want the widened lookup to run and fail", q.replacements)
	}
	var pin *Candidate
	for i := range set.Rows {
		if set.Rows[i].ID == "pin" {
			pin = &set.Rows[i]
			break
		}
	}
	if pin == nil {
		t.Fatalf("pin is absent: %v", passiveIDs(set))
	}
	if !slices.Contains(pin.SupersededBy, "repl") {
		t.Errorf("pin.SupersededBy = %v, want it to name the dropped initial replacement repl", pin.SupersededBy)
	}
}
