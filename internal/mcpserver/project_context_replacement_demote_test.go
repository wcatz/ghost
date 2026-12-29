package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestProjectContextDoesNotPromoteDemotedReplacement reproduces a demoted
// near-duplicate loser that is also named as a lexical replacement of an older
// row: replacement ordering must not move it back ahead of unpaired rows.
func TestProjectContextDoesNotPromoteDemotedReplacement(t *testing.T) {
	st, db := newPinStore(t)
	insert := func(id, content string, importance float64, stamp string) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'vproj', 'fact', ?, 'manual', ?, ?, ?)`,
			id, content, importance, stamp, stamp); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	const dupContent = "service gateway listens on port 5433 with timeout 30"
	insert("W", dupContent, 0.99, "2026-01-20 00:00:00")
	insert("L", dupContent, 0.95, "2026-01-20 00:00:00")
	insert("O", "service gateway listens on port 5432 with timeout 30", 0.90, "2026-01-10 00:00:00")
	for i := 0; i < 10; i++ {
		insert(fmt.Sprintf("bulk%02d", i),
			fmt.Sprintf("distinct unrelated fact number %02d", i), 0.50-float64(i)*0.01, "2026-01-05 00:00:00")
	}
	if err := st.CreateLink(context.Background(), "W", "L", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	text, err := ProjectContextAt(context.Background(), st, "vproj", 4, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	for _, want := range []string{"`W`", "`O`", "`bulk00`", "`bulk01`"} {
		if !strings.Contains(text, want) {
			t.Errorf("%s is missing:\n%s", want, text)
		}
	}
	if strings.Contains(text, "`L`") {
		t.Errorf("the demoted replacement L was promoted ahead of unpaired rows:\n%s", text)
	}
}

// TestProjectContextDoesNotPromoteDemotedOlderReplacement covers the other
// side of a lexical pair: the demoted near-duplicate is the older row, and a
// newer row naming it as predecessor must not lift it ahead of unpaired rows.
func TestProjectContextDoesNotPromoteDemotedOlderReplacement(t *testing.T) {
	st, db := newPinStore(t)
	insert := func(id, content string, importance float64, stamp string) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'vproj', 'fact', ?, 'manual', ?, ?, ?)`,
			id, content, importance, stamp, stamp); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	insert("W", "service gateway listens on port 5433 with timeout 30", 0.99, "2026-01-20 00:00:00")
	insert("L", "service gateway listens on port 5433 with timeout 30", 0.95, "2026-01-20 00:00:00")
	insert("O", "service gateway listens on port 5432 with timeout 30", 0.90, "2026-01-10 00:00:00")
	insert("N", "service gateway listens on port 5434 with timeout 30", 0.97, "2026-01-25 00:00:00")
	for i := 0; i < 10; i++ {
		insert(fmt.Sprintf("bulk%02d", i),
			fmt.Sprintf("distinct unrelated fact number %02d", i), 0.50-float64(i)*0.01, "2026-01-05 00:00:00")
	}
	if err := st.CreateLink(context.Background(), "W", "L", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	text, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	row := func(id string) string { return "\n- [fact] `" + id + "`" }
	loser := strings.Index(text, row("L"))
	if loser < 0 {
		t.Fatalf("the demoted loser L is missing:\n%s", text)
	}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("bulk%02d", i)
		if at := strings.Index(text, row(id)); at < 0 {
			t.Errorf("%s is missing:\n%s", id, text)
		} else if at > loser {
			t.Errorf("the demoted loser L was promoted ahead of %s:\n%s", id, text)
		}
	}
}
