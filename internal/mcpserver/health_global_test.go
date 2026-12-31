package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

// TestHealthNearDuplicatesAlwaysListsGlobalUnderCap: _global has no
// unattended consolidation path, so its pair line is never one the
// per-project detail cap omits, even when more projects than the scan cap have pairs.
// The cap still holds the detail list at maxHealthNearDuplicateProjects.
func TestHealthNearDuplicatesAlwaysListsGlobalUnderCap(t *testing.T) {
	store, _ := testStoreWithPath(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	other := maxHealthNearDuplicateProjects + 1
	for i := 0; i < other; i++ {
		p := fmt.Sprintf("proj%02d", i)
		if err := store.EnsureProject(ctx, p, filepath.Join(t.TempDir(), p), fmt.Sprintf("a%02d", i)); err != nil {
			t.Fatalf("EnsureProject %s: %v", p, err)
		}
		for _, content := range []string{
			fmt.Sprintf("project%02d alpha beta gamma delta epsilon", i),
			fmt.Sprintf("project%02d alpha beta gamma delta zeta", i),
		} {
			if _, err := store.Create(ctx, p, memory.Memory{
				Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
			}); err != nil {
				t.Fatalf("Create in %s: %v", p, err)
			}
		}
	}
	var globalIDs []string
	for _, content := range []string{
		"global alpha beta gamma delta epsilon",
		"global alpha beta gamma delta zeta",
	} {
		id, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
		})
		if err != nil {
			t.Fatalf("Create in _global: %v", err)
		}
		globalIDs = append(globalIDs, id)
	}

	out := ghostHealthText(t, srv)
	wantHeader := fmt.Sprintf("**Near duplicates:** %d live near-duplicate pair(s) across %d project(s) (scanned %d of %d project(s))",
		maxHealthNearDuplicateScanProjects, maxHealthNearDuplicateScanProjects, maxHealthNearDuplicateScanProjects, other+2)
	if !strings.Contains(out, wantHeader) {
		t.Fatalf("ghost_health near-duplicate header wrong:\n%s", out)
	}
	_, near, ok := strings.Cut(out, "**Near duplicates:**")
	if !ok {
		t.Fatalf("ghost_health missing Near duplicates section:\n%s", out)
	}
	var globalLine string
	details := 0
	for _, line := range strings.Split(near, "\n")[1:] {
		if !strings.HasPrefix(line, "  ") {
			break
		}
		if !strings.HasPrefix(line, "  - ") {
			continue
		}
		details++
		if strings.Contains(line, "global (_global):") {
			globalLine = line
		}
	}
	if globalLine == "" {
		t.Fatalf("ghost_health near-duplicate block omitted _global:\n%s", out)
	}
	for _, id := range globalIDs {
		if !strings.Contains(globalLine, id) {
			t.Errorf("_global near-duplicate line missing pair id %s:\n%s", id, globalLine)
		}
	}
	if details != maxHealthNearDuplicateProjects {
		t.Errorf("near-duplicate detail lines = %d, want cap %d:\n%s", details, maxHealthNearDuplicateProjects, out)
	}
	wantCapped := fmt.Sprintf("_near-duplicate scan capped at %d projects; projects beyond the bound were not scanned", maxHealthNearDuplicateScanProjects)
	if !strings.Contains(near, wantCapped) {
		t.Errorf("near-duplicate block missing %q:\n%s", wantCapped, out)
	}
}

