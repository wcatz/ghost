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

func TestStatusOverBoundGlobalNearDuplicateWording(t *testing.T) {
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
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin: %v", err)
	}
	insert := func(content, source string, offset int) {
		t.Helper()
		stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(offset) * time.Second).Format("2006-01-02 15:04:05")
		if _, err := tx.Exec(`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
			memory.GlobalProjectID, "fact", content, source, 0.6, stamp, stamp); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert: %v", err)
		}
	}
	// Ordinary (non-reflection) consolidatable rows, including one near-duplicate pair.
	insert("global alpha beta gamma delta epsilon", "mcp", 0)
	insert("global alpha beta gamma delta zeta", "mcp", 1)
	for i := 2; i < reflection.MaxConsolidationInput+1; i++ {
		insert(fmt.Sprintf("ordinary row %05d unique content", i), "mcp", i)
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatalf("commit: %v", err)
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

	var buf bytes.Buffer
	reportGlobalConsolidation(&buf, store)
	reportReflectOverBound(&buf, store)
	out := buf.String()

	if !strings.Contains(out, "Near duplicates:") {
		t.Fatalf("missing near-duplicate line:\n%s", out)
	}
	if !strings.Contains(out, "live near-duplicate pair(s) in _global") {
		t.Fatalf("missing _global near-duplicate pair count:\n%s", out)
	}
	if strings.Contains(out, "skipped by unattended reflect") {
		t.Errorf("over-bound line misstates _global as skipped by unattended reflect:\n%s", out)
	}
	if !strings.Contains(out, "above the") || !strings.Contains(out, "2000") {
		t.Errorf("missing over-bound limit wording:\n%s", out)
	}
	if !strings.Contains(out, "_global") {
		t.Errorf("missing _global in over-bound report:\n%s", out)
	}
	// The near-duplicate line must not recommend the refused direct reflect command.
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "Near duplicates:") {
			continue
		}
		if strings.Contains(line, "run `ghost reflect _global --apply` to consolidate") {
			t.Errorf("near-duplicate line recommends a direct reflect command that is refused when _global is over the consolidation limit:\n%s", line)
		}
		if !strings.Contains(line, "over the") || !strings.Contains(line, "bring _global to at most") {
			t.Errorf("near-duplicate line should name the over-limit condition and shrink-first guidance:\n%s", line)
		}
	}
	// The over-bound report should still give the shrink-then-reflect path.
	if !strings.Contains(out, "Then run `ghost reflect <project> --apply`") {
		t.Errorf("missing over-bound shrink-then-reflect guidance:\n%s", out)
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

// A diagnostic read applies the 2,000-row bound in SQL: an _global row past
// the bound whose columns the memory scanner cannot read must not break the
// report.
func TestStatusGlobalPlanDoesNotDecodeRowsPastTheBound(t *testing.T) {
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
	for i := 0; i < reflection.MaxConsolidationInput+1; i++ {
		stamp := base.Add(time.Duration(i) * time.Second).Format("2006-01-02 15:04:05")
		var confidence any
		if i == 0 {
			confidence = "not-a-number"
		}
		if _, err := tx.Exec(`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at, confidence) VALUES (?,?,?,?,?,?,?,?)`,
			memory.GlobalProjectID, "preference", fmt.Sprintf("reflection row %04d", i), "reflection", 0.9, stamp, stamp, confidence); err != nil {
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
	if strings.Contains(text, "! _global: could not be read") {
		t.Fatalf("status read decoded a row past the bound:\n%s", text)
	}
	want := fmt.Sprintf("planning considered the first %d of %d reflection-written consolidatable rows", reflection.MaxConsolidationInput, reflection.MaxConsolidationInput+1)
	if !strings.Contains(text, want) {
		t.Fatalf("missing truncation line %q:\n%s", want, text)
	}
}
