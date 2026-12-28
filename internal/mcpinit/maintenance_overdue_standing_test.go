package mcpinit

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/memory"
)

func overdueTestStore(t *testing.T) (*memory.Store, string) {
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
	return memory.NewStore(db, nil), dataDir
}

func seedStandingAndFactProjects(t *testing.T, store *memory.Store) {
	t.Helper()
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "standing-only", "/tmp/standing-only", "standing-only"); err != nil {
		t.Fatalf("EnsureProject standing-only: %v", err)
	}
	for _, row := range []memory.Memory{
		{Category: "convention", Content: "always run the tests before committing", Importance: 0.5, Source: "mcp"},
		{Category: "preference", Content: "prefer explicit error returns", Importance: 0.5, Source: "mcp"},
	} {
		if _, err := store.Create(ctx, "standing-only", row); err != nil {
			t.Fatalf("Create standing-only: %v", err)
		}
	}
	if err := store.EnsureProject(ctx, "mixed-project", "/tmp/mixed-project", "mixed-project"); err != nil {
		t.Fatalf("EnsureProject mixed-project: %v", err)
	}
	for _, row := range []memory.Memory{
		{Category: "convention", Content: "always format the code before committing", Importance: 0.5, Source: "mcp"},
		{Category: "fact", Content: "the server listens on port 4311", Importance: 0.5, Source: "mcp"},
	} {
		if _, err := store.Create(ctx, "mixed-project", row); err != nil {
			t.Fatalf("Create mixed-project: %v", err)
		}
	}
}

func TestOverdueResolveOnlyIgnoresStandingCategoryRows(t *testing.T) {
	store, dataDir := overdueTestStore(t)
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
	if !strings.Contains(out, ": 1 consolidatable memories") {
		t.Errorf("the overdue count must count only rows resolve can clear:\n%s", out)
	}
}

func TestOverdueReflectStillCountsStandingCategoryRows(t *testing.T) {
	store, dataDir := overdueTestStore(t)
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
