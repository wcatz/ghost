package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// TestProjectContextDemotesAnUnderCapNearDuplicateBeforeTheByteCapCuts
// reproduces the under-cap passive set whose rendered answer is over the
// response byte cap: the near-duplicate loser must be ranked behind the
// unpaired rows so the byte cut removes it instead of a distinct row.
func TestProjectContextDemotesAnUnderCapNearDuplicateBeforeTheByteCapCuts(t *testing.T) {
	ctx := context.Background()

	t.Run("ghost_project_context", func(t *testing.T) {
		st, db := newPinStore(t)
		dupContent := strings.Repeat("a", 2800)
		for _, row := range []struct {
			id         string
			importance float64
			content    string
		}{
			{"dupA", 0.95, dupContent},
			{"dupB", 0.94, dupContent},
		} {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, 'vproj', 'fact', ?, 'manual', ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
				row.id, row.content, row.importance); err != nil {
				t.Fatalf("insert %s: %v", row.id, err)
			}
		}
		for i := 0; i < 7; i++ {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, 'vproj', 'fact', ?, 'manual', ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
				fmt.Sprintf("solo%d", i), strings.Repeat("b", 2600), 0.90-float64(i)*0.001); err != nil {
				t.Fatalf("insert solo%d: %v", i, err)
			}
		}
		if err := st.CreateLink(ctx, "dupB", "dupA", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
		text, err := ProjectContextAt(ctx, st, "vproj", 20, pinCtxNow)
		if err != nil {
			t.Fatalf("ProjectContextAt: %v", err)
		}
		if len(text) > searchResponseMaxBytes {
			t.Fatalf("answer is %d bytes, over the %d-byte cap", len(text), searchResponseMaxBytes)
		}
		if !strings.Contains(text, "`dupA`") {
			t.Errorf("the winner dupA is missing:\n%s", text)
		}
		if strings.Contains(text, "`dupB`") {
			t.Errorf("the near-duplicate loser dupB was rendered ahead of unpaired rows:\n%s", text)
		}
		for _, want := range []string{"`solo3`"} {
			if !strings.Contains(text, want) {
				t.Errorf("a distinct row %s was cut where the duplicate loser should have been:\n%s", want, text)
			}
		}
	})

	t.Run("project resource", func(t *testing.T) {
		st, db := newPinStore(t)
		dupContent := strings.Repeat("a", 2800)
		for _, row := range []struct {
			id         string
			importance float64
			content    string
		}{
			{"dupA", 0.95, dupContent},
			{"dupB", 0.94, dupContent},
		} {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, 'vproj', 'fact', ?, 'manual', ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
				row.id, row.content, row.importance); err != nil {
				t.Fatalf("insert %s: %v", row.id, err)
			}
		}
		for i := 0; i < 7; i++ {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, 'vproj', 'fact', ?, 'manual', ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
				fmt.Sprintf("solo%d", i), strings.Repeat("b", 2600), 0.90-float64(i)*0.001); err != nil {
				t.Fatalf("insert solo%d: %v", i, err)
			}
		}
		if err := st.CreateLink(ctx, "dupB", "dupA", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
		text, err := ProjectResourceAt(ctx, st, "vproj", pinCtxNow)
		if err != nil {
			t.Fatalf("ProjectResourceAt: %v", err)
		}
		if !strings.Contains(text, "`dupA`") {
			t.Errorf("the winner dupA is missing:\n%s", text)
		}
		if strings.Contains(text, "`dupB`") {
			t.Errorf("the near-duplicate loser dupB was rendered ahead of unpaired rows:\n%s", text)
		}
		if !strings.Contains(text, "`solo3`") {
			t.Errorf("a distinct row solo3 was cut where the duplicate loser should have been:\n%s", text)
		}
	})

	t.Run("ghost://memories/global resource", func(t *testing.T) {
		st, db := newPinStore(t)
		dupContent := strings.Repeat("a", 2600)
		for _, row := range []struct {
			id         string
			importance float64
			content    string
		}{
			{"gdupA", 0.95, dupContent},
			{"gdupB", 0.94, dupContent},
		} {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, '_global', 'fact', ?, 'manual', ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
				row.id, row.content, row.importance); err != nil {
				t.Fatalf("insert %s: %v", row.id, err)
			}
		}
		for i := 0; i < 9; i++ {
			if _, err := db.Exec(`
				INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
				VALUES (?, '_global', 'fact', ?, 'manual', ?, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
				fmt.Sprintf("gsolo%d", i), strings.Repeat("b", 2600), 0.90-float64(i)*0.001); err != nil {
				t.Fatalf("insert gsolo%d: %v", i, err)
			}
		}
		if err := st.CreateLink(ctx, "gdupB", "gdupA", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
		srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
		text := renderGlobalMemoriesResource(t, srv)
		if !strings.Contains(text, "`gdupA`") {
			t.Errorf("the winner gdupA is missing:\n%s", text)
		}
		if strings.Contains(text, "`gdupB`") {
			t.Errorf("the near-duplicate loser gdupB was rendered ahead of unpaired rows:\n%s", text)
		}
		if !strings.Contains(text, "`gsolo3`") {
			t.Errorf("a distinct row gsolo3 was cut where the duplicate loser should have been:\n%s", text)
		}
	})
}
