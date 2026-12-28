package assemble

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestPassiveUnionOnAPreValidityStoreKeepsProjectEligibleRows covers a read
// handle below the validity floor: with no validity columns the census still
// counts eligible rows, so a project row ranked outside a global-filled union
// window is not recorded as no_memories.
func TestPassiveUnionOnAPreValidityStoreKeepsProjectEligibleRows(t *testing.T) {
	ctx := context.Background()
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := memory.NewStore(db, nil)
	for _, proj := range []string{"p", "_global"} {
		if err := s.EnsureProject(ctx, proj, "/"+proj, proj); err != nil {
			t.Fatalf("EnsureProject(%s): %v", proj, err)
		}
	}
	create := func(project, content string, importance float32) {
		t.Helper()
		if _, err := s.Create(ctx, project, memory.Memory{
			Category: "fact", Content: content, Source: "manual", Importance: importance,
		}); err != nil {
			t.Fatalf("Create(%s): %v", content, err)
		}
	}
	create("p", "low-ranked project row", 0.1)
	for i := 0; i < 5; i++ {
		create(memory.GlobalProjectID, "high-ranked global row", 0.9)
	}
	rows, err := db.Query(`SELECT name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'trigger'`)
	if err != nil {
		t.Fatalf("list triggers: %v", err)
	}
	var drops []string
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			_ = rows.Close()
			t.Fatalf("scan trigger: %v", err)
		}
		if strings.Contains(ddl, "valid_from") || strings.Contains(ddl, "valid_until") || strings.Contains(ddl, "verified_at") {
			drops = append(drops, name)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range drops {
		if _, err := db.Exec(`DROP TRIGGER IF EXISTS ` + name); err != nil {
			t.Fatalf("drop trigger %s: %v", name, err)
		}
	}
	for _, col := range []string{"valid_from", "valid_until", "verified_at"} {
		if _, err := db.Exec(`ALTER TABLE memories DROP COLUMN ` + col); err != nil {
			t.Fatalf("drop column %s: %v", col, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 9`); err != nil {
		t.Fatalf("stamp user_version: %v", err)
	}

	now := time.Now().UTC()
	pol := memory.SlicePolicy{Bucket: "p", IncludeGlobal: true, Order: memory.OrderDecay, OverFetch: 2}
	set, err := s.Candidates(ctx, memory.CandidateRequest{
		ProjectID: "p", Mode: memory.ProjectScoped, Now: now, Condition: memory.CondHybrid,
		Passive: []memory.SlicePolicy{pol},
	})
	if err != nil {
		t.Fatalf("Candidates: %v", err)
	}
	if set.EligibleRowsNotFetchedByProject["p"] == 0 {
		t.Errorf("EligibleRowsNotFetchedByProject = %v, want p > 0", set.EligibleRowsNotFetchedByProject)
	}
	req := Request{
		ProjectID: "p", Query: "", Source: SourceSessionStart, Condition: CondFTSOnly, Now: now,
		Budget: Budget{Slices: []Slice{{Bucket: "p", MaxItems: 5, OverFetch: 2, Order: memory.OrderDecay, IncludeGlobal: true}}},
	}
	res := run(t, s, req)
	if got := BucketResult(res, "p"); got.Outcome != OutcomeEmpty || got.Reason != ReasonNoCandidates {
		t.Errorf("BucketResult(p) = (%q, %q), want (%q, %q)", got.Outcome, got.Reason, OutcomeEmpty, ReasonNoCandidates)
	}
}
