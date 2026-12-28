package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSortAsOfRowsOrdersByCompositeScoreThenTieBreaks(t *testing.T) {
	at := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	rows := []AsOfRow{
		{Memory: Memory{ID: "b", Category: "preference", Importance: 0.5, CreatedAt: "2026-04-01 00:00:00", Content: "b"}},
		{Memory: Memory{ID: "a", Category: "preference", Importance: 0.5, CreatedAt: "2026-04-01 00:00:00", Content: "a"}},
		{Memory: Memory{ID: "c", Category: "preference", Importance: 0.5, CreatedAt: "2026-05-01 00:00:00", Content: "c"}},
		{Memory: Memory{ID: "d", Category: "preference", Importance: 0.7, CreatedAt: "2026-01-01 00:00:00", Content: "d"}},
		{Memory: Memory{ID: "e", Category: "pattern", Importance: 0.9, CreatedAt: "2026-01-01 00:00:00", Content: "e"}},
	}
	sortAsOfRows(rows, at)
	want := []string{"d", "c", "a", "b", "e"}
	for i, id := range want {
		if rows[i].ID != id {
			t.Fatalf("rows[%d].ID = %q, want %q (order %v)", i, rows[i].ID, id, rowIDs(rows))
		}
	}
}

func rowIDs(rows []AsOfRow) []string {
	ids := make([]string, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	return ids
}

// sortAsOfRows must compute each row's decay once, not once per comparison, and
// a category that never decays must not pay for the content date scan at all.
// The baseline is one date scan per row on the same content, so the assertion
// scales with the machine rather than an absolute duration.
func TestSortAsOfRowsDoesNotRescanContentPerComparison(t *testing.T) {
	at := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	const n = 4000
	prefContent := "fact " + strings.Repeat("lorem ipsum dolor sit amet ", 150)

	start := time.Now()
	for i := 0; i < n; i++ {
		if ContentCarriesDate(prefContent) {
			t.Fatal("preference content carries no date")
		}
	}
	oneScanPerRow := time.Since(start)

	prefRows := make([]AsOfRow, n)
	for i := range prefRows {
		prefRows[i] = AsOfRow{Memory: Memory{
			ID:         fmt.Sprintf("p-%05d", (i*7919)%n),
			Category:   "preference",
			Importance: 0.5,
			Content:    prefContent,
			CreatedAt:  "2026-01-01 00:00:00",
		}}
	}
	start = time.Now()
	sortAsOfRows(prefRows, at)
	prefElapsed := time.Since(start)
	if prefElapsed > oneScanPerRow/2 {
		t.Fatalf("sorting %d preference rows took %v, baseline one scan per row is %v: decay or the date scan ran per comparison",
			n, prefElapsed, oneScanPerRow)
	}
	for i := 1; i < len(prefRows); i++ {
		if prefRows[i-1].ID > prefRows[i].ID {
			t.Fatalf("preference rows not ordered by id at %d: %q > %q", i, prefRows[i-1].ID, prefRows[i].ID)
		}
	}

	factContent := prefContent + " 2026-01-15"
	start = time.Now()
	for i := 0; i < n; i++ {
		if !ContentCarriesDate(factContent) {
			t.Fatal("dated fact content carries no date")
		}
	}
	factOneScanPerRow := time.Since(start)

	factRows := make([]AsOfRow, n)
	for i := range factRows {
		factRows[i] = AsOfRow{Memory: Memory{
			ID:         fmt.Sprintf("f-%05d", (i*7919)%n),
			Category:   "fact",
			Importance: 0.5,
			Content:    factContent,
			CreatedAt:  "2026-01-01 00:00:00",
		}}
	}
	start = time.Now()
	sortAsOfRows(factRows, at)
	factElapsed := time.Since(start)
	if factElapsed > 4*factOneScanPerRow {
		t.Fatalf("sorting %d dated fact rows took %v, baseline one scan per row is %v: decay ran per comparison",
			n, factElapsed, factOneScanPerRow)
	}
	for i := 1; i < len(factRows); i++ {
		if factRows[i-1].ID > factRows[i].ID {
			t.Fatalf("dated fact rows not ordered by id at %d: %q > %q", i, factRows[i-1].ID, factRows[i].ID)
		}
	}
}
