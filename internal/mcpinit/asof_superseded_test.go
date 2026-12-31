package mcpinit

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

func TestHistoricalSessionItemsKeepsSupersededBy(t *testing.T) {
	asOf := time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC)
	rows := []memory.AsOfRow{
		{
			Memory: memory.Memory{
				ID:        "old1",
				ProjectID: "proj",
				Category:  "fact",
				Content:   "old fact",
				Scope:     map[string]string{},
				CreatedAt: "2026-09-01T00:00:00Z",
			},
			SupersededBy: "new1",
		},
		{
			Memory: memory.Memory{
				ID:        "new1",
				ProjectID: "proj",
				Category:  "fact",
				Content:   "new fact",
				Scope:     map[string]string{},
				CreatedAt: "2026-09-02T00:00:00Z",
			},
		},
	}
	items, _, _, notes := historicalSessionItems(rows, "proj", nil, 10, asOf)
	_ = notes
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if len(items[0].SupersededBy) != 1 || items[0].SupersededBy[0] != "new1" {
		t.Fatalf("SupersededBy = %v, want [new1]", items[0].SupersededBy)
	}
	if len(items[1].SupersededBy) != 0 {
		t.Fatalf("new row SupersededBy = %v, want empty", items[1].SupersededBy)
	}
}

func addSupersedesLink(t *testing.T, newer, older string) {
	t.Helper()
	db, err := memory.OpenDB(dbPathOf(t))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	store := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := store.CreateLink(context.Background(), newer, older, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink(%s supersedes %s): %v", newer, older, err)
	}
}

