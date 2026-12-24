package memory

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// pinSlotFixture is a project holding `high` unpinned rows at importance 0.9
// plus the given extra rows, so a pin's slot is a property of the policy and
// not of a corpus that happened to fit the window.
type pinSlotRow struct {
	id         string
	project    string
	category   string
	importance float32
	pinned     bool
	validUntil string
}

func pinSlotStore(t *testing.T, high int, extra ...pinSlotRow) *Store {
	t.Helper()
	db, err := OpenDB(filepath.Join(t.TempDir(), "pin.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	for _, p := range []string{"proj", "_global"} {
		if err := st.EnsureProject(ctx, p, p, p); err != nil {
			t.Fatalf("EnsureProject %s: %v", p, err)
		}
	}
	rows := make([]pinSlotRow, 0, high+len(extra))
	for i := 0; i < high; i++ {
		rows = append(rows, pinSlotRow{id: fmt.Sprintf("hi_%03d", i), project: "proj", category: "architecture", importance: 0.9})
	}
	rows = append(rows, extra...)
	for _, r := range rows {
		// Old created_at, so the decay ranking is a function of the fixture.
		stamp := "2026-01-01 00:00:00"
		var until any
		if r.validUntil != "" {
			until = r.validUntil
		}
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, valid_until, created_at, updated_at)
			 VALUES (?, ?, ?, ?, 'manual', ?, ?, ?, ?, ?)`,
			r.id, r.project, r.category, "content of "+r.id, r.importance, r.pinned, until, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	return st
}

// The three passive slice shapes the pin must hold on: the session start's
// project bucket (decay, behavioural floor), the project-context union
// (decay, no floor, `_global` admitted) and the `_global` bucket's own order.
func pinSessionPolicy() SlicePolicy {
	return SlicePolicy{
		Bucket: "proj", Order: OrderDecay, TwoPass: true, BehaviorFloor: 3,
		BehaviorCategories: []string{"gotcha", "convention"},
		OverFetch:          45, ItemCap: 15, DemoteOnlyWhenOverCap: true, DemotionThreshold: 0.9,
	}
}

func pinUnionPolicy() SlicePolicy {
	return SlicePolicy{
		Bucket: "proj", Order: OrderDecay, IncludeGlobal: true,
		OverFetch: 40, ItemCap: 20, DemoteOnlyWhenOverCap: true,
	}
}

func firstN(ids []string, n int) []string {
	if len(ids) < n {
		n = len(ids)
	}
	return ids[:n]
}

// TestAPinnedRowHoldsItsSlotOnTheGlobalBucket: the `_global` order already puts
// pinned first. This is a guard that the new reservation leaves it so.
func TestAPinnedRowHoldsItsSlotOnTheGlobalBucket(t *testing.T) {
	var extra []pinSlotRow
	for i := 0; i < 30; i++ {
		extra = append(extra, pinSlotRow{id: fmt.Sprintf("g_hi_%02d", i), project: "_global", category: "preference", importance: 0.9})
	}
	extra = append(extra, pinSlotRow{id: "g_pin", project: "_global", category: "preference", importance: 0.1, pinned: true})
	st := pinSlotStore(t, 0, extra...)
	pol := SlicePolicy{Bucket: "_global", Order: OrderPinnedImportanceUpdated, OverFetch: 16, ItemCap: 8, DropDemotedLosers: true, DemotionThreshold: 0.85}
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if head := firstN(passiveIDs(set), pol.ItemCap); !containsStr(head, "g_pin") {
		t.Fatalf("the pinned global row is outside the admitted rows: %v", head)
	}
}

// candidateRows returns the set's rows by id, for a test that reads a field.
func pinCandidateByID(set *CandidateSet, id string) (Candidate, bool) {
	for _, r := range set.Rows {
		if r.ID == id {
			return r, true
		}
	}
	return Candidate{}, false
}

// TestASupersededPinnedRowKeepsItsSlotButRanksAfterItsReplacement: a pin
// guarantees a slot, not a rank above the row that replaced it. The superseded
// pinned row stays in the admitted head, directly behind its superseder, and the
// retriever names the superseder on it.
func TestASupersededPinnedRowKeepsItsSlotButRanksAfterItsReplacement(t *testing.T) {
	// A second pin that outranks the superseded one puts a reserved row ahead of
	// it, so the order cannot hold by the two simply being adjacent.
	st := pinSlotStore(t, 30,
		pinSlotRow{id: "the_pin", project: "proj", category: "fact", importance: 0.1, pinned: true},
		pinSlotRow{id: "other_pin", project: "proj", category: "fact", importance: 0.5, pinned: true},
		pinSlotRow{id: "second_pin", project: "proj", category: "fact", importance: 0.2, pinned: true})
	// Two superseded pins, so the demotion's habit of sinking a row to the back
	// cannot leave each one behind its own replacement by accident.
	for _, l := range [][2]string{{"hi_000", "the_pin"}, {"hi_001", "second_pin"}} {
		if err := st.CreateLink(context.Background(), l[0], l[1], "supersedes", 1, "manual"); err != nil {
			t.Fatalf("link: %v", err)
		}
	}
	for name, pol := range map[string]SlicePolicy{"session": pinSessionPolicy(), "union": pinUnionPolicy()} {
		t.Run(name, func(t *testing.T) {
			set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			ids := passiveIDs(set)
			head := firstN(ids, pol.ItemCap)
			if !containsStr(head, "the_pin") {
				t.Fatalf("a superseded pinned row lost its slot: %v", head)
			}
			if got, want := indexOf(ids, "the_pin"), indexOf(ids, "hi_000")+1; got != want {
				t.Errorf("the superseded pin is at %d, want directly behind its replacement at %d: %v", got, want, head)
			}
			if got, want := indexOf(ids, "second_pin"), indexOf(ids, "hi_001")+1; got != want {
				t.Errorf("the second superseded pin is at %d, want directly behind its replacement at %d: %v", got, want, head)
			}
			c, _ := pinCandidateByID(set, "the_pin")
			if len(c.SupersededBy) != 1 || c.SupersededBy[0] != "hi_000" {
				t.Errorf("SupersededBy = %v, want [hi_000]", c.SupersededBy)
			}
		})
	}
}

// TestTheReplacementOfASupersededPinnedRowGetsASlotToo: the replacement ranks
// last among 60 rows at 0.9, so a cap would cut it; because the pinned row it
// replaced holds a slot, the replacement takes one ahead of unpinned rows.
func TestTheReplacementOfASupersededPinnedRowGetsASlotToo(t *testing.T) {
	st := pinSlotStore(t, 60,
		pinSlotRow{id: "the_pin", project: "proj", category: "fact", importance: 0.1, pinned: true},
		pinSlotRow{id: "the_new", project: "proj", category: "fact", importance: 0.05})
	if err := st.CreateLink(context.Background(), "the_new", "the_pin", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("link: %v", err)
	}
	for name, pol := range map[string]SlicePolicy{"session": pinSessionPolicy(), "union": pinUnionPolicy()} {
		t.Run(name, func(t *testing.T) {
			set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}
			ids := passiveIDs(set)
			head := firstN(ids, pol.ItemCap)
			if !containsStr(head, "the_new") || !containsStr(head, "the_pin") {
				t.Fatalf("the replacement and the superseded pin must both hold slots: %v", head)
			}
			if indexOf(ids, "the_pin") != indexOf(ids, "the_new")+1 {
				t.Errorf("the superseded pin must sit directly behind its replacement: %v", head)
			}
			c, _ := pinCandidateByID(set, "the_new")
			if !c.SupersederReserved {
				t.Error("SupersederReserved = false, want true: the replacement of a pinned row is reserved a slot")
			}
		})
	}
}

// TestAPersistentPinnedRowsReplacementIsNotReserved: a keep-forever pinned row
// still names its superseder for the marker but does not reserve it a slot.
func TestAPersistentPinnedRowsReplacementIsNotReserved(t *testing.T) {
	st := pinSlotStore(t, 20,
		pinSlotRow{id: "the_pin", project: "proj", category: "fact", importance: 0.1, pinned: true},
		pinSlotRow{id: "the_new", project: "proj", category: "fact", importance: 0.05})
	if _, err := st.db.Exec(`UPDATE memories SET retention = ? WHERE id = ?`, RetentionPersistent, "the_pin"); err != nil {
		t.Fatalf("set persistent: %v", err)
	}
	if err := st.CreateLink(context.Background(), "the_new", "the_pin", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("link: %v", err)
	}
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pinSessionPolicy()))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	c, ok := pinCandidateByID(set, "the_new")
	if !ok {
		t.Fatal("the replacement is not in the set")
	}
	if c.SupersederReserved {
		t.Error("SupersederReserved = true, want false for a persistent pinned row")
	}
	p, ok := pinCandidateByID(set, "the_pin")
	if !ok {
		t.Fatal("the pinned row is not in the set")
	}
	if len(p.SupersededBy) != 1 || p.SupersededBy[0] != "the_new" {
		t.Errorf("SupersededBy = %v, want [the_new]: a keep-forever target is still named", p.SupersededBy)
	}
}

// TestAnUnreadableLinksTableDoesNotEmptyThePassiveRead: the replacement lookup
// fails open like the two demotion lookups, so the block loses the replacement
// reservation and the marker, not every row.
func TestAnUnreadableLinksTableDoesNotEmptyThePassiveRead(t *testing.T) {
	st := pinSlotStore(t, 5, pinSlotRow{id: "the_pin", project: "proj", category: "fact", importance: 0.1, pinned: true})
	if _, err := st.db.Exec(`DROP TABLE memory_links`); err != nil {
		t.Fatalf("drop: %v", err)
	}
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pinUnionPolicy()))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if !containsStr(passiveIDs(set), "the_pin") || len(set.Rows) != 6 {
		t.Errorf("the read lost rows: %v", passiveIDs(set))
	}
}

// TestPinnedRowsKeepRankOrderThroughBehavioralFloor: the behavioral floor
// selects its rule-category rows from the unpinned population. If it also picks
// pinned rows into weighted-score order, passiveArrange stable-partitions them
// to the front in that scrambled order, so a lower-ranked rule-category pin
// precedes higher-ranked pins and takes a slot when the cap cuts the tail.
func TestPinnedRowsKeepRankOrderThroughBehavioralFloor(t *testing.T) {
	rules := map[string]bool{"g00": true, "g02": true, "g04": true, "g06": true}
	importances := map[string]float32{
		"g00": 0.99, "g01": 0.98, "g02": 0.97, "g03": 0.96,
		"g04": 0.90, "g05": 0.95, "g06": 0.89, "g07": 0.94,
		"g08": 0.93, "g09": 0.92,
	}
	var extra []pinSlotRow
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("g%02d", i)
		cat := "fact"
		if rules[id] {
			cat = "preference"
		}
		extra = append(extra, pinSlotRow{id: id, project: "_global", category: cat, importance: importances[id], pinned: true})
	}
	extra = append(extra,
		pinSlotRow{id: "u00", project: "_global", category: "gotcha", importance: 0.50},
		pinSlotRow{id: "u01", project: "_global", category: "convention", importance: 0.40},
	)
	st := pinSlotStore(t, 0, extra...)
	pol := SlicePolicy{
		Bucket: "_global", Order: OrderPinnedImportanceUpdated,
		TwoPass: true, BehaviorFloor: 6,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		OverFetch:          16, ItemCap: 8,
		DemotionThreshold: 0.85, DropDemotedLosers: true,
	}
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	ids := passiveIDs(set)
	// The pinned rows, in the bucket's rank order (importance descending).
	wantPins := []string{"g00", "g01", "g02", "g03", "g05", "g07", "g08", "g09", "g04", "g06"}
	if len(ids) < len(wantPins) {
		t.Fatalf("rows = %v, want at least the %d pinned rows", ids, len(wantPins))
	}
	assertIDs(t, ids[:len(wantPins)], wantPins)
	// The cap of 8 keeps the eight highest-ranked pins and cuts the two lowest.
	head := ids[:pol.ItemCap]
	for _, cut := range []string{"g04", "g06"} {
		if containsStr(head, cut) {
			t.Errorf("lower-ranked pin %s is in the capped head %v: the behavioral floor scrambled pinned rank order", cut, head)
		}
	}
	for _, kept := range []string{"g08", "g09"} {
		if !containsStr(head, kept) {
			t.Errorf("higher-ranked pin %s is outside the capped head %v: the behavioral floor scrambled pinned rank order", kept, head)
		}
	}
}

// TestPinnedRuleRowsCountTowardBehavioralFloor: pinned rule rows satisfy the
// floor but stay out of the weighted pick, so the remaining slots belong to the
// highest-ranked unpinned rows (here facts) rather than being spent on low-ranked
// unpinned rules on top of the pins.
func TestPinnedRuleRowsCountTowardBehavioralFloor(t *testing.T) {
	var extra []pinSlotRow
	for i := 0; i < 6; i++ {
		extra = append(extra, pinSlotRow{
			id: fmt.Sprintf("p%02d", i), project: "_global",
			category: "preference", importance: 0.90, pinned: true,
		})
	}
	for i := 0; i < 5; i++ {
		extra = append(extra, pinSlotRow{
			id: fmt.Sprintf("c%02d", i), project: "_global",
			category: "convention", importance: 0.20,
		})
	}
	for i := 0; i < 3; i++ {
		extra = append(extra, pinSlotRow{
			id: fmt.Sprintf("f%02d", i), project: "_global",
			category: "fact", importance: 1.0,
		})
	}
	st := pinSlotStore(t, 0, extra...)
	pol := SlicePolicy{
		Bucket: "_global", Order: OrderPinnedImportanceUpdated,
		TwoPass: true, BehaviorFloor: 6,
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
		OverFetch:          16, ItemCap: 8,
		DemotionThreshold: 0.85, DropDemotedLosers: true,
	}
	set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	ids := passiveIDs(set)
	wantHead := []string{"p00", "p01", "p02", "p03", "p04", "p05", "f00", "f01"}
	if len(ids) < len(wantHead) {
		t.Fatalf("rows = %v, want at least the capped head %v", ids, wantHead)
	}
	assertIDs(t, ids[:pol.ItemCap], wantHead)
}

// TestTwoPinnedNearDuplicatesBothStayOnTheGlobalDropBucket: the `_global`
// bucket REMOVES a near-duplicate loser, and nearDuplicatePenaltyRows flips the
// verdict only when exactly one side is protected. With both rows pinned the
// lower-ranked pin was still the loser, and the drop took it out of the session
// start. A pin is a slot guarantee on every passive surface, so neither row of
// a pinned pair leaves, and nothing is reported as dropped. The control keeps
// the existing rule: with only the winner pinned, the unpinned loser is
// removed and attributed to it.
func TestTwoPinnedNearDuplicatesBothStayOnTheGlobalDropBucket(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		pinned      []string
		wantDropped string
	}{
		"both pinned":        {pinned: []string{"gp_mid", "gp_high"}},
		"only winner pinned": {pinned: []string{"gp_high"}, wantDropped: "gp_mid"},
	} {
		t.Run(name, func(t *testing.T) {
			st := passiveFixture(t)
			for _, id := range tc.pinned {
				if _, err := st.db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
					t.Fatalf("pin %s: %v", id, err)
				}
			}
			if err := st.CreateLink(ctx, "gp_mid", "gp_high", "duplicate", 1, "manual"); err != nil {
				t.Fatalf("link: %v", err)
			}
			set, err := st.Candidates(ctx, passiveRequest("proj", globalPassivePolicy()))
			if err != nil {
				t.Fatalf("passive Candidates: %v", err)
			}
			ids := passiveIDs(set)
			if !containsStr(ids, "gp_high") {
				t.Fatalf("the pinned winner left the set: %v", ids)
			}
			if tc.wantDropped == "" {
				if !containsStr(ids, "gp_mid") {
					t.Errorf("a pinned row was removed as the loser of a pair whose other row is pinned too: %v", ids)
				}
				if len(set.DroppedLosers) != 0 {
					t.Errorf("DroppedLosers = %+v, want none: no row of a pinned pair is removed", set.DroppedLosers)
				}
				return
			}
			if containsStr(ids, tc.wantDropped) {
				t.Errorf("the unpinned loser %s survived the drop: %v", tc.wantDropped, ids)
			}
			if len(set.DroppedLosers) != 1 || set.DroppedLosers[0].ID != tc.wantDropped ||
				len(set.DroppedLosers[0].LostTo) != 1 || set.DroppedLosers[0].LostTo[0] != "gp_high" {
				t.Errorf("DroppedLosers = %+v, want %s lost to gp_high", set.DroppedLosers, tc.wantDropped)
			}
		})
	}
}

// TestAProtectedNearDuplicateKeepsItsRankInReorderOnlyPolicies: a protected
// row (pinned, or persistent through RetentionExempt) is never the loser of a
// near-duplicate pair, so a reorder-only policy must not demote it behind lower-
// ranked rows. Both endpoints protected leaves nearDuplicatePenaltyRows with the
// lower-ranked row as loser, and the filter that spares it must run even when
// the policy removes no losers.
func TestAProtectedNearDuplicateKeepsItsRankInReorderOnlyPolicies(t *testing.T) {
	for _, tc := range []struct {
		name      string
		pinned    bool
		retention string
	}{
		{"pinned", true, ""},
		{"persistent", false, RetentionPersistent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []pinSlotRow{
				{id: "pair_hi", project: "proj", category: "fact", importance: 1.0, pinned: tc.pinned},
				{id: "pair_lo", project: "proj", category: "fact", importance: 0.99, pinned: tc.pinned},
			}
			for i := 0; i < 20; i++ {
				rows = append(rows, pinSlotRow{
					id: fmt.Sprintf("lower_%02d", i), project: "proj", category: "fact",
					importance: 0.50 - float32(i)*0.01, pinned: tc.pinned,
				})
			}
			st := pinSlotStore(t, 0, rows...)
			if tc.retention != "" {
				if _, err := st.db.Exec(`UPDATE memories SET retention = ? WHERE project_id = 'proj'`, tc.retention); err != nil {
					t.Fatalf("set retention: %v", err)
				}
			}
			if err := st.CreateLink(context.Background(), "pair_hi", "pair_lo", "duplicate", 1, "manual"); err != nil {
				t.Fatalf("CreateLink: %v", err)
			}
			for name, pol := range map[string]SlicePolicy{"session": pinSessionPolicy(), "union": pinUnionPolicy()} {
				t.Run(name, func(t *testing.T) {
					set, err := st.Candidates(context.Background(), passiveRequest("proj", pol))
					if err != nil {
						t.Fatalf("Candidates: %v", err)
					}
					ids := passiveIDs(set)
					if len(ids) < 3 {
						t.Fatalf("rows = %v, want the pair and the lower-ranked rows", ids)
					}
					if ids[0] != "pair_hi" || ids[1] != "pair_lo" {
						t.Errorf("head = %v, want [pair_hi pair_lo]: the protected near-duplicate loser was demoted behind lower-ranked rows", ids[:3])
					}
				})
			}
		})
	}
}
