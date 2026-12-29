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

	"github.com/wcatz/ghost/internal/memory"
)

// TestReflectOverBoundStandingOnlyDoesNotRecommendResolveOrPrune covers the
// over-bound project whose rows are all standing-category rows: the retirement
// and pruning passes remove none of them, so the status finding must not send
// the operator to run the shrink commands.
func TestReflectOverBoundStandingOnlyDoesNotRecommendResolveOrPrune(t *testing.T) {
	statusEnv(t)
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	dataDir := filepath.Join(dataHome, "ghost")
	dbPath := storeAt(t, dataDir)
	t.Setenv("XDG_DATA_HOME", dataHome)

	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "standing", "/tmp/standing", "standing-project"); err != nil {
		_ = db.Close()
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 2001; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'convention', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			"standing", fmt.Sprintf("standing rule %05d", i)); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert row %d: %v", i, err)
		}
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
		t.Fatalf("OpenReadDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	store = memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var buf bytes.Buffer
	reportReflectOverBound(&buf, store)
	out := buf.String()
	if !strings.Contains(out, "above the 2000 consolidatable-memory limit") {
		t.Fatalf("missing over-bound finding:\n%s", out)
	}
	if !strings.Contains(out, "standing-project") || !strings.Contains(out, "2001 consolidatable memories") {
		t.Errorf("over-bound finding lost the project or count:\n%s", out)
	}
	if strings.Contains(out, "ghost resolve") || strings.Contains(out, "ghost prune") {
		t.Errorf("over-bound standing finding recommends a remedy that removes nothing:\n%s", out)
	}
	if strings.Contains(out, "recategorize") {
		t.Errorf("over-bound standing finding recommends recategorizing, which leaves the count unchanged:\n%s", out)
	}
	if strings.Contains(out, "are all standing-category") {
		t.Errorf("over-bound standing finding claims every memory is standing-category:\n%s", out)
	}
	for _, want := range []string{"more than 2000", "standing", "convention", "preference", "delete", "pin", "ghost reflect <project> --apply"} {
		if !strings.Contains(out, want) {
			t.Errorf("over-bound standing finding missing %q:\n%s", want, out)
		}
	}
}

// TestReflectOverBoundMixedStandingDoesNotRecommendResolveOrPrune covers an
// over-bound project with more than 2000 standing rows plus a few fact rows:
// resolve and prune cannot remove enough rows to reach the bound, so the
// finding takes the manual-reduction wording without claiming every row is
// standing.
func TestReflectOverBoundMixedStandingDoesNotRecommendResolveOrPrune(t *testing.T) {
	statusEnv(t)
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	dataDir := filepath.Join(dataHome, "ghost")
	dbPath := storeAt(t, dataDir)
	t.Setenv("XDG_DATA_HOME", dataHome)

	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "mixed", "/tmp/mixed", "mixed-project"); err != nil {
		_ = db.Close()
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 2001; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'convention', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			"mixed", fmt.Sprintf("standing rule %05d", i)); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'fact', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			"mixed", fmt.Sprintf("fact %05d", i)); err != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("insert fact %d: %v", i, err)
		}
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
		t.Fatalf("OpenReadDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	store = memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var buf bytes.Buffer
	reportReflectOverBound(&buf, store)
	out := buf.String()
	if !strings.Contains(out, "above the 2000 consolidatable-memory limit") {
		t.Fatalf("missing over-bound finding:\n%s", out)
	}
	if !strings.Contains(out, "mixed-project") || !strings.Contains(out, "2004 consolidatable memories") {
		t.Errorf("over-bound finding lost the project or total count:\n%s", out)
	}
	if strings.Contains(out, "ghost resolve") || strings.Contains(out, "ghost prune") {
		t.Errorf("over-bound mixed finding recommends a remedy that removes too few rows:\n%s", out)
	}
	if strings.Contains(out, "recategorize") {
		t.Errorf("over-bound mixed finding recommends recategorizing, which leaves the count unchanged:\n%s", out)
	}
	if strings.Contains(out, "are all standing-category") {
		t.Errorf("over-bound mixed finding claims every memory is standing-category:\n%s", out)
	}
	for _, want := range []string{"more than 2000", "standing", "convention", "preference", "delete", "pin", "ghost reflect <project> --apply"} {
		if !strings.Contains(out, want) {
			t.Errorf("over-bound mixed finding missing %q:\n%s", want, out)
		}
	}
}
