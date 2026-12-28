package memory

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

func passiveLink1(t *testing.T, st *Store, from, to, relation string, strength float32) {
	t.Helper()
	if err := st.CreateLink(context.Background(), from, to, relation, strength, "manual"); err != nil {
		t.Fatalf("CreateLink %s %s %s: %v", from, relation, to, err)
	}
}

func passiveSet(t *testing.T, st *Store, pol SlicePolicy) *CandidateSet {
	t.Helper()
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	return set
}

func passiveLost(set *CandidateSet) []string {
	out := make([]string, len(set.DroppedLosers))
	for i, l := range set.DroppedLosers {
		out[i] = l.ID
	}
	slices.Sort(out)
	return out
}

// TestCandidatesPassiveRefillKeepsTheSupersederOfAPinnedRow: the superseder of
// a pinned row ranks below the over-fetch, and a duplicate forces a refill. It
// is still returned, ahead of the row it replaced.
func TestCandidatesPassiveRefillKeepsTheSupersederOfAPinnedRow(t *testing.T) {
	st := newPassiveRefillStore(t)
	insertPassiveRefillRow(t, st, "pin", "fact", 0.99, true)
	for i := 0; i < 30; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.90-float64(i)*0.001, false)
	}
	insertPassiveRefillRow(t, st, "newer", "fact", 0.10, false)
	passiveLink1(t, st, "newer", "pin", "supersedes", 1)
	passiveLink1(t, st, "fact01", "fact00", "duplicate", 1)
	pol := passiveRefillPolicy()
	pol.ItemCap = pol.OverFetch + 1

	set := passiveSet(t, st, pol)
	if got := passiveLost(set); !slices.Equal(got, []string{"fact01"}) {
		t.Fatalf("DroppedLosers = %v, want [fact01]", got)
	}
	got := passiveIDs(set)
	if !slices.Contains(got, "fact15") {
		t.Fatalf("the window was not refilled: %v", got)
	}
	newer, pin := slices.Index(got, "newer"), slices.Index(got, "pin")
	if newer < 0 || newer > pin {
		t.Errorf("newer must be returned ahead of pin: %v", got)
	}
}

// TestCandidatesPassiveRelatedLinkDropsOnlyAtTheThreshold: in a `_global`
// window a `related` edge removes a row only when it reaches the threshold.
func TestCandidatesPassiveRelatedLinkDropsOnlyAtTheThreshold(t *testing.T) {
	for _, tc := range []struct {
		strength float32
		lost     []string
	}{{0.50, []string{}}, {0.90, []string{"b"}}} {
		t.Run(fmt.Sprint(tc.strength), func(t *testing.T) {
			st := newPassiveRefillStore(t)
			insertPassiveRefillRow(t, st, "a", "fact", 0.90, false)
			insertPassiveRefillRow(t, st, "b", "fact", 0.80, false)
			passiveLink1(t, st, "b", "a", "related", tc.strength)
			if got := passiveLost(passiveSet(t, st, passiveRefillPolicy())); !slices.Equal(got, tc.lost) {
				t.Errorf("DroppedLosers = %v, want %v", got, tc.lost)
			}
		})
	}
}

// TestCandidatesPassiveKeepForeverRowRankedLowerWins: when the lower-ranked end
// of a duplicate pair is keep-forever, the other end is the one removed.
func TestCandidatesPassiveKeepForeverRowRankedLowerWins(t *testing.T) {
	st := newPassiveRefillStore(t)
	insertPassiveRefillRow(t, st, "high", "fact", 0.90, false)
	insertPassiveRefillRow(t, st, "kept", "fact", 0.50, false)
	if _, err := st.db.Exec("UPDATE memories SET retention = ? WHERE id = 'kept'", RetentionPersistent); err != nil {
		t.Fatalf("retention: %v", err)
	}
	passiveLink1(t, st, "kept", "high", "duplicate", 1)
	if got := passiveLost(passiveSet(t, st, passiveRefillPolicy())); !slices.Equal(got, []string{"high"}) {
		t.Errorf("DroppedLosers = %v, want [high]", got)
	}
}

// TestCandidatesPassiveRefillNeverDropsARowTheDroppedRowLostTo: a superseded
// row sinks below its duplicate and loses to it. The refill round must not then
// drop the duplicate for restating the row that lost to it.
func TestCandidatesPassiveRefillNeverDropsARowTheDroppedRowLostTo(t *testing.T) {
	st := newPassiveRefillStore(t)
	insertPassiveRefillRow(t, st, "old", "fact", 0.99, false)
	insertPassiveRefillRow(t, st, "twin", "fact", 0.98, false)
	insertPassiveRefillRow(t, st, "new", "fact", 0.97, false)
	for i := 0; i < 30; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.90-float64(i)*0.001, false)
	}
	passiveLink1(t, st, "new", "old", "supersedes", 1)
	passiveLink1(t, st, "twin", "old", "duplicate", 1)
	pol := passiveRefillPolicy()
	pol.ItemCap = pol.OverFetch

	set := passiveSet(t, st, pol)
	if got := passiveLost(set); !slices.Equal(got, []string{"old"}) {
		t.Errorf("DroppedLosers = %v, want [old]", got)
	}
	if !slices.Contains(passiveIDs(set), "twin") {
		t.Errorf("twin won the pair and must be shown: %v", passiveIDs(set))
	}
}

