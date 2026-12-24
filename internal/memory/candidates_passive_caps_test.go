package memory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestCandidatesPassiveLeavesNonBehaviorRowsForAssemblyCaps: the retriever does
// not apply a non-behavioral category cap itself; the rows stay in the set so
// the assembler can cap membership after its predicate drops and backfill from
// the rows that remain.
func TestCandidatesPassiveLeavesNonBehaviorRowsForAssemblyCaps(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "passive-caps.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "proj", "proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	insert := func(id, cat string, imp float64) {
		t.Helper()
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			 VALUES (?, 'proj', ?, ?, 'manual', ?, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
			id, cat, "content of "+id, imp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("gt0", "gotcha", 0.80)
	for i, imp := range []float64{0.90, 0.80, 0.70, 0.60} {
		insert("fact"+string(rune('0'+i)), "fact", imp)
	}

	pol := SlicePolicy{
		Bucket:             "proj",
		Order:              "decay",
		TwoPass:            true,
		BehaviorFloor:      2,
		BehaviorCategories: []string{"gotcha"},
		CategoryCaps:       map[string]int{"fact": 1},
		OverFetch:          10,
	}
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("passive Candidates: %v", err)
	}
	facts := 0
	for _, id := range passiveIDs(set) {
		if strings.HasPrefix(id, "fact") {
			facts++
		}
	}
	if facts != 4 {
		t.Fatalf("fact rows = %d, want all 4 left for the assembler's membership cap: %v", facts, passiveIDs(set))
	}
}

// TestCandidatesPassiveMarksReplacementsOfPinnedRows: the retriever sets
// SupersederReserved on the row that superseded a pinned row and nowhere else. The
// assembler's category cap reads the field, and a keep-forever pinned target
// names a superseder that reserves nothing.
func TestCandidatesPassiveMarksReplacementsOfPinnedRows(t *testing.T) {
	st := pinSlotStore(t, 0,
		pinSlotRow{id: "the_pin", project: "proj", category: "fact", importance: 0.4, pinned: true},
		pinSlotRow{id: "the_new", project: "proj", category: "fact", importance: 0.6},
		pinSlotRow{id: "keep_pin", project: "proj", category: "fact", importance: 0.3, pinned: true},
		pinSlotRow{id: "keep_new", project: "proj", category: "fact", importance: 0.5},
		pinSlotRow{id: "unrelated", project: "proj", category: "fact", importance: 0.7})
	if _, err := st.db.Exec(`UPDATE memories SET retention = 'persistent' WHERE id = 'keep_pin'`); err != nil {
		t.Fatalf("retention: %v", err)
	}
	for _, l := range [][2]string{{"the_new", "the_pin"}, {"keep_new", "keep_pin"}} {
		if err := st.CreateLink(context.Background(), l[0], l[1], "supersedes", 1, "manual"); err != nil {
			t.Fatalf("link: %v", err)
		}
	}

	set, err := st.Candidates(context.Background(), passiveRequest("proj", pinSessionPolicy()))
	if err != nil {
		t.Fatalf("passive Candidates: %v", err)
	}
	for id, want := range map[string]bool{
		"the_new": true, "the_pin": false, "keep_new": false, "keep_pin": false, "unrelated": false,
	} {
		c, ok := pinCandidateByID(set, id)
		if !ok {
			t.Fatalf("%s is missing from the set: %v", id, passiveIDs(set))
		}
		if c.SupersederReserved != want {
			t.Errorf("%s SupersederReserved = %v, want %v", id, c.SupersederReserved, want)
		}
	}
}