// TestHealthReportsGlobal seeds a sandbox store with _global near-duplicate
// reflection rows and asserts ghost_health renders the _global section with the
// right counts and the consolidate-global pointer. It also asserts the pointer
// is absent when _global has nothing to consolidate.
func TestHealthOverBoundGlobalNearDuplicateWording(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	insert := func(content string, offset int) {
		t.Helper()
		stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(offset) * time.Second).Format("2006-01-02 15:04:05")
		if _, err := tx.Exec(`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
			memory.GlobalProjectID, "fact", content, "mcp", 0.6, stamp, stamp); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert: %v", err)
		}
	}
	insert("global alpha beta gamma delta epsilon", 0)
	insert("global alpha beta gamma delta zeta", 1)
	for i := 2; i < reflection.MaxConsolidationInput+1; i++ {
		insert(fmt.Sprintf("ordinary row %05d unique content", i), i)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	out := ghostHealthText(t, srv)
	if strings.Contains(out, "skipped by unattended reflect") {
		t.Errorf("over-bound line misstates _global as skipped by unattended reflect:\n%s", out)
	}
	if !strings.Contains(out, "Near duplicates:") || !strings.Contains(out, "_global") {
		t.Fatalf("missing near-duplicate/_global reporting:\n%s", out)
	}
	if !strings.Contains(out, "shrink it first") {
		t.Errorf("near-duplicate header should give shrink-first guidance when over the consolidation limit:\n%s", out)
	}
	if !strings.Contains(out, "not consolidated automatically") {
		t.Errorf("over-bound section should say not consolidated automatically:\n%s", out)
	}
}

func TestHealthReportsGlobal(t *testing.T) {
	t.Run("reports consolidatable _global rows and clusters", func(t *testing.T) {
		store, _ := testStoreWithPath(t)
		logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
		srv := New(store, logger, "test")

		ctx := context.Background()
		if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
			t.Fatalf("EnsureProject _global: %v", err)
		}
		if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category:   "preference",
			Content:    "always run go vet before committing any change",
			Importance: 0.9,
			Source:     "reflection",
		}); err != nil {
			t.Fatalf("create global1: %v", err)
		}
		if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category:   "preference",
			Content:    "always run go vet before committing a change",
			Importance: 0.5,
			Source:     "reflection",
		}); err != nil {
			t.Fatalf("create global2: %v", err)
		}

		text := ghostHealthText(t, srv)
		if !strings.Contains(text, "**_global:**") {
			t.Fatalf("ghost_health missing _global section:\n%s", text)
		}
		if !strings.Contains(text, "2 memories, 2 reflection-written consolidatable, 1 near-duplicate cluster(s) covering 2 rows") {
			t.Errorf("ghost_health _global counts wrong:\n%s", text)
		}
		if !strings.Contains(text, "ghost maintenance consolidate-global --apply") {
			t.Errorf("ghost_health _global missing consolidate-global pointer:\n%s", text)
		}
		if !strings.Contains(text, "⚠ 1 cluster(s)") {
			t.Errorf("ghost_health _global missing warning line:\n%s", text)
		}
	})

	t.Run("absent when _global has nothing to consolidate", func(t *testing.T) {
		store, _ := testStoreWithPath(t)
		logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
		srv := New(store, logger, "test")

		ctx := context.Background()
		if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
			t.Fatalf("EnsureProject _global: %v", err)
		}
		// No reflection rows — _global has nothing consolidatable.
		text := ghostHealthText(t, srv)
		if !strings.Contains(text, "**_global:**") {
			t.Fatalf("ghost_health missing _global section when empty:\n%s", text)
		}
		if !strings.Contains(text, "0 reflection-written consolidatable") {
			t.Errorf("ghost_health should report 0 reflection-written consolidatable when empty:\n%s", text)
		}
		if strings.Contains(text, "consolidate-global --apply") {
			t.Errorf("ghost_health should not show consolidate pointer when nothing to consolidate:\n%s", text)
		}
		if strings.Contains(text, "⚠") && strings.Contains(text, "_global") {
			// The warning must not appear for an empty _global.
			if strings.Contains(text, "cluster(s) — run `ghost maintenance consolidate-global") {
				t.Errorf("ghost_health shows warning when nothing to fold:\n%s", text)
			}
		}
	})
}

