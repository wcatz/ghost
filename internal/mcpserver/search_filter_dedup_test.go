package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestSearchCategoryFilterSurvivesNearDuplicateRemoval: the lower-ranked
// matching row must survive near-duplicate removal against a higher-ranked row
// of another category, or the predicate stage drops the winner and leaves an
// empty all_out_of_category answer.
func TestSearchCategoryFilterSurvivesNearDuplicateRemoval(t *testing.T) {
	srv, session := newCapSession(t)
	store, ok := srv.store.(*memory.Store)
	if !ok {
		t.Fatalf("test store = %T, want *memory.Store", srv.store)
	}
	ctx := context.Background()
	gotchaID, err := store.Create(ctx, "abc123", memory.Memory{
		Category: "gotcha", Content: "sprocket calibration beta relay bravo",
		Source: "manual", Importance: 0.2,
	})
	if err != nil {
		t.Fatalf("Create gotcha: %v", err)
	}
	factID, err := store.Create(ctx, "abc123", memory.Memory{
		Category: "fact", Content: "sprocket calibration beta relay alpha",
		Source: "manual", Importance: 0.95,
	})
	if err != nil {
		t.Fatalf("Create fact: %v", err)
	}
	if err := store.CreateLink(ctx, factID, gotchaID, "related", 0.95, "auto"); err != nil {
		t.Fatalf("CreateLink(related): %v", err)
	}

	out := resultText(callTool(t, session, "ghost_memory_search", map[string]any{
		"project_id": "test-project",
		"query":      "sprocket calibration beta relay",
		"category":   "gotcha",
	}))
	if !strings.Contains(out, "bravo") || strings.Contains(out, "all_out_of_category") {
		t.Fatalf("matching gotcha row was lost to near-duplicate removal:\n%s", out)
	}
	if strings.Contains(out, "alpha") {
		t.Fatalf("non-matching fact row survived the category filter:\n%s", out)
	}
}

// TestSearchRetentionFilterSurvivesNearDuplicateRemoval is the retention-tier
// counterpart of the category regression.
func TestSearchRetentionFilterSurvivesNearDuplicateRemoval(t *testing.T) {
	srv, session := newCapSession(t)
	store, ok := srv.store.(*memory.Store)
	if !ok {
		t.Fatalf("test store = %T, want *memory.Store", srv.store)
	}
	ctx := context.Background()
	sessionID, err := store.Create(ctx, "abc123", memory.Memory{
		Category: "fact", Retention: memory.RetentionSession,
		Content: "sprocket calibration beta relay bravo",
		Source:  "manual", Importance: 0.2,
	})
	if err != nil {
		t.Fatalf("Create session row: %v", err)
	}
	projectID, err := store.Create(ctx, "abc123", memory.Memory{
		Category: "fact", Retention: memory.RetentionProject,
		Content: "sprocket calibration beta relay alpha",
		Source:  "manual", Importance: 0.95,
	})
	if err != nil {
		t.Fatalf("Create project row: %v", err)
	}
	if err := store.CreateLink(ctx, projectID, sessionID, "related", 0.95, "auto"); err != nil {
		t.Fatalf("CreateLink(related): %v", err)
	}

	out := resultText(callTool(t, session, "ghost_memory_search", map[string]any{
		"project_id": "test-project",
		"query":      "sprocket calibration beta relay",
		"retention":  memory.RetentionSession,
	}))
	if !strings.Contains(out, "bravo") || strings.Contains(out, "all_out_of_retention") {
		t.Fatalf("matching session-tier row was lost to near-duplicate removal:\n%s", out)
	}
	if strings.Contains(out, "alpha") {
		t.Fatalf("non-matching project-tier row survived the retention filter:\n%s", out)
	}
}
