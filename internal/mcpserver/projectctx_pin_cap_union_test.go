package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/memory"
)

func parseIDs(out string) map[string]bool {
	got := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		for _, prefix := range []string{"proj-pin-", "glob-pin-"} {
			if at := strings.Index(line, prefix); at >= 0 {
				id := line[at:]
				if end := strings.IndexAny(id, "` "); end >= 0 {
					id = id[:end]
				}
				got[id] = true
			}
		}
	}
	return got
}

func assertGuaranteedPins(t *testing.T, surface, out string) {
	t.Helper()
	if len(out) > 16000 {
		t.Errorf("%s is %d bytes, want <= 16000", surface, len(out))
	}
	shown := parseIDs(out)
	for i := 0; i < memory.PinnedProjectCap; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		if !shown[id] {
			t.Errorf("%s missing guaranteed project pin %s", surface, id)
		}
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		if !shown[id] {
			t.Errorf("%s missing guaranteed global pin %s", surface, id)
		}
	}
}

func TestProjectContextCapsProjectPinsBeforeGlobalPins(t *testing.T) {
	st, db := newPinStore(t)

	for i := 0; i < 20; i++ {
		importance := 0.9
		if i >= 15 {
			importance = 0.5
		}
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, 'vproj', 'fact', ?, 'mcp', ?, 1, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
			fmt.Sprintf("proj-pin-%02d", i),
			fmt.Sprintf("project pin %02d %s", i, strings.Repeat("p", 780)),
			importance,
		); err != nil {
			t.Fatalf("insert project pin %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, '_global', 'fact', ?, 'mcp', 0.1, 1, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
			fmt.Sprintf("glob-pin-%02d", i),
			fmt.Sprintf("global pin %02d %s", i, strings.Repeat("g", 220)),
		); err != nil {
			t.Fatalf("insert global pin %d: %v", i, err)
		}
	}

	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}

	if len(out) > 16000 {
		t.Errorf("response is %d bytes, want <= 16000", len(out))
	}
	for i := 0; i < 15; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		if !strings.Contains(out, id) {
			t.Errorf("missing guaranteed project pin %s", id)
		}
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		if !strings.Contains(out, id) {
			t.Errorf("missing guaranteed global pin %s", id)
		}
	}
	for _, id := range []string{"proj-pin-17", "proj-pin-18", "proj-pin-19"} {
		if strings.Contains(out, id) {
			t.Errorf("out-of-cap project pin %s kept while guaranteed global pins compete:\n%s", id, out)
		}
	}

	t.Run("pinned globals outrank project pins below the reserve total", func(t *testing.T) {
		for limit, wantProjects := range map[int]int{8: 5, 10: 7, 15: 12, 18: 15} {
			out, err := ProjectContextAt(context.Background(), st, "vproj", limit, pinCtxNow)
			if err != nil {
				t.Fatalf("limit %d: ProjectContextAt: %v", limit, err)
			}
			shown := parseIDs(out)
			globals, projects := 0, 0
			for id := range shown {
				if strings.HasPrefix(id, "glob-pin-") {
					globals++
				}
				if strings.HasPrefix(id, "proj-pin-") {
					projects++
				}
			}
			if globals != 3 || projects != wantProjects {
				t.Errorf("limit %d kept %d global pins and %d project pins, want 3 and %d", limit, globals, projects, wantProjects)
			}
		}
	})

	t.Run("project resource", func(t *testing.T) {
		res, err := ProjectResourceAt(context.Background(), st, "vproj", pinCtxNow)
		if err != nil {
			t.Fatalf("ProjectResourceAt: %v", err)
		}
		if len(res) > 16000 {
			t.Errorf("project resource is %d bytes, want <= 16000", len(res))
		}
		for i := 0; i < 15; i++ {
			id := fmt.Sprintf("proj-pin-%02d", i)
			if !strings.Contains(res, id) {
				t.Errorf("project resource missing guaranteed project pin %s", id)
			}
		}
		for i := 0; i < 3; i++ {
			id := fmt.Sprintf("glob-pin-%02d", i)
			if !strings.Contains(res, id) {
				t.Errorf("project resource missing guaranteed global pin %s", id)
			}
		}
	})

	t.Run("recall_project prompt", func(t *testing.T) {
		srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
		session := connectedClient(t, srv)
		pr, err := session.GetPrompt(context.Background(), &mcp.GetPromptParams{
			Name:      "recall_project",
			Arguments: map[string]string{"project_id": "vproj"},
		})
		if err != nil {
			t.Fatalf("GetPrompt recall_project: %v", err)
		}
		if len(pr.Messages) != 1 {
			t.Fatalf("expected 1 prompt message, got %d", len(pr.Messages))
		}
		textContent, ok := pr.Messages[0].Content.(*mcp.TextContent)
		if !ok {
			t.Fatalf("expected TextContent, got %T", pr.Messages[0].Content)
		}
		out := textContent.Text
		if len(out) > 16000 {
			t.Errorf("recall_project prompt is %d bytes, want <= 16000", len(out))
		}
		for i := 0; i < 15; i++ {
			id := fmt.Sprintf("proj-pin-%02d", i)
			if !strings.Contains(out, id) {
				t.Errorf("recall_project prompt missing guaranteed project pin %s", id)
			}
		}
		for i := 0; i < 3; i++ {
			id := fmt.Sprintf("glob-pin-%02d", i)
			if !strings.Contains(out, id) {
				t.Errorf("recall_project prompt missing guaranteed global pin %s", id)
			}
		}
	})
}

