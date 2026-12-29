package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// seedStandingConsolidatableRows fills project with n consolidatable rows in
// refusalCategory, retained at the project tier.
func seedStandingConsolidatableRows(t *testing.T, dbPath, project, category string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	s := memory.NewStore(db, nil)
	if err := s.EnsureProject(context.Background(), project, "/nonexistent/"+project, project); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < n; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, ?, ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			project, category, fmt.Sprintf("standing rule %05d", i)); err != nil {
			t.Fatalf("insert row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}
}

func TestConsolidationBoundStandingOnlyWording(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		skipUnchanged, apply bool
		wantPrefix           string
		wantRefuse           bool
	}{
		{"refusal", false, false, "error: ", true},
		{"skip", true, true, "reflect: skipping", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, refuse := consolidationBound("proj", 2001, tc.skipUnchanged, tc.apply, true)
			if refuse != tc.wantRefuse {
				t.Fatalf("refuse = %v, want %v", refuse, tc.wantRefuse)
			}
			if !strings.HasPrefix(line, tc.wantPrefix) {
				t.Errorf("line %q does not start with %q", line, tc.wantPrefix)
			}
			if strings.Contains(line, "ghost resolve") || strings.Contains(line, "ghost prune") {
				t.Errorf("standing-only bound sentence recommends a remedy that removes nothing: %q", line)
			}
			if strings.Contains(line, "recategorize") {
				t.Errorf("standing-only bound sentence recommends recategorizing, which leaves the count unchanged: %q", line)
			}
			if strings.Contains(line, "are all standing-category") {
				t.Errorf("standing over-bound bound sentence claims every memory is standing-category: %q", line)
			}
			for _, want := range []string{"2001 consolidatable memories, above the 2000 limit", "more than 2000", "standing", "convention", "preference", "delete or pin", "ghost reflect <project> --apply"} {
				if !strings.Contains(line, want) {
					t.Errorf("standing-only bound sentence missing %q: %q", want, line)
				}
			}
		})
	}
}

// TestOverBoundStandingProjectDoesNotRecommendResolveOrPrune runs both the
// manual form and the lifecycle form of `ghost reflect` over a project whose
// 2001 consolidatable rows are all convention rows. The bound outcome is
// unchanged, but the sentence names the standing category and manual
// reduction instead of the two shrink commands that remove nothing.
func TestOverBoundStandingProjectDoesNotRecommendResolveOrPrune(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	const project = "standing-project"
	home := t.TempDir()
	seedStandingConsolidatableRows(t, filepath.Join(home, "data", "ghost", "ghost.db"), project, "convention", 2001)

	assertStandingBound := func(label, out string) {
		t.Helper()
		if strings.Contains(out, "ghost resolve") || strings.Contains(out, "ghost prune") {
			t.Errorf("%s recommends a remedy that removes nothing:\n%s", label, out)
		}
		if strings.Contains(out, "recategorize") {
			t.Errorf("%s recommends recategorizing, which leaves the count unchanged:\n%s", label, out)
		}
		if strings.Contains(out, "are all standing-category") {
			t.Errorf("%s claims every memory is standing-category:\n%s", label, out)
		}
		for _, want := range []string{"2001 consolidatable memories", "more than 2000", "standing", "convention", "preference", "delete", "pin", "above the 2000 limit"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing %q:\n%s", label, want, out)
			}
		}
	}

	code, stdout, stderr := reflectBinaryRunOut(t, bin, home, project, "--apply", "--require-llm", "--source", "claude-code")
	if code != 1 {
		t.Fatalf("manual reflect exit = %d, want 1; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	assertStandingBound("manual refusal", stderr)

	code, stdout, stderr = reflectBinaryRunOut(t, bin, home, project, "--tier", "sqlite", "--apply", "--skip-unchanged")
	if code != 0 {
		t.Fatalf("lifecycle reflect exit = %d, want 0; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "reflect: skipping") {
		t.Errorf("lifecycle form did not report the bound skip:\n%s", stdout)
	}
	assertStandingBound("lifecycle skip", stdout)
}

// TestOverBoundMixedStandingProjectDoesNotRecommendResolveOrPrune covers a
// project with more than 2000 non-session standing rows plus a few fact rows:
// the shrink commands cannot remove enough standing rows to reach the bound,
// so the manual-reduction wording must be chosen even though the project also
// holds other categories, and it must not claim every row is standing.
func TestOverBoundMixedStandingProjectDoesNotRecommendResolveOrPrune(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the ghost binary")
	}
	bin := buildGhostForBoundTest(t)
	const project = "mixed-standing-project"
	home := t.TempDir()
	seedMixedStandingAndFacts(t, filepath.Join(home, "data", "ghost", "ghost.db"), project, 2001, 3)

	assertMixedBound := func(label, out string) {
		t.Helper()
		if strings.Contains(out, "ghost resolve") || strings.Contains(out, "ghost prune") {
			t.Errorf("%s recommends a remedy that removes too few rows:\n%s", label, out)
		}
		if strings.Contains(out, "recategorize") {
			t.Errorf("%s recommends recategorizing, which leaves the count unchanged:\n%s", label, out)
		}
		if strings.Contains(out, "are all standing-category") {
			t.Errorf("%s claims every memory is standing-category:\n%s", label, out)
		}
		for _, want := range []string{"2004 consolidatable memories", "more than 2000", "standing", "convention", "preference", "delete", "pin", "above the 2000 limit"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s missing %q:\n%s", label, want, out)
			}
		}
	}

	code, stdout, stderr := reflectBinaryRunOut(t, bin, home, project, "--apply", "--require-llm", "--source", "claude-code")
	if code != 1 {
		t.Fatalf("manual reflect exit = %d, want 1; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	assertMixedBound("manual refusal", stderr)

	code, stdout, stderr = reflectBinaryRunOut(t, bin, home, project, "--tier", "sqlite", "--apply", "--skip-unchanged")
	if code != 0 {
		t.Fatalf("lifecycle reflect exit = %d, want 0; stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "reflect: skipping") {
		t.Errorf("lifecycle form did not report the bound skip:\n%s", stdout)
	}
	assertMixedBound("lifecycle skip", stdout)
}

func seedMixedStandingAndFacts(t *testing.T, dbPath, project string, standing, facts int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	s := memory.NewStore(db, nil)
	if err := s.EnsureProject(context.Background(), project, "/nonexistent/"+project, project); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 0; i < standing; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'convention', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			project, fmt.Sprintf("standing rule %05d", i)); err != nil {
			t.Fatalf("insert standing row %d: %v", i, err)
		}
	}
	for i := 0; i < facts; i++ {
		if _, err := tx.Exec(
			`INSERT INTO memories (project_id, category, content, source, retention, importance, created_at, updated_at)
			 VALUES (?, 'fact', ?, 'mcp', 'project', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
			project, fmt.Sprintf("fact %05d", i)); err != nil {
			t.Fatalf("insert fact row %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}
}