func TestRenderSessionContextAtNamesCoPresentSupersederWhenNewestIsCut(t *testing.T) {
	rows := make([]budgetRow, 0, 16)
	rows = append(rows,
		budgetRow{content: "target project fact"},
		budgetRow{content: "co-present project superseder"},
	)
	for i := 2; i < 15; i++ {
		rows = append(rows, budgetRow{content: fmt.Sprintf("filler project row %02d", i)})
	}
	rows = append(rows, budgetRow{content: "newest superseder outside the cap"})
	dir := budgetStore(t, "budgetproj", rows, nil)

	db, err := memory.OpenDB(dbPathOf(t))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	for i := range rows {
		id := fmt.Sprintf("budgetproj-%02d", i)
		imp := 0.7
		switch i {
		case 0:
			imp = 0.9
		case 1:
			imp = 0.8
		case 15:
			imp = 0.1
		}
		if _, err := db.Exec(`UPDATE memories SET importance = ? WHERE id = ?`, imp, id); err != nil {
			t.Fatalf("update memory importance: %v", err)
		}
		if _, err := db.Exec(`UPDATE memory_history SET importance = ? WHERE memory_id = ?`, imp, id); err != nil {
			t.Fatalf("update history importance: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	addSupersedesLink(t, "budgetproj-01", "budgetproj-00")
	addSupersedesLink(t, "budgetproj-15", "budgetproj-00")

	at := time.Now().UTC().Add(time.Hour)
	block := RenderSessionContextAt(dir, &at)
	if block == "" {
		t.Fatal("historical block is empty")
	}
	if strings.Contains(block, "] `budgetproj-15` (") {
		t.Fatalf("newest superseder was rendered inside the cap:\n%s", block)
	}
	var targetLine string
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(line, "] `budgetproj-00` (") {
			targetLine = line
			break
		}
	}
	if targetLine == "" {
		t.Fatalf("target row is missing from the block:\n%s", block)
	}
	if !strings.Contains(targetLine, "[superseded by a newer note]") {
		t.Errorf("target row has no superseded marker: %q", targetLine)
	}
	if !strings.Contains(targetLine, "superseded_by=`budgetproj-01`") {
		t.Errorf("target row does not name the co-present superseder: %q", targetLine)
	}
}

func TestRenderSessionContextAtKeepsCrossBucketSupersededBy(t *testing.T) {
	dir := budgetStore(t, "budgetproj",
		[]budgetRow{{content: "old project fact"}},
		[]budgetRow{{content: "new global fact"}})
	addSupersedesLink(t, "_global-00", "budgetproj-00")
	at := time.Now().UTC().Add(time.Hour)

	block := RenderSessionContextAt(dir, &at)
	if block == "" {
		t.Fatal("historical block is empty")
	}
	var oldLine string
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(line, "] `budgetproj-00` (") {
			oldLine = line
			break
		}
	}
	if oldLine == "" {
		t.Fatalf("old project row is missing from the block:\n%s", block)
	}
	if !strings.Contains(oldLine, "[superseded by a newer note]") {
		t.Errorf("old project row has no superseded marker: %q", oldLine)
	}
	if !strings.Contains(oldLine, "superseded_by=`_global-00`") {
		t.Errorf("old project row does not name its global superseder: %q", oldLine)
	}
}

func TestRenderSessionContextAtOmitsSupersederCutByByteCap(t *testing.T) {
	ref := strings.Repeat("segment/", 60)
	rows := make([]budgetRow, 0, 16)
	rows = append(rows, budgetRow{content: "old project fact", sourceRef: ref})
	rows = append(rows, budgetRow{content: "new project fact", sourceRef: ref})
	for i := 2; i < 18; i++ {
		rows = append(rows, budgetRow{content: fmt.Sprintf("filler row %02d", i), sourceRef: ref})
	}
	dir := budgetStore(t, "budgetproj", rows, nil)
	db, err := memory.OpenDB(dbPathOf(t))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	for i := range rows {
		id := fmt.Sprintf("budgetproj-%02d", i)
		imp := 0.5
		switch i {
		case 0:
			imp = 0.9
		case 1:
			imp = 0.1
		}
		if _, err := db.Exec(`UPDATE memories SET importance = ? WHERE id = ?`, imp, id); err != nil {
			t.Fatalf("update memory importance: %v", err)
		}
		if _, err := db.Exec(`UPDATE memory_history SET importance = ? WHERE memory_id = ?`, imp, id); err != nil {
			t.Fatalf("update history importance: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	addSupersedesLink(t, "budgetproj-01", "budgetproj-00")
	at := time.Now().UTC().Add(time.Hour)

	block := RenderSessionContextAt(dir, &at)
	if block == "" {
		t.Fatal("historical block is empty")
	}
	if !strings.Contains(block, "] `budgetproj-00` (") {
		t.Fatalf("old row was not kept in the block:\n%s", block)
	}
	if strings.Contains(block, "] `budgetproj-01` (") {
		t.Fatalf("superseder was not cut by the byte cap, so nothing was tested:\n%s", block)
	}
	if strings.Contains(block, "superseded_by=") || strings.Contains(block, "[superseded by a newer note]") {
		t.Errorf("kept old row names a superseder that is not on the page:\n%s", block)
	}
}

func countRenderedMemoryRows(block string) int {
	n := 0
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, "- [") && strings.Contains(line, "] `") {
			n++
		}
	}
	return n
}

func TestRenderSessionContextAtFitIgnoresWithheldSuperseder(t *testing.T) {
	ref := strings.Repeat("segment/", 60)
	rows := make([]budgetRow, 0, 30)
	for i := 0; i < 30; i++ {
		rows = append(rows, budgetRow{content: fmt.Sprintf("project row %02d", i), sourceRef: ref})
	}
	globals := []budgetRow{{content: "global superseder"}}
	dir := budgetStore(t, "budgetproj", rows, globals)
	at := time.Now().UTC().Add(time.Hour)

	db, err := memory.OpenDB(dbPathOf(t))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	expired := "2000-01-01 00:00:00"
	if _, err := db.Exec(`UPDATE memories SET valid_until = ? WHERE id = ?`, expired, "_global-00"); err != nil {
		t.Fatalf("expire global superseder: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	noLinks := RenderSessionContextAt(dir, &at)
	if noLinks == "" {
		t.Fatal("historical block is empty without links")
	}
	noLinksCount := countRenderedMemoryRows(noLinks)
	if noLinksCount == 0 {
		t.Fatalf("no memory rows rendered without links:\n%s", noLinks)
	}
	if noLinksCount >= len(rows) {
		t.Fatalf("fixture did not force a byte-cap cut (rows=%d):\n%s", noLinksCount, noLinks)
	}

	for i := 0; i < 30; i++ {
		addSupersedesLink(t, "_global-00", fmt.Sprintf("budgetproj-%02d", i))
	}

	withLinks := RenderSessionContextAt(dir, &at)
	if withLinks == "" {
		t.Fatal("historical block is empty with links")
	}
	withLinksCount := countRenderedMemoryRows(withLinks)
	if withLinksCount != noLinksCount {
		t.Fatalf("withheld superseder changed rendered row count: noLinks=%d withLinks=%d\nnoLinks:\n%s\nwithLinks:\n%s", noLinksCount, withLinksCount, noLinks, withLinks)
	}
	if strings.Contains(withLinks, "superseded_by=`_global-00`") || strings.Contains(withLinks, "[superseded by a newer note]") {
		t.Fatalf("withheld superseder was named in the block:\n%s", withLinks)
	}
}
