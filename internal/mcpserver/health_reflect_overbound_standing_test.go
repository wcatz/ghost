package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestHealthOverBoundStandingOnlyDoesNotRecommendResolveOrPrune covers the
// ghost_health Reflect block when every consolidatable memory in the
// over-bound project is a standing-category row: the block must name the
// standing categories and the manual reduction, not the two shrink commands
// that leave the corpus unchanged.
func TestHealthOverBoundStandingOnlyDoesNotRecommendResolveOrPrune(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "standing", "/tmp/standing", "standing-project"); err != nil {
		t.Fatalf("EnsureProject standing: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 2001; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'convention', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			"standing", fmt.Sprintf("standing rule %05d", i)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	out := ghostHealthText(t, srv)
	section := healthSectionFrom(t, out, "**Reflect:**")
	if !strings.Contains(section, "above the 2000 consolidatable-memory limit") {
		t.Fatalf("missing over-bound Reflect section:\n%s", section)
	}
	if !strings.Contains(section, "standing-project") || !strings.Contains(section, "2001 consolidatable memories") {
		t.Errorf("over-bound Reflect section lost the project or count:\n%s", section)
	}
	if strings.Contains(section, "ghost resolve") || strings.Contains(section, "ghost prune") {
		t.Errorf("over-bound standing Reflect section recommends a remedy that removes nothing:\n%s", section)
	}
	if strings.Contains(section, "recategorize") {
		t.Errorf("over-bound standing Reflect section recommends recategorizing, which leaves the count unchanged:\n%s", section)
	}
	if strings.Contains(section, "are all standing-category") {
		t.Errorf("over-bound standing Reflect section claims every memory is standing-category:\n%s", section)
	}
	for _, want := range []string{"more than 2000", "standing", "convention", "preference", "delete", "pin", "ghost reflect <project> --apply"} {
		if !strings.Contains(section, want) {
			t.Errorf("over-bound standing Reflect section missing %q:\n%s", want, section)
		}
	}
}

// TestHealthOverBoundMixedStandingDoesNotRecommendResolveOrPrune covers the
// ghost_health Reflect block when an over-bound project has more than 2000
// standing-category rows plus a few fact rows: the two shrink commands cannot
// remove enough standing rows to reach the bound, so the block must name the
// standing categories and manual reduction without claiming every row is
// standing.
func TestHealthOverBoundMixedStandingDoesNotRecommendResolveOrPrune(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "mixed", "/tmp/mixed", "mixed-project"); err != nil {
		t.Fatalf("EnsureProject mixed: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < 2001; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'convention', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			"mixed", fmt.Sprintf("standing rule %05d", i)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'fact', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			"mixed", fmt.Sprintf("fact %05d", i)); err != nil {
			_ = tx.Rollback()
			t.Fatalf("insert fact %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	out := ghostHealthText(t, srv)
	section := healthSectionFrom(t, out, "**Reflect:**")
	if !strings.Contains(section, "above the 2000 consolidatable-memory limit") {
		t.Fatalf("missing over-bound Reflect section:\n%s", section)
	}
	if !strings.Contains(section, "mixed-project") || !strings.Contains(section, "2004 consolidatable memories") {
		t.Errorf("over-bound Reflect section lost the project or total count:\n%s", section)
	}
	if strings.Contains(section, "ghost resolve") || strings.Contains(section, "ghost prune") {
		t.Errorf("over-bound mixed Reflect section recommends a remedy that removes too few rows:\n%s", section)
	}
	if strings.Contains(section, "recategorize") {
		t.Errorf("over-bound mixed Reflect section recommends recategorizing, which leaves the count unchanged:\n%s", section)
	}
	if strings.Contains(section, "are all standing-category") {
		t.Errorf("over-bound mixed Reflect section claims every memory is standing-category:\n%s", section)
	}
	for _, want := range []string{"more than 2000", "standing", "convention", "preference", "delete", "pin", "ghost reflect <project> --apply"} {
		if !strings.Contains(section, want) {
			t.Errorf("over-bound mixed Reflect section missing %q:\n%s", want, section)
		}
	}
}
