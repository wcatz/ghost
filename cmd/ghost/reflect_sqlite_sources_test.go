package main

import (
	"context"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

// runSQLiteRound consolidates the store's own rows with the offline tier and
// applies the result through the same conversion and write boundary the CLI
// uses, returning the result and the surviving rows.
func runSQLiteRound(t *testing.T, store *memory.Store, project string) (reflection.ReflectionResult, []memory.Memory) {
	t.Helper()
	ctx := context.Background()
	input := reflectInputFor(t, store, project)
	result, err := reflection.NewSQLiteConsolidator().Consolidate(ctx, input)
	if err != nil {
		t.Fatalf("SQLiteConsolidator: %v", err)
	}
	projectMems, globalMems := splitByScope(result.Memories)
	if _, err := applyReflection(ctx, store, project, projectMems, globalMems, "", false, replacedIDsFor(&result), nil); err != nil {
		t.Fatalf("applyReflection: %v", err)
	}
	all, err := store.GetAll(ctx, project, -1)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	return result, all
}

func deleteSuccessor(t *testing.T, store *memory.Store, memoryID string) string {
	t.Helper()
	entries, err := store.MemoryHistory(context.Background(), memoryID, 0)
	if err != nil {
		t.Fatalf("MemoryHistory(%s): %v", memoryID, err)
	}
	for _, e := range entries {
		if e.Phase == "delete" {
			return e.RelatedID
		}
	}
	t.Fatalf("memory %s has no delete history entry: %+v", memoryID, entries)
	return ""
}

// The SQLite tier collapses a decision companion into a longer session-tier
// near-duplicate. The survivor must inherit the companion's retention, decision
// link and delete-history successor so a later supersede can still retire it.
func TestReflectSQLiteMergeKeepsTheAbsorbedDecisionCompanion(t *testing.T) {
	store, ctx := newReflectStore(t, "proj")

	const title = "Keep the corpus in one SQLite file"
	const decision = "The corpus is stored in SQLite"
	const rationale = "One file to copy and one file to back up"
	decisionID, companionID, _, err := store.RecordDecision(ctx, "proj", title, decision, rationale, nil, nil)
	if err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}
	companion, err := store.GetByIDs(ctx, []string{companionID})
	if err != nil || len(companion) != 1 {
		t.Fatalf("GetByIDs companion: %v (%d rows)", err, len(companion))
	}

	const survivorID = "CAFE0000000000000000000000000002"
	imported := companion[0].Content + " and one file to copy"
	if _, _, _, err := store.ImportMemory(ctx, memory.PortableMemory{
		ID: survivorID, ProjectID: "proj", Category: companion[0].Category,
		Content: imported, Source: "mcp", CreatedAt: "2026-01-01 00:00:00",
		UpdatedAt: "2026-01-01 00:00:00", Retention: memory.RetentionSession,
	}, memory.ImportOptions{Apply: true, TrustProvenance: true}); err != nil {
		t.Fatalf("ImportMemory: %v", err)
	}

	_, rows := runSQLiteRound(t, store, "proj")
	if len(rows) != 1 {
		t.Fatalf("got %d surviving rows, want 1: %+v", len(rows), rows)
	}
	survivor := rows[0]
	if survivor.ID != survivorID {
		t.Fatalf("survivor id = %s, want the imported row %s", survivor.ID, survivorID)
	}
	if survivor.Retention != memory.RetentionProject {
		t.Errorf("survivor retention = %q, want project inherited from the companion", survivor.Retention)
	}
	if !strings.Contains(survivor.SourceRef, "decision:"+decisionID) {
		t.Errorf("survivor source_ref = %q, want the companion's decision link %q", survivor.SourceRef, "decision:"+decisionID)
	}
	if got := deleteSuccessor(t, store, companionID); got != survivorID {
		t.Errorf("companion delete successor = %q, want %s", got, survivorID)
	}

	newDecisionID, _, _, err := store.RecordDecision(ctx, "proj", "Serve the corpus over the network", "The corpus is served by a service", "Several writers", nil, nil)
	if err != nil {
		t.Fatalf("RecordDecision new: %v", err)
	}
	retirement, err := store.SupersedeDecisionReport(ctx, "proj", decisionID, newDecisionID)
	if err != nil {
		t.Fatalf("SupersedeDecisionReport: %v", err)
	}
	if len(retirement.Retired) != 1 || retirement.Retired[0] != survivorID {
		t.Errorf("retirement = %+v, want the survivor %s retired", retirement, survivorID)
	}
}

