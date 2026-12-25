package main

import (
	"context"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

type scopedRow struct {
	id, content string
	scope       map[string]string
}

func importScopedRows(t *testing.T, store *memory.Store, rows ...scopedRow) {
	t.Helper()
	for _, r := range rows {
		if _, _, _, err := store.ImportMemory(context.Background(), memory.PortableMemory{
			ID: r.id, ProjectID: "proj", Category: "fact", Content: r.content,
			Source: "reflection", CreatedAt: "2026-01-01 00:00:00",
			UpdatedAt: "2026-01-01 00:00:00", Scope: r.scope,
			Retention: memory.RetentionProject,
		}, memory.ImportOptions{Apply: true, TrustProvenance: true}); err != nil {
			t.Fatalf("ImportMemory(%s): %v", r.id, err)
		}
	}
}

// applySQLiteRound drives the offline tier through applyReflection the way
// `ghost reflect --tier sqlite --apply` does.
func applySQLiteRound(t *testing.T, store *memory.Store, promote bool) reflectionApplied {
	t.Helper()
	ctx := context.Background()
	result, err := reflection.NewSQLiteConsolidator().Consolidate(ctx, reflectInputFor(t, store, "proj"))
	if err != nil {
		t.Fatalf("SQLiteConsolidator: %v", err)
	}
	projectMems, globalMems := splitByScope(result.Memories)
	applied, err := applyReflection(ctx, store, "proj", projectMems, globalMems, "", promote, replacedIDsFor(&result), nil)
	if err != nil {
		t.Fatalf("applyReflection: %v", err)
	}
	return applied
}

func scopesByEnvironment(t *testing.T, store *memory.Store, project string) map[string]int {
	t.Helper()
	rows, err := store.GetAll(context.Background(), project, -1)
	if err != nil {
		t.Fatalf("GetAll(%s): %v", project, err)
	}
	out := map[string]int{}
	for _, r := range rows {
		out[r.Scope["environment"]]++
	}
	return out
}

const crossProjectText = "always use ssh to deploy to the bastion across all projects"

var (
	productionScope = map[string]string{"environment": "production"}
	stagingScope    = map[string]string{"environment": "staging"}
)

func TestReflectSQLitePromotionKeepsConflictingScopes(t *testing.T) {
	store, _ := newReflectStore(t, "proj")
	importScopedRows(t, store,
		scopedRow{"CAFE0000000000000000000000000030", crossProjectText, productionScope},
		scopedRow{"CAFE0000000000000000000000000031", crossProjectText, stagingScope},
	)
	applySQLiteRound(t, store, true)

	got := scopesByEnvironment(t, store, memory.GlobalProjectID)
	if got[""] != 0 || got["production"] != 1 || got["staging"] != 1 {
		t.Errorf("_global rows by environment = %v, want one production and one staging", got)
	}
}

func TestReflectSQLitePromotionKeepsASingleRowsScope(t *testing.T) {
	store, _ := newReflectStore(t, "proj")
	importScopedRows(t, store,
		scopedRow{"CAFE0000000000000000000000000032", crossProjectText, productionScope})
	applySQLiteRound(t, store, true)

	got := scopesByEnvironment(t, store, memory.GlobalProjectID)
	if len(got) != 1 || got["production"] != 1 {
		t.Errorf("_global rows by environment = %v, want one production row", got)
	}
}

// Two clusters that emit the same text each claim only their own sources.
func TestReflectSQLiteFoldsIdenticalTextOncePerScope(t *testing.T) {
	store, _ := newReflectStore(t, "proj")
	const text = "the api url is https://api.internal"
	importScopedRows(t, store,
		scopedRow{"CAFE0000000000000000000000000040", text, productionScope},
		scopedRow{"CAFE0000000000000000000000000041", text, stagingScope},
		scopedRow{"CAFE0000000000000000000000000042", text, productionScope},
		scopedRow{"CAFE0000000000000000000000000043", text, stagingScope},
	)
	// The tier reads the staging rows first while the store lists the
	// production rows first, so emission order and row order disagree.
	for _, id := range []string{"CAFE0000000000000000000000000041", "CAFE0000000000000000000000000043"} {
		importance := float32(0.9)
		if err := store.UpdateMemory(context.Background(), "proj", id, nil, nil, &importance, nil); err != nil {
			t.Fatalf("UpdateMemory(%s): %v", id, err)
		}
	}
	applied := applySQLiteRound(t, store, false)

	if applied.ProjectDropped.Total() != 0 || applied.Deleted != 2 {
		t.Errorf("dropped = %+v, deleted = %d, want nothing refused and 2 deleted", applied.ProjectDropped, applied.Deleted)
	}
	got := scopesByEnvironment(t, store, "proj")
	if len(got) != 2 || got["production"] != 1 || got["staging"] != 1 {
		t.Errorf("project rows by environment = %v, want one per scope", got)
	}
	for _, pair := range [][2]string{
		{"CAFE0000000000000000000000000040", "CAFE0000000000000000000000000042"},
		{"CAFE0000000000000000000000000041", "CAFE0000000000000000000000000043"},
	} {
		rows, err := store.GetByIDs(context.Background(), pair[:])
		if err != nil || len(rows) != 1 {
			t.Errorf("pair %v: %d survivors (err %v), want 1", pair, len(rows), err)
		}
	}
}

// A restatement that also absorbs a dropped row still carries its own scope:
// an unscoped companion cannot turn a scoped row into an unscoped _global one.
func TestPromotionOfARestatementWithSourcesKeepsItsScope(t *testing.T) {
	store, ctx := newReflectStore(t, "proj")
	const kept, dropped = "CAFE0000000000000000000000000050", "CAFE0000000000000000000000000051"
	importScopedRows(t, store,
		scopedRow{kept, crossProjectText, productionScope},
		scopedRow{dropped, "the bastion is reached over ssh", nil},
	)
	result := reflection.ReflectionResult{Drops: []reflection.Drop{{ID: dropped, Successor: kept}}}
	restated := []reflection.ReflectMemory{{
		Category: "fact", Content: crossProjectText, Importance: 0.5, RestatesID: kept,
	}}
	applied, err := applyReflection(ctx, store, "proj", nil, restated, "", true, replacedIDsFor(&result), nil)
	if err != nil {
		t.Fatalf("applyReflection: %v", err)
	}
	if applied.GlobalDropped.Scope != 1 {
		t.Errorf("GlobalDropped = %+v, want one scope refusal", applied.GlobalDropped)
	}
	if got := scopesByEnvironment(t, store, memory.GlobalProjectID); len(got) != 0 {
		t.Errorf("_global rows by environment = %v, want none", got)
	}
	rows, err := store.GetByIDs(ctx, []string{kept, dropped})
	if err != nil || len(rows) != 2 {
		t.Errorf("got %d source rows (err %v), want both kept", len(rows), err)
	}
}
