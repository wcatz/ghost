package memory

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestCandidatesPassiveReorderDemotesLosersBehindUnpairedRows(t *testing.T) {
	db, err := OpenDB(filepath.Join(t.TempDir(), "reorder.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "proj", "proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	const stamp = "2026-01-02 00:00:00"
	insert := func(id, cat string, importance float64, pinned bool) {
		t.Helper()
		p := 0
		if pinned {
			p = 1
		}
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, 'proj', ?, ?, 'manual', ?, ?, ?, ?)`,
			id, cat, "content for "+id, importance, p, stamp, stamp,
		); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}

	// 12 pinned rows, ranked first.
	for i := 0; i < 12; i++ {
		insert(fmt.Sprintf("pin%02d", i), "gotcha", 1.0, true)
	}
	// 20-row near-duplicate cluster: hub + 19 losers, each linked duplicate to hub.
	insert("hub", "fact", 0.995, false)
	for i := 0; i < 19; i++ {
		id := fmt.Sprintf("dup%02d", i)
		insert(id, "fact", 0.99, false)
		if err := st.CreateLink(ctx, id, "hub", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink %s: %v", id, err)
		}
	}
	// 20 distinct unpaired rows ranked below the cluster.
	for i := 0; i < 20; i++ {
		insert(fmt.Sprintf("solo%02d", i), "fact", 0.50-float64(i)*0.001, false)
	}

	pol := SlicePolicy{
		Bucket:                "proj",
		Order:                 OrderDecay,
		OverFetch:             SessionProjectCap * 3,
		ItemCap:               SessionProjectCap,
		TwoPass:               true,
		BehaviorFloor:         SessionProjectCap * 2 / 3,
		BehaviorCategories:    []string{"gotcha", "convention", "preference"},
		DemotionThreshold:     0.85,
		DemoteOnlyWhenOverCap: true,
		DropDemotedLosers:     false,
	}
	set, err := st.Candidates(ctx, passiveRequest("proj", pol))
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}

	ids := passiveIDs(set)
	if len(ids) < SessionProjectCap {
		t.Fatalf("got %d rows, want at least %d: %v", len(ids), SessionProjectCap, ids)
	}

	// The 12 pins and the hub must be present.
	index := make(map[string]int, len(ids))
	for i, id := range ids {
		index[id] = i
	}
	for i := 0; i < 12; i++ {
		if _, ok := index[fmt.Sprintf("pin%02d", i)]; !ok {
			t.Fatalf("pinned row pin%02d missing: %v", i, ids)
		}
	}
	if _, ok := index["hub"]; !ok {
		t.Fatalf("hub missing: %v", ids)
	}

	// The cap slots after pins+hub must go to unpaired rows, not demoted losers.
	// A demoted near-duplicate loser must rank behind every unpaired row.
	firstLoser := len(ids)
	for i := 0; i < 19; i++ {
		id := fmt.Sprintf("dup%02d", i)
		if pos, ok := index[id]; ok && pos < firstLoser {
			firstLoser = pos
		}
	}
	lastSolo := -1
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("solo%02d", i)
		if pos, ok := index[id]; ok && pos > lastSolo {
			lastSolo = pos
		}
	}
	if lastSolo == -1 {
		t.Fatalf("no unpaired rows present: %v", ids)
	}
	if firstLoser <= lastSolo {
		t.Fatalf("demoted near-duplicate loser appears at %d before last unpaired row at %d: %v", firstLoser, lastSolo, ids)
	}

	// With cap 15, the top 15 should be the 12 pins, the hub, and 2 unpaired rows.
	top := ids[:SessionProjectCap]
	for _, id := range top {
		if len(id) >= 3 && id[:3] == "dup" {
			t.Fatalf("demoted loser %s takes a cap slot in top %d: %v", id, SessionProjectCap, top)
		}
	}
	soloCount := 0
	for _, id := range top {
		if len(id) >= 4 && id[:4] == "solo" {
			soloCount++
		}
	}
	if soloCount != 2 {
		t.Fatalf("top %d contains %d unpaired rows, want 2: %v", SessionProjectCap, soloCount, top)
	}
}
