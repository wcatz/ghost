package assemble

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// A pinned row the host already carries leaves no kept row to name its
// replacement, so only the retriever's SupersederReserved mark keeps the newer note
// past a category cap that another pinned row has filled.
func TestRunCategoryCapKeepsReplacementOfCoveredPinnedRow(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "covered-pin.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "proj", "proj", "proj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	for _, r := range []struct {
		id, content string
		importance  float64
		pinned      bool
	}{
		{"other_pin", "database configuration pooling", 0.9, true},
		{"old_pin", "database configuration retry", 0.4, true},
		{"new_note", "database configuration vacuum", 0.6, false},
		{"extra", "database configuration timeout", 0.2, false},
	} {
		if _, err := db.Exec(
			`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			 VALUES (?, 'proj', 'fact', ?, 'manual', ?, ?, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
			r.id, r.content, r.importance, r.pinned,
		); err != nil {
			t.Fatalf("insert %s: %v", r.id, err)
		}
	}
	if err := st.CreateLink(ctx, "new_note", "old_pin", "supersedes", 1, "manual"); err != nil {
		t.Fatalf("link: %v", err)
	}

	req := categoryCapPassiveRequest()
	req.Covered = func(c memory.Candidate) bool { return c.ID == "old_pin" }
	res := run(t, st, req)

	if got := itemIDs(res.Items); !eq(got, []string{"other_pin", "new_note"}) {
		t.Fatalf("items = %v, want [other_pin new_note]", got)
	}
}
