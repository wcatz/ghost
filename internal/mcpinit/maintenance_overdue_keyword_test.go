package mcpinit

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestOverdueResolveOnlyIgnoresRowsWithoutResolutionKeyword(t *testing.T) {
	store, dataDir, _ := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "false")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
	ctx := context.Background()
	for id, content := range map[string]string{
		"plain-fact":  "the sky over the bay is blue",
		"keyword-row": "the cache was removed from the build",
	} {
		if err := store.EnsureProject(ctx, id, "/tmp/"+id, id); err != nil {
			t.Fatalf("EnsureProject %s: %v", id, err)
		}
		if _, err := store.Create(ctx, id, memory.Memory{
			Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
		}); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if strings.Contains(out, "plain-fact") {
		t.Errorf("resolve's keyword prefilter drops rows without a resolution keyword, so the project is not overdue:\n%s", out)
	}
	if !strings.Contains(out, "keyword-row") {
		t.Errorf("a project with a row carrying a resolution keyword is overdue:\n%s", out)
	}
}

func TestOverdueResolveOnlyCountsSupersededKeywordlessRow(t *testing.T) {
	store, dataDir, _ := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "false")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
	ctx := context.Background()
	for _, id := range []string{"linked-row", "scope-conflict"} {
		if err := store.EnsureProject(ctx, id, "/tmp/"+id, id); err != nil {
			t.Fatalf("EnsureProject %s: %v", id, err)
		}
	}
	add := func(projectID, content string, scope map[string]string) string {
		t.Helper()
		id, err := store.Create(ctx, projectID, memory.Memory{
			Category: "fact", Content: content, Importance: 0.5, Source: "mcp", Scope: scope,
		})
		if err != nil {
			t.Fatalf("Create %s: %v", projectID, err)
		}
		return id
	}
	older := add("linked-row", "the sky over the bay is blue", nil)
	newer := add("linked-row", "the bay colour note was rewritten", nil)
	if err := store.CreateLink(ctx, newer, older, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink linked-row: %v", err)
	}
	dev := add("scope-conflict", "the dev cache port is 4311", map[string]string{"environment": "development"})
	prod := add("scope-conflict", "the prod cache port is 4311", map[string]string{"environment": "production"})
	if err := store.CreateLink(ctx, dev, prod, "supersedes", 0.95, "llm"); err != nil {
		t.Fatalf("CreateLink scope-conflict: %v", err)
	}

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if !strings.Contains(out, "linked-row") {
		t.Errorf("resolve clears the older endpoint of a live supersedes link even without a keyword, so the project is overdue:\n%s", out)
	}
	if strings.Contains(out, "scope-conflict") {
		t.Errorf("a scope-conflicting supersedes link does not confirm its older endpoint:\n%s", out)
	}
}
