package mcpinit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/config"
	"github.com/wcatz/ghost/internal/memory"
)

func TestSessionPassiveBudgetHonoursCategoryWeightsForGlobal(t *testing.T) {
	xdgHome := t.TempDir()
	ghostDir := filepath.Join(xdgHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT OR IGNORE INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`)
	exec(`INSERT INTO projects (id, path, name) VALUES ('p1', '/tmp/p1', 'p1')`)

	stamp := "2026-01-02 12:00:00"
	seed := func(project, prefix string) {
		n := 0
		add := func(category string, count int) {
			for i := 0; i < count; i++ {
				id := fmt.Sprintf("%s%s%02d", prefix, category[:4], n)
				content := fmt.Sprintf("%s %s %02d", prefix, category, i)
				exec(`INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
					VALUES (?, ?, ?, ?, 'manual', 0.5, ?, ?)`,
					id, project, category, content, stamp, stamp)
				n++
			}
		}
		add("convention", 8)
		add("preference", 4)
		add("gotcha", 4)
	}
	seed("p1", "p")
	seed("_global", "g")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	load := func(weights map[string]float64) ([]sessionMemory, []sessionMemory) {
		t.Helper()
		cfg := &config.Config{Injection: config.DefaultInjectionConfig()}
		cfg.Injection.BehaviorFloor = 8
		cfg.Injection.CategoryWeights = weights
		rdb, err := memory.OpenReadDB(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer rdb.Close() //nolint:errcheck
		store := sessionStore(rdb)
		now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		memories, globals, _ := loadSessionPassive(context.Background(), store, cfg, "p1", now, nil, "", &sessionFrame{})
		return memories, globals
	}

	ids := func(rows []sessionMemory) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}

	_, globalsNoWeights := load(nil)
	_, globalsWeighted := load(map[string]float64{
		"gotcha":     1000,
		"preference": 1000,
		"convention": 0.001,
	})

	// Sanity: project ordering responds to category_weights (existing behavior).
	projectNoWeights, _ := load(nil)
	projectWeighted, _ := load(map[string]float64{
		"gotcha":     1000,
		"preference": 1000,
		"convention": 0.001,
	})
	if fmt.Sprint(ids(projectNoWeights)) == fmt.Sprint(ids(projectWeighted)) {
		t.Fatalf("project order should change with category_weights; got same order %v", ids(projectNoWeights))
	}

	if fmt.Sprint(ids(globalsNoWeights)) == fmt.Sprint(ids(globalsWeighted)) {
		t.Fatalf("global order should change with category_weights; got same order %v", ids(globalsNoWeights))
	}

	// With weights, gotcha/preference rows should rank ahead of convention rows.
	first := ids(globalsWeighted)
	seenConvention := false
	for _, id := range first {
		// IDs are like gconv00, gpref08, ggotc12
		isConvention := len(id) >= 5 && id[1:5] == "conv"
		isPreferred := len(id) >= 5 && (id[1:5] == "pref" || id[1:5] == "gotc")
		if isConvention {
			seenConvention = true
		}
		if seenConvention && isPreferred {
			t.Fatalf("weighted global order placed %s after a convention row: %v", id, first)
		}
	}
}
