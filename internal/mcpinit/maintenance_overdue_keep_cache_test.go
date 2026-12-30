package mcpinit

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestOverdueResolveOnlyIgnoresCachedKeepRows(t *testing.T) {
	store, dataDir, _ := overdueTestStore(t)
	t.Setenv("GHOST_REFLECTION_AUTO_REFLECT", "false")
	t.Setenv("GHOST_REFLECTION_AUTO_RESOLVE", "true")
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "cached-keep", "/tmp/cached-keep", "cached-keep"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	content := "The cache was removed from the build in 2025"
	id, err := store.Create(ctx, "cached-keep", memory.Memory{
		Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := store.MarkResolveKept(ctx, "cached-keep", map[string]string{
		id: memory.ContentHash(content),
	}); err != nil {
		t.Fatalf("MarkResolveKept: %v", err)
	}

	var buf bytes.Buffer
	reportOverdueMaintenanceStatus(&buf, store, dataDir)
	out := buf.String()
	if strings.Contains(out, "cached-keep") {
		t.Errorf("a cached KEEP that resolve will skip makes the project not overdue:\n%s", out)
	}
}
