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
