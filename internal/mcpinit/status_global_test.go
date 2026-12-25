package mcpinit

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

// TestStatusReportsGlobal seeds a sandbox store with _global near-duplicate
// rows and asserts `ghost mcp status` (via reportGlobalConsolidation) renders
// the _global section with the right counts and the consolidate-global pointer.
func TestStatusReportsGlobal(t *testing.T) {
	t.Run("reports consolidatable _global rows and clusters", func(t *testing.T) {
		statusEnv(t)
		root := t.TempDir()
		dataHome := filepath.Join(root, "data")
		dataDir := filepath.Join(dataHome, "ghost")
		dbPath := storeAt(t, dataDir)
		t.Setenv("XDG_DATA_HOME", dataHome)

		db, err := memory.OpenDB(dbPath)
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
		ctx := context.Background()
		if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
			_ = db.Close()
			t.Fatalf("EnsureProject _global: %v", err)
		}
		if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category:   "preference",
			Content:    "always run go vet before committing any change",
			Importance: 0.9,
			Source:     "reflection",
		}); err != nil {
			_ = db.Close()
			t.Fatalf("create global1: %v", err)
		}
		if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category:   "preference",
			Content:    "always run go vet before committing a change",
			Importance: 0.5,
			Source:     "reflection",
		}); err != nil {
			_ = db.Close()
			t.Fatalf("create global2: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}

		db, err = memory.OpenReadDB(dbPath)
		if err != nil {
			t.Fatalf("open read db: %v", err)
		}
		store = memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
		defer store.Close() //nolint:errcheck

		var out bytes.Buffer
		reportGlobalConsolidation(&out, store)
		text := out.String()
		if !strings.Contains(text, "_global:") {
			t.Fatalf("missing _global section:\n%s", text)
		}
		if !strings.Contains(text, "2 memories, 2 reflection-written consolidatable, 1 near-duplicate cluster(s) covering 2 rows") {
			t.Errorf("wrong _global counts:\n%s", text)
		}
		if !strings.Contains(text, "ghost maintenance consolidate-global --apply") {
			t.Errorf("missing consolidate-global pointer:\n%s", text)
		}
		if !strings.Contains(text, "! _global:") {
			t.Errorf("expected ! line when clusters exist:\n%s", text)
		}
	})

	t.Run("absent when _global has nothing to consolidate", func(t *testing.T) {
		statusEnv(t)
		root := t.TempDir()
		dataHome := filepath.Join(root, "data")
		dataDir := filepath.Join(dataHome, "ghost")
		dbPath := storeAt(t, dataDir)
		t.Setenv("XDG_DATA_HOME", dataHome)

		db, err := memory.OpenDB(dbPath)
		if err != nil {
			t.Fatalf("open db: %v", err)
		}
		store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
		ctx := context.Background()
		if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
			_ = db.Close()
			t.Fatalf("EnsureProject _global: %v", err)
		}
		// No reflection rows — nothing consolidatable.
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}

		db, err = memory.OpenReadDB(dbPath)
		if err != nil {
			t.Fatalf("open read db: %v", err)
		}
		store = memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
		defer store.Close() //nolint:errcheck

		var out bytes.Buffer
		reportGlobalConsolidation(&out, store)
		text := out.String()
		if !strings.Contains(text, "_global:") {
			t.Fatalf("missing _global section when empty:\n%s", text)
		}
		if !strings.Contains(text, "0 reflection-written consolidatable") {
			t.Errorf("should report 0 reflection-written consolidatable when empty:\n%s", text)
		}
		if strings.Contains(text, "consolidate-global --apply") {
			t.Errorf("should not show consolidate pointer when nothing to consolidate:\n%s", text)
		}
		if strings.Contains(text, "! _global:") {
			t.Errorf("should be - line, not !, when nothing to fold:\n%s", text)
		}
	})
}

