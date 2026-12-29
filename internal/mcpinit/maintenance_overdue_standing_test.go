package mcpinit

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

func overdueTestStore(t *testing.T) (*memory.Store, string, *sql.DB) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	setHome(t, filepath.Join(tmp, "home"))
	if err := os.MkdirAll(filepath.Join(tmp, "home"), 0700); err != nil {
		t.Fatalf("MkdirAll home: %v", err)
	}
	dataDir, err := config.DataDir()
	if err != nil {
		t.Fatalf("DataDir: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatalf("MkdirAll data dir: %v", err)
	}
	db, err := memory.OpenDB(filepath.Join(dataDir, "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return memory.NewStore(db, nil), dataDir, db
}

func seedStandingAndFactProjects(t *testing.T, store *memory.Store) {
	t.Helper()
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "standing-only", "/tmp/standing-only", "standing-only"); err != nil {
		t.Fatalf("EnsureProject standing-only: %v", err)
	}
	for _, row := range []memory.Memory{
		{Category: "convention", Content: "always run the tests before committing; the old hook was removed", Importance: 0.5, Source: "mcp"},
		{Category: "preference", Content: "prefer explicit error returns; the old wrapper was removed", Importance: 0.5, Source: "mcp"},
	} {
		if _, err := store.Create(ctx, "standing-only", row); err != nil {
			t.Fatalf("Create standing-only: %v", err)
		}
	}
	if err := store.EnsureProject(ctx, "mixed-project", "/tmp/mixed-project", "mixed-project"); err != nil {
		t.Fatalf("EnsureProject mixed-project: %v", err)
	}
	for _, row := range []memory.Memory{
		{Category: "convention", Content: "always format the code before committing; the old formatter was removed", Importance: 0.5, Source: "mcp"},
		{Category: "fact", Content: "the server listens on port 4311 after the old build was removed", Importance: 0.5, Source: "mcp"},
	} {
		if _, err := store.Create(ctx, "mixed-project", row); err != nil {
			t.Fatalf("Create mixed-project: %v", err)
		}
	}
}

func TestOverdueResolveOnlyIgnoresStandingCategoryRows(t *testing.T) {
	store, dataDir, _ := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "false")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
	seedStandingAndFactProjects(t, store)

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if strings.Contains(out, "standing-only") {
		t.Errorf("a resolve-only lifecycle cannot clear standing rows, so the project is not overdue:\n%s", out)
	}
	if !strings.Contains(out, "mixed-project") {
		t.Errorf("a project with a resolvable row is overdue:\n%s", out)
	}
	if !strings.Contains(out, ": 2 consolidatable memories") {
		t.Errorf("the overdue count must use the total consolidatable count:\n%s", out)
	}
}

func TestOverdueResolveOnlySkipsProjectOverConsolidationLimit(t *testing.T) {
	store, dataDir, db := overdueTestStore(t)
	ctx := context.Background()
	const projectID = "over-bound"
	if err := store.EnsureProject(ctx, projectID, "/tmp/over-bound", projectID); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i <= reflection.MaxConsolidationInput; i++ {
		category := "convention"
		content := fmt.Sprintf("over-bound row %d", i)
		if i == 0 {
			category = "fact"
			content = "over-bound row was removed"
		}
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at)
			 VALUES (?, ?, ?, 'mcp', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			projectID, category, content); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	overdue, err := OverdueMaintenanceProjects(ctx, store, dataDir, time.Now(), 30*time.Minute, config.ReflectionConfig{AutoResolve: true})
	if err != nil {
		t.Fatalf("OverdueMaintenanceProjects: %v", err)
	}
	for _, o := range overdue {
		if o.ID == projectID {
			t.Fatalf("a project above the consolidation input limit is not overdue, got %+v", o)
		}
	}
}

func TestOverdueReflectStillCountsStandingCategoryRows(t *testing.T) {
	store, dataDir, _ := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "true")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "false")
	seedStandingAndFactProjects(t, store)

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if !strings.Contains(out, "standing-only") {
		t.Errorf("reflect rewrites standing categories, so the project is overdue:\n%s", out)
	}
	if !strings.Contains(out, ": 2 consolidatable memories") {
		t.Errorf("reflect counts both standing rows:\n%s", out)
	}
}