func TestProjectContextCapsEightPinnedGlobalsAheadOfProjects(t *testing.T) {
	st, db := newPinStore(t)
	for i := 0; i < 20; i++ {
		importance := 0.9
		if i >= 15 {
			importance = 0.5
		}
		insertPinRow(t, db, fmt.Sprintf("proj-pin-%02d", i), "vproj",
			fmt.Sprintf("project pin %02d %s", i, strings.Repeat("p", 780)), importance, true)
	}
	for i := 0; i < 8; i++ {
		insertPinRow(t, db, fmt.Sprintf("glob-pin-%02d", i), "_global",
			fmt.Sprintf("global pin %02d %s", i, strings.Repeat("g", 220)), 0.1+float64(i)*0.001, true)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 10, pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > 16000 {
		t.Errorf("response is %d bytes, want <= 16000", len(out))
	}
	shown := parseIDs(out)
	globals, projects := 0, 0
	for id := range shown {
		if strings.HasPrefix(id, "glob-pin-") {
			globals++
		}
		if strings.HasPrefix(id, "proj-pin-") {
			projects++
		}
	}
	if globals != 8 || projects != 2 {
		t.Errorf("limit 10 kept %d pinned globals and %d project pins, want 8 and 2:\n%s", globals, projects, out)
	}
}

func TestProjectContextCapsPinsBeyondUnionWindow(t *testing.T) {
	st, db := newPinStore(t)
	const totalPins = 45
	for i := 0; i < totalPins; i++ {
		importance := 0.9
		if i >= 15 {
			importance = 0.5
		}
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, 'vproj', 'fact', ?, 'mcp', ?, 1, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
			fmt.Sprintf("proj-pin-%02d", i),
			fmt.Sprintf("project pin %02d %s", i, strings.Repeat("p", 780)),
			importance,
		); err != nil {
			t.Fatalf("insert project pin %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := db.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, '_global', 'fact', ?, 'mcp', 0.1, 1, '2026-01-02 03:04:05', '2026-01-02 03:04:05')`,
			fmt.Sprintf("glob-pin-%02d", i),
			fmt.Sprintf("global pin %02d %s", i, strings.Repeat("g", 220)),
		); err != nil {
			t.Fatalf("insert global pin %d: %v", i, err)
		}
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	assertGuaranteedPins(t, "ghost_project_context", out)
	shown := parseIDs(out)
	for _, i := range []int{41, 42, 43, 44} {
		if id := fmt.Sprintf("proj-pin-%02d", i); shown[id] {
			t.Errorf("out-of-cap project pin %s displaced a guaranteed pin", id)
		}
	}
}