func TestStatusGlobalMCPSourceDoesNotContradictNearDuplicates(t *testing.T) {
	statusEnv(t)
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	dataDir := filepath.Join(dataHome, "ghost")
	dbPath := storeAt(t, dataDir)
	t.Setenv("XDG_DATA_HOME", dataHome)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		_ = db.Close()
		t.Fatalf("EnsureProject _global: %v", err)
	}
	if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
		Category:   "preference",
		Content:    "always run go vet before committing any change",
		Importance: 0.9,
		Source:     "mcp",
	}); err != nil {
		_ = db.Close()
		t.Fatalf("create global1: %v", err)
	}
	if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
		Category:   "preference",
		Content:    "always run go vet before committing a change",
		Importance: 0.5,
		Source:     "mcp",
	}); err != nil {
		_ = db.Close()
		t.Fatalf("create global2: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	var buf strings.Builder
	reportGlobalConsolidation(&buf, store)
	text := buf.String()
	if !strings.Contains(text, "_global:") && !strings.Contains(text, "_global ") {
		t.Fatalf("_global line missing:\n%s", text)
	}
	if !strings.Contains(text, "reflection-written consolidatable") {
		t.Fatalf("_global line not labelled reflection-written:\n%s", text)
	}
	if strings.Contains(text, "no near-duplicate clusters") {
		t.Fatalf("_global line must not claim no near-duplicate clusters when pairs exist:\n%s", text)
	}
	if !strings.Contains(text, "Near duplicates:") {
		t.Fatalf("status must list the _global near-duplicate pair under Near duplicates:\n%s", text)
	}
	if !strings.Contains(text, "1 live near-duplicate pair(s) in _global") {
		t.Fatalf("status must count the _global near-duplicate pair:\n%s", text)
	}
	if !strings.Contains(text, "ghost reflect _global --apply") {
		t.Fatalf("status near-duplicates line must name the reflect repair for mcp rows:\n%s", text)
	}
	if strings.Contains(text, "consolidate-global --apply") {
		t.Fatalf("status must not suggest consolidate-global for mcp rows it cannot fold:\n%s", text)
	}
}

func TestStatusNearDuplicateScanCappedWithoutPair(t *testing.T) {
	statusEnv(t)
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	dataDir := filepath.Join(dataHome, "ghost")
	dbPath := storeAt(t, dataDir)
	t.Setenv("XDG_DATA_HOME", dataHome)

	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		_ = db.Close()
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin: %v", err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	insert := func(content string, offset int) {
		t.Helper()
		stamp := base.Add(time.Duration(offset) * time.Second).Format("2006-01-02 15:04:05")
		if _, err := tx.Exec(`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
			memory.GlobalProjectID, "preference", content, "reflection", 0.9, stamp, stamp); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert: %v", err)
		}
	}
	for i := 0; i < memory.MaxNearDuplicateScanRows; i++ {
		insert(fmt.Sprintf("rule%05d", i), i)
	}
	insert("duppair", memory.MaxNearDuplicateScanRows)
	insert("duppair", memory.MaxNearDuplicateScanRows+1)
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatalf("commit: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	db, err = memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("open read db: %v", err)
	}
	store = memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer store.Close() //nolint:errcheck

	var out bytes.Buffer
	reportGlobalConsolidation(&out, store)
	text := out.String()
	if !strings.Contains(text, fmt.Sprintf("! near-duplicate scan capped at %d rows for _global", memory.MaxNearDuplicateScanRows)) {
		t.Fatalf("capped scan without a scanned pair must disclose the row bound:\n%s", text)
	}
	if strings.Contains(text, "! Near duplicates:") {
		t.Fatalf("no pair was found within the scanned prefix, so no Near duplicates line should print:\n%s", text)
	}
}

func TestStatusReportsGlobalTruncatedPlan(t *testing.T) {
	statusEnv(t)
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	dataDir := filepath.Join(dataHome, "ghost")
	dbPath := storeAt(t, dataDir)
	t.Setenv("XDG_DATA_HOME", dataHome)

	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		_ = db.Close()
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < reflection.MaxConsolidationInput+1; i++ {
		if _, err := tx.Exec(`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
			memory.GlobalProjectID, "preference", "always run go vet before committing any change", "reflection", 0.9, "2026-01-01 00:00:00", "2026-01-01 00:00:00"); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatalf("commit: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	db, err = memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("open read db: %v", err)
	}
	store = memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer store.Close() //nolint:errcheck

	var out bytes.Buffer
	reportGlobalConsolidation(&out, store)
	text := out.String()
	if !strings.Contains(text, "planning considered the first") {
		t.Fatalf("missing truncation line:\n%s", text)
	}
}