// TestCandidatesPassiveRefillKeepsARowRankedAboveTheDroppedRowItRestates: a
// superseder of a pinned row is judged early from far down the read and loses
// to the pin. A row entering on refill ranks above it, so it does not lose to
// it.
func TestCandidatesPassiveRefillKeepsARowRankedAboveTheDroppedRowItRestates(t *testing.T) {
	st := newPassiveRefillStore(t)
	insertPassiveRefillRow(t, st, "pin", "fact", 0.99, true)
	for i := 0; i < 30; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.90-float64(i)*0.001, false)
	}
	insertPassiveRefillRow(t, st, "newer", "fact", 0.10, false)
	passiveLink1(t, st, "newer", "pin", "supersedes", 1)
	passiveLink1(t, st, "newer", "pin", "duplicate", 1)
	passiveLink1(t, st, "fact01", "fact00", "duplicate", 1)
	passiveLink1(t, st, "fact15", "newer", "duplicate", 1)
	pol := passiveRefillPolicy()
	pol.ItemCap = pol.OverFetch + 1

	set := passiveSet(t, st, pol)
	if got := passiveLost(set); !slices.Equal(got, []string{"fact01", "newer"}) {
		t.Errorf("DroppedLosers = %v, want [fact01 newer]", got)
	}
	if !slices.Contains(passiveIDs(set), "fact15") {
		t.Errorf("fact15 ranks above the dropped row and must be shown: %v", passiveIDs(set))
	}
}

// TestCandidatesPassiveRefillKeepsTheWinnerTheFloorNoLongerLifts: an old gotcha
// holds a floor slot in the first window and beats the fact it duplicates. The
// refilled rules outscore it, so in one window holding them all it would rank
// below that fact. It must not then lose to the row that lost to it, which
// would remove both.
func TestCandidatesPassiveRefillKeepsTheWinnerTheFloorNoLongerLifts(t *testing.T) {
	st := newPassiveRefillStore(t)
	insertPassiveRefillRow(t, st, "clu00", "fact", 0.99, false)
	for i := 1; i < 14; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("clu%02d", i), "fact", 0.98-float64(i)*0.001, false)
		passiveLink1(t, st, fmt.Sprintf("clu%02d", i), "clu00", "duplicate", 1)
	}
	insertPassiveRefillRow(t, st, "twin", "fact", 0.951, false)
	insertPassiveRefillRow(t, st, "oldrule", "gotcha", 0.95, false)
	if _, err := st.db.Exec(`UPDATE memories SET created_at = '2020-01-02 00:00:00' WHERE id = 'oldrule'`); err != nil {
		t.Fatalf("age oldrule: %v", err)
	}
	for i := 0; i < 30; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("pref%02d", i), "preference", 0.80-float64(i)*0.001, false)
	}
	passiveLink1(t, st, "twin", "oldrule", "duplicate", 1)

	set := passiveSet(t, st, passiveRefillPolicy())
	if got := passiveLost(set); !slices.Contains(got, "twin") || slices.Contains(got, "oldrule") {
		t.Errorf("DroppedLosers = %v, want twin and not oldrule", got)
	}
	if !slices.Contains(passiveIDs(set), "oldrule") {
		t.Errorf("oldrule won the pair and must be shown: %v", passiveIDs(set))
	}
}

// TestCandidatesPassiveDoesNotRefillForTheFloorWhenNoRuleRowWasDropped: the
// window keeps enough rows for the section and has fewer rule rows than the
// floor, but the drop removed only a fact, so the rule row just past the window
// is not brought in.
func TestCandidatesPassiveDoesNotRefillForTheFloorWhenNoRuleRowWasDropped(t *testing.T) {
	st := newPassiveRefillStore(t)
	for i := 0; i < 14; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("fact%02d", i), "fact", 0.95-float64(i)*0.001, false)
	}
	for i := 0; i < 2; i++ {
		insertPassiveRefillRow(t, st, fmt.Sprintf("rule%02d", i), "preference", 0.80-float64(i)*0.001, false)
	}
	insertPassiveRefillRow(t, st, "past", "preference", 0.70, false)
	passiveLink1(t, st, "fact01", "fact00", "duplicate", 1)

	set := passiveSet(t, st, passiveRefillPolicy())
	if got := passiveLost(set); !slices.Equal(got, []string{"fact01"}) {
		t.Fatalf("DroppedLosers = %v, want [fact01]", got)
	}
	if slices.Contains(passiveIDs(set), "past") {
		t.Errorf("past must not be read in: %v", passiveIDs(set))
	}
}
