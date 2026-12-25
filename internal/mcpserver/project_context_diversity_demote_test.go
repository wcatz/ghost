package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// TestProjectContextKeepsDemotedNearDuplicateBehindUnpairedRows reproduces the
// shot-at-the-cap case where the duplicate pair is in an underrepresented
// category and every unpaired row is in an overrepresented one: diversity must
// not promote the demoted loser back ahead of the deferred unpaired rows.
func TestProjectContextKeepsDemotedNearDuplicateBehindUnpairedRows(t *testing.T) {
	st, db := newPinStore(t)
	const stamp = "2026-01-02 03:04:05"
	insert := func(id, category, content string, importance float64) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at)
			VALUES (?, 'vproj', ?, ?, 'manual', ?, ?, ?)`,
			id, category, content, importance, stamp, stamp); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	for i := 0; i < 20; i++ {
		insert(fmt.Sprintf("fact%02d", i), "fact", fmt.Sprintf("distinct fact number %02d", i), 0.90-float64(i)*0.01)
	}
	dupContent := "shared duplicate gotcha text for the retriever pair"
	insert("dupA", "gotcha", dupContent, 0.50)
	insert("dupB", "gotcha", dupContent, 0.49)
	if err := st.CreateLink(context.Background(), "dupB", "dupA", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	text, err := ProjectContextAt(context.Background(), st, "vproj", 20, pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if !strings.Contains(text, "`dupA`") {
		t.Errorf("the duplicate winner dupA is missing:\n%s", text)
	}
	if strings.Contains(text, "`dupB`") {
		t.Errorf("the demoted duplicate loser dupB was promoted ahead of unpaired rows:\n%s", text)
	}
	if !strings.Contains(text, "`fact18`") {
		t.Errorf("unpaired row fact18 was cut where the duplicate loser should have been:\n%s", text)
	}
}
