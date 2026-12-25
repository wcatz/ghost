package mcpinit

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

// TestCompactSessionStartIssue2296Fixture is the issue's fixture: 10 memories,
// a 2600-byte project name, 1000 bytes of learned context and a 3000-byte
// handoff. The compact session-start output must stay within the host's
// 10,000-byte output limit.
func TestCompactSessionStartIssue2296Fixture(t *testing.T) {
	dbPath := compactTestDB(t)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	// Project name padded to 2600 bytes.
	name := strings.Repeat("p", 2600)
	if _, err := db.Exec(`UPDATE projects SET name = ? WHERE id = 'p1'`, name); err != nil {
		t.Fatal(err)
	}
	// Learned context of 1000 bytes.
	if _, err := db.Exec(`UPDATE ghost_state SET learned_context = ? WHERE project_id = 'p1'`, strings.Repeat("l", 1000)); err != nil {
		t.Fatal(err)
	}
	// compactTestDB adds one memory; add nine more so the fixture has 10.
	ctx := context.Background()
	for i := 0; i < 9; i++ {
		content := fmt.Sprintf("memory %d %s", i, strings.Repeat("x", 500))
		if _, err := testStore(db).Create(ctx, "p1", memory.Memory{Category: "fact", Content: content, Source: "manual"}); err != nil {
			t.Fatal(err)
		}
	}

	// Save a 3000-byte handoff.
	var handoff strings.Builder
	handoff.WriteString("**Handoff from the session before compaction:**\n")
	for i := 0; len(handoff.String()) < 3000; i++ {
		handoff.WriteString("- Current task: «task " + strings.Repeat("x", 100) + "»\n")
	}
	saveTestHandoff(t, dbPath, "s2", handoff.String())

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s2", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	got := out.String()
	t.Logf("Output length: %d bytes", len(got))
	if len(got) > SessionHostLimit {
		t.Errorf("compact session-start output of %d bytes exceeds the %d-byte host limit", len(got), SessionHostLimit)
	}
}

// When the block's own framing already exceeds the host limit, the output must
// still stay within the host limit and keep a bounded handoff.
func TestCompactSessionStartBoundsOutputWhenBlockFramingExceedsLimit(t *testing.T) {
	dbPath := compactTestDB(t)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	name := strings.Repeat("p", 6000)
	if _, err := db.Exec(`UPDATE projects SET name = ? WHERE id = 'p1'`, name); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE ghost_state SET learned_context = ? WHERE project_id = 'p1'`, strings.Repeat("l", 1000)); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 9; i++ {
		content := fmt.Sprintf("memory %d %s", i, strings.Repeat("x", 500))
		if _, err := testStore(db).Create(ctx, "p1", memory.Memory{Category: "fact", Content: content, Source: "manual"}); err != nil {
			t.Fatal(err)
		}
	}

	var handoff strings.Builder
	handoff.WriteString("**Handoff from the session before compaction:**\n")
	for i := 0; len(handoff.String()) < 3000; i++ {
		handoff.WriteString("- Current task: «task " + strings.Repeat("x", 100) + "»\n")
	}
	saveTestHandoff(t, dbPath, "s2", handoff.String())

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s2", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	got := out.String()
	t.Logf("Output length: %d bytes", len(got))
	if len(got) > SessionHostLimit {
		t.Errorf("compact session-start output of %d bytes exceeds the %d-byte host limit", len(got), SessionHostLimit)
	}
	if !strings.Contains(got, "Handoff from the session before compaction") {
		t.Errorf("handoff missing from bounded output")
	}
	if !strings.Contains(got, "## Ghost context") {
		t.Errorf("context block missing from bounded output")
	}
}