// A cluster mixing scoped and unscoped rows has no single scope to inherit, so
// the replace refuses the merge and every member stays live with its scope.
func TestReflectSQLiteMergeKeepsRowsWithDisagreeingScopes(t *testing.T) {
	store, ctx := newReflectStore(t, "proj")

	const (
		unscopedID = "CAFE0000000000000000000000000020"
		scopedID   = "CAFE0000000000000000000000000021"
	)
	importRow := func(id, content string, scope map[string]string) {
		t.Helper()
		if _, _, _, err := store.ImportMemory(ctx, memory.PortableMemory{
			ID: id, ProjectID: "proj", Category: "fact", Content: content,
			Source: "mcp", CreatedAt: "2026-01-01 00:00:00",
			UpdatedAt: "2026-01-01 00:00:00", Scope: scope,
			Retention: memory.RetentionProject,
		}, memory.ImportOptions{Apply: true, TrustProvenance: true}); err != nil {
			t.Fatalf("ImportMemory(%s): %v", id, err)
		}
	}
	importRow(unscopedID, "the relay listens on port 2222 in staging", nil)
	importRow(scopedID, "the relay listens on port 2222 in the staging environment",
		map[string]string{"environment": "staging"})

	result, rows := runSQLiteRound(t, store, "proj")
	if len(result.Merges) != 1 {
		t.Fatalf("SQLite tier recorded %d merges, want the pair clustered: %+v", len(result.Merges), result.Merges)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d surviving rows, want both cluster members kept: %+v", len(rows), rows)
	}
	byID := make(map[string]memory.Memory, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	if row, ok := byID[unscopedID]; !ok {
		t.Errorf("unscoped row %s was removed", unscopedID)
	} else if len(row.Scope) != 0 {
		t.Errorf("unscoped row scope = %v, want empty", row.Scope)
	}
	if row, ok := byID[scopedID]; !ok {
		t.Errorf("scoped row %s was removed", scopedID)
	} else if len(row.Scope) != 1 || row.Scope["environment"] != "staging" {
		t.Errorf("scoped row scope = %v, want environment=staging", row.Scope)
	}
}

// Two absorbed rows in one cluster contribute their separate claims and both
// delete-history successor pointers to the reused survivor.
func TestReflectSQLiteMergeInheritsTwoAbsorbedSources(t *testing.T) {
	store, ctx := newReflectStore(t, "proj")

	const (
		survivorID = "CAFE0000000000000000000000000010"
		sourceAID  = "CAFE0000000000000000000000000011"
		sourceBID  = "CAFE0000000000000000000000000012"
	)
	importance := func(v float64) *float64 { return &v }
	importRow := func(id, content, createdAt string, imp *float64, agent, sourceRef string) {
		t.Helper()
		if _, _, _, err := store.ImportMemory(ctx, memory.PortableMemory{
			ID: id, ProjectID: "proj", Category: "fact", Content: content,
			Importance: imp, Source: "mcp", CreatedAt: createdAt, UpdatedAt: createdAt,
			Agent: agent, SourceRef: sourceRef, Retention: memory.RetentionProject,
		}, memory.ImportOptions{Apply: true, TrustProvenance: true}); err != nil {
			t.Fatalf("ImportMemory(%s): %v", id, err)
		}
	}
	importRow(survivorID, "the relay reaches the ledger through the bastion over the network", "2026-01-01 00:00:00", importance(0.9), "", "")
	importRow(sourceAID, "the relay reaches the ledger through the bastion", "2026-01-03 00:00:00", importance(0.5), "planner-b", "")
	importRow(sourceBID, "the relay reaches the ledger through the bastion over", "2026-01-02 00:00:00", importance(0.5), "", "docs/runbook.md")

	_, rows := runSQLiteRound(t, store, "proj")
	if len(rows) != 1 {
		t.Fatalf("got %d surviving rows, want 1: %+v", len(rows), rows)
	}
	survivor := rows[0]
	if survivor.ID != survivorID {
		t.Fatalf("survivor id = %s, want the reused row %s", survivor.ID, survivorID)
	}
	if survivor.Agent != "planner-b" {
		t.Errorf("survivor agent = %q, want planner-b", survivor.Agent)
	}
	if survivor.SourceRef != "docs/runbook.md" {
		t.Errorf("survivor source_ref = %q, want docs/runbook.md", survivor.SourceRef)
	}
	for _, id := range []string{sourceAID, sourceBID} {
		if got := deleteSuccessor(t, store, id); got != survivorID {
			t.Errorf("absorbed row %s delete successor = %q, want %s", id, got, survivorID)
		}
	}
	evidence, err := store.MemoryProvenance(ctx, survivorID)
	if err != nil {
		t.Fatalf("MemoryProvenance: %v", err)
	}
	carried := map[string]bool{}
	for _, e := range evidence {
		if e.CarriedFrom != "" {
			carried[e.CarriedFrom] = true
		}
	}
	for _, id := range []string{sourceAID, sourceBID} {
		if !carried[id] {
			t.Errorf("survivor evidence does not carry records from %s: %+v", id, evidence)
		}
	}
}
