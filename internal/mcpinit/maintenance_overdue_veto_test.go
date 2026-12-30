package mcpinit

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestOverdueResolveOnlyIgnoresVetoKeepRows(t *testing.T) {
	store, dataDir, _ := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "false")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
	ctx := context.Background()
	for _, id := range []string{"veto-only", "clearable", "vetoed-superseded"} {
		if err := store.EnsureProject(ctx, id, "/tmp/"+id, id); err != nil {
			t.Fatalf("EnsureProject %s: %v", id, err)
		}
	}
	// Every row in veto-only carries a resolution keyword and a deterministic
	// KEEP signal, so resolve settles them KEEP with no classifier call.
	for _, content := range []string{
		"resolved: never run migrations without a backup",
		"Fixed in commit abc1234: the cache was removed from the build",
	} {
		if _, err := store.Create(ctx, "veto-only", memory.Memory{
			Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
		}); err != nil {
			t.Fatalf("Create veto-only: %v", err)
		}
	}
	if _, err := store.Create(ctx, "clearable", memory.Memory{
		Category: "fact", Content: "the cache was removed from the build", Importance: 0.5, Source: "mcp",
	}); err != nil {
		t.Fatalf("Create clearable: %v", err)
	}
	add := func(projectID, content string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, memory.Memory{
			Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
		})
		if err != nil {
			t.Fatalf("Create %s: %v", projectID, err)
		}
		return id
	}
	vetoedTarget := add("vetoed-superseded", "resolved: never run migrations without a backup")
	newer := add("vetoed-superseded", "the bay colour note was rewritten")
	if err := store.CreateLink(ctx, newer, vetoedTarget, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if strings.Contains(out, "veto-only") {
		t.Errorf("resolve's deterministic KEEP veto settles these rows with no classifier call, so the project is not overdue:\n%s", out)
	}
	if !strings.Contains(out, "clearable") {
		t.Errorf("a project with a row resolve can clear is overdue:\n%s", out)
	}
	if !strings.Contains(out, "vetoed-superseded") {
		t.Errorf("a supersedes link retires its older endpoint even when the veto keeps the note, so the project is overdue:\n%s", out)
	}
}

func TestOverdueResolveOnlyCountsCorrectionConfirmedVetoedRow(t *testing.T) {
	store, dataDir, db := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "false")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
	ctx := context.Background()
	const projectID = "correction-paired"
	if err := store.EnsureProject(ctx, projectID, "/tmp/"+projectID, projectID); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	add := func(content string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, memory.Memory{
			Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		return id
	}
	targetID := add("resolved: never restart mithril-sync without backup")
	correctionID := add("correction: mithril-sync restart backup note retired")
	if _, err := db.Exec(`UPDATE memories SET updated_at = '2026-01-01 00:00:00' WHERE id = ?`, targetID); err != nil {
		t.Fatalf("stamp target: %v", err)
	}
	if _, err := db.Exec(`UPDATE memories SET updated_at = '2026-01-02 00:00:00' WHERE id = ?`, correctionID); err != nil {
		t.Fatalf("stamp correction: %v", err)
	}

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if !strings.Contains(out, projectID) {
		t.Errorf("a correction pairing retires its older vetoed target, so the project is overdue:\n%s", out)
	}
}
