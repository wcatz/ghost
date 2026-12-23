package mcpinit

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestRenderSessionContextAtCountsTheGapNoteAgainstTheCap: the unknown-memory
// note is part of the block, so it is part of the block's byte budget. Each case
// first sizes a block to sit within the note's length of the cap, then adds one
// unversioned global row and requires the block with its note to stay under it.
func TestRenderSessionContextAtCountsTheGapNoteAgainstTheCap(t *testing.T) {
	for _, tc := range []struct {
		name    string
		matched bool
	}{
		{name: "no project matched", matched: false},
		{name: "project matched", matched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := time.Now().UTC().Add(time.Hour)
			note := memory.AsOfUnknownNote(1)

			lastRef, render := cappedHistoricalRender(t, at, tc.matched, func(db *sql.DB) {
				created := time.Now().UTC().Add(-2 * time.Hour).Format(memory.StoredStampLayout)
				if _, err := db.Exec(
					`INSERT INTO memories (id, project_id, category, content, source, created_at, updated_at) VALUES (?, ?, 'fact', ?, 'manual', ?, ?)`,
					"unversioned", memory.GlobalProjectID, "a global row with no recorded version", created, created,
				); err != nil {
					t.Fatalf("insert unversioned global: %v", err)
				}
			})

			block := render(lastRef, true)
			if !strings.Contains(block, note) {
				t.Fatalf("the block does not disclose the gap %q:\n%s", note, block)
			}
			if len(block) > sessionStartByteCap {
				t.Errorf("the historical block is %d bytes, over the %d-byte cap", len(block), sessionStartByteCap)
			}
		})
	}
}

// TestRenderSessionContextAtCountsTheReadFailureLineAgainstTheCap: when the
// project's history cannot be read and the global read succeeds, the line saying
// so is part of the block, so the global rows give way to it under the cap.
func TestRenderSessionContextAtCountsTheReadFailureLineAgainstTheCap(t *testing.T) {
	at := time.Now().UTC().Add(time.Hour)

	// A project history row whose importance is not a number fails the scan of
	// the project-scoped read and leaves the global-only read intact.
	lastRef, render := cappedHistoricalRender(t, at, true, func(db *sql.DB) {
		recorded := time.Now().UTC().Add(-time.Hour).Format(memory.StoredStampLayout)
		if _, err := db.Exec(
			`INSERT INTO memory_history (memory_id, project_id, category, content, source, importance, recorded_at, phase)
			 VALUES ('unreadable', 'budgetproj', 'fact', 'an unreadable version', 'manual', 'not-a-number', ?, 'save')`,
			recorded,
		); err != nil {
			t.Fatalf("insert unreadable history: %v", err)
		}
	})

	block := render(lastRef, true)
	if !strings.Contains(block, "This store's recorded history could not be read") {
		t.Fatalf("the block does not say the history read failed:\n%s", block)
	}
	if len(block) > sessionStartByteCap {
		t.Errorf("the historical block is %d bytes, over the %d-byte cap", len(block), sessionStartByteCap)
	}
}

// cappedHistoricalRender returns a renderer of the historical block over a store
// of eight global rows, and the length of the last row's reference that puts the
// block a few bytes short of the cap. The renderer applies extra to the store
// when asked to; matched says whether the rendered directory resolves a project.
func cappedHistoricalRender(t *testing.T, at time.Time, matched bool, extra func(*sql.DB)) (int, func(lastRef int, withExtra bool) string) {
	t.Helper()
	render := func(lastRef int, withExtra bool) string {
		rows := make([]budgetRow, globalsCap)
		for i := range rows {
			n := 500
			if i == len(rows)-1 {
				n = lastRef
			}
			rows[i] = budgetRow{content: budgetContent(i), sourceRef: strings.Repeat("segment/", 200)[:n]}
		}
		dir := budgetStore(t, "budgetproj", nil, rows)
		db, err := memory.OpenDB(filepath.Join(os.Getenv("XDG_DATA_HOME"), "ghost", "ghost.db"))
		if err != nil {
			t.Fatalf("OpenDB: %v", err)
		}
		// A long agent label on every row brings eight globals within reach
		// of the cap.
		for _, table := range []string{"memories", "memory_history"} {
			if _, err := db.Exec(`UPDATE `+table+` SET agent = ?`, strings.Repeat("harness-", 14)); err != nil {
				t.Fatalf("set agent on %s: %v", table, err)
			}
		}
		if !matched {
			dir = filepath.Join(t.TempDir(), "no-project-here")
		}
		if withExtra {
			extra(db)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		return RenderSessionContextAt(dir, &at)
	}

	// Pad the last row's reference until the block without the extra line is
	// a few bytes short of the cap.
	const startRef, margin = 100, 10
	lastRef := startRef + sessionStartByteCap - margin - len(render(startRef, false))
	if lastRef < 0 || lastRef > 1600 {
		t.Fatalf("fixture cannot reach the cap: the last reference would be %d bytes", lastRef)
	}
	if got := len(render(lastRef, false)); got != sessionStartByteCap-margin {
		t.Fatalf("fixture block is %d bytes, want %d", got, sessionStartByteCap-margin)
	}
	return lastRef, render
}
