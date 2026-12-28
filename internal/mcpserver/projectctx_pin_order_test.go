package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// TestProjectContextSurfacesKeepAPinnedNearDuplicateAheadOfLowerRankedPins:
// with more pinned rows than the surface's cap, a duplicate edge between two
// pins must not demote the lower-ranked pin behind the rest.
func TestProjectContextSurfacesKeepAPinnedNearDuplicateAheadOfLowerRankedPins(t *testing.T) {
	ctx := context.Background()
	projectRows := func(project string) []pinCtxRow {
		rows := []pinCtxRow{
			{id: "pinA", project: project, content: "rule pinA stays first", importance: 1.0, pinned: true},
			{id: "pinB", project: project, content: "rule pinB stays second", importance: 0.99, pinned: true},
		}
		for i := 0; i < 20; i++ {
			rows = append(rows, pinCtxRow{
				id: fmt.Sprintf("c%02d", i), project: project,
				content:    fmt.Sprintf("lower rule c%02d", i),
				importance: 0.50 - float64(i)*0.01, pinned: true,
			})
		}
		return rows
	}

	t.Run("ghost_project_context and project resource", func(t *testing.T) {
		st, db := newPinStore(t)
		seedPinContext(t, db, 0, projectRows("vproj")...)
		if err := st.CreateLink(ctx, "pinB", "pinA", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
		tool, err := ProjectContextAt(ctx, st, "vproj", projectContextMemoriesCap, pinCtxNow)
		if err != nil {
			t.Fatalf("tool: %v", err)
		}
		res, err := ProjectResourceAt(ctx, st, "vproj", pinCtxNow)
		if err != nil {
			t.Fatalf("resource: %v", err)
		}
		for name, got := range map[string]string{"ghost_project_context": tool, "project resource": res} {
			for _, want := range []string{"rule pinA stays first", "rule pinB stays second", "lower rule c17"} {
				if !strings.Contains(got, want) {
					t.Errorf("%s is missing %q:\n%s", name, want, got)
				}
			}
			for _, cut := range []string{"lower rule c18", "lower rule c19"} {
				if strings.Contains(got, cut) {
					t.Errorf("%s shows %q while a higher-ranked pin was cut:\n%s", name, cut, got)
				}
			}
		}
	})

	t.Run("ghost://memories/global resource", func(t *testing.T) {
		st, db := newPinStore(t)
		seedPinContext(t, db, 0, projectRows("_global")...)
		if err := st.CreateLink(ctx, "pinB", "pinA", "duplicate", 1, "manual"); err != nil {
			t.Fatalf("CreateLink: %v", err)
		}
		srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
		got := renderGlobalMemoriesResource(t, srv)
		for _, want := range []string{"rule pinA stays first", "rule pinB stays second", "lower rule c12"} {
			if !strings.Contains(got, want) {
				t.Errorf("ghost://memories/global resource is missing %q:\n%s", want, got)
			}
		}
		for _, cut := range []string{"lower rule c13", "lower rule c14"} {
			if strings.Contains(got, cut) {
				t.Errorf("ghost://memories/global resource shows %q while a higher-ranked pin was cut:\n%s", cut, got)
			}
		}
	})
}