func TestHealthGlobalMCPSourceDoesNotContradictNearDuplicates(t *testing.T) {
	store, _ := testStoreWithPath(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")

	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
		Category:   "preference",
		Content:    "always run go vet before committing any change",
		Importance: 0.9,
		Source:     "mcp",
	}); err != nil {
		t.Fatalf("create global1: %v", err)
	}
	if _, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{
		Category:   "preference",
		Content:    "always run go vet before committing a change",
		Importance: 0.5,
		Source:     "mcp",
	}); err != nil {
		t.Fatalf("create global2: %v", err)
	}

	text := ghostHealthText(t, srv)
	if !strings.Contains(text, "**Near duplicates:**") {
		t.Fatalf("ghost_health missing Near duplicates section:\n%s", text)
	}
	// Near duplicates must list the _global pair
	if !strings.Contains(text, "_global") || !strings.Contains(text, "pair") {
		t.Fatalf("ghost_health missing _global pair in Near duplicates:\n%s", text)
	}
	// The _global consolidation line must be present and labelled reflection-written
	if !strings.Contains(text, "**_global:**") {
		t.Fatalf("ghost_health missing _global section:\n%s", text)
	}
	if !strings.Contains(text, "reflection-written consolidatable") {
		t.Fatalf("ghost_health _global line not labelled reflection-written:\n%s", text)
	}
	if strings.Contains(text, "no near-duplicate clusters") {
		t.Fatalf("ghost_health must not claim no near-duplicate clusters when Near duplicates lists _global pairs:\n%s", text)
	}
}

func TestHealthNearDuplicateScanCappedWithoutPair(t *testing.T) {
	store, dbPath := testStoreWithPath(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")

	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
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
			"abc123", "fact", content, "mcp", 0.5, stamp, stamp); err != nil {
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

	text := ghostHealthText(t, srv)
	const wantNear = "**Near duplicates:** no live near-duplicate pairs in the scanned rows (scan capped)"
	var nearLine string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "**Near duplicates:**") {
			nearLine = line
			break
		}
	}
	if nearLine != wantNear {
		t.Fatalf("capped no-pairs line = %q, want %q:\n%s", nearLine, wantNear, text)
	}
	if !strings.Contains(text, fmt.Sprintf("near-duplicate scan capped at %d rows for at least one project", memory.MaxNearDuplicateScanRows)) {
		t.Fatalf("capped scan without a scanned pair must disclose the row bound:\n%s", text)
	}
}

func TestHealthNearDuplicateNoPairsUncapped(t *testing.T) {
	store, _ := testStoreWithPath(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")

	text := ghostHealthText(t, srv)
	if !strings.Contains(text, "**Near duplicates:** no live near-duplicate pairs\n") {
		t.Fatalf("uncapped no-pairs line must stay unqualified:\n%s", text)
	}
}

// ghost_health plans a bounded number of _global rows and says so.
func TestHealthReportsGlobalTruncatedPlan(t *testing.T) {
	store, dbPath := testStoreWithPath(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")
	if err := store.EnsureProject(context.Background(), memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < reflection.MaxConsolidationInput+1; i++ {
		if _, err := tx.Exec(`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
			memory.GlobalProjectID, "preference", "always run go vet before committing any change", "reflection", 0.9, "2026-01-01 00:00:00", "2026-01-01 00:00:00"); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	text := ghostHealthText(t, srv)
	want := fmt.Sprintf("_global planning considered the first %d of %d reflection-written consolidatable rows",
		reflection.MaxConsolidationInput, reflection.MaxConsolidationInput+1)
	if !strings.Contains(text, want) {
		t.Fatalf("missing truncation line %q:\n%s", want, text)
	}
}

// A diagnostic read applies the 2,000-row bound in SQL: an _global row past
// the bound whose columns the memory scanner cannot read must not break
// ghost_health.
func TestHealthGlobalPlanDoesNotDecodeRowsPastTheBound(t *testing.T) {
	store, dbPath := testStoreWithPath(t)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")
	if err := store.EnsureProject(context.Background(), memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	tx, err := db.Begin()
	if err != nil {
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
			t.Fatalf("insert: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	text := ghostHealthText(t, srv)
	if strings.Contains(text, "**_global:** could not be read") {
		t.Fatalf("ghost_health read decoded a row past the bound:\n%s", text)
	}
	want := fmt.Sprintf("_global planning considered the first %d of %d reflection-written consolidatable rows",
		reflection.MaxConsolidationInput, reflection.MaxConsolidationInput+1)
	if !strings.Contains(text, want) {
		t.Fatalf("missing truncation line %q:\n%s", want, text)
	}
}
