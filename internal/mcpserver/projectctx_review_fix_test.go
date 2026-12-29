package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/memory"
)

func reviewStore(t *testing.T) *memory.Store {
	t.Helper()
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	st := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := st.EnsureProject(context.Background(), "vproj", t.TempDir(), "vproj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	return st
}

func TestRecallProjectUnregisteredGlobalCutsDisclosed(t *testing.T) {
	st := reviewStore(t)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("glob-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(ctx, memory.GlobalProjectID, id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("global %02d %s", i, strings.Repeat("x", 1500)), Importance: 0.9, Source: "mcp",
		}); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	out, err := srv.buildProjectContext(ctx, "", "nosuch", searchResponseMaxBytes)
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("over cap: %d", len(out))
	}
	shown := 0
	for i := 0; i < 20; i++ {
		if strings.Contains(out, fmt.Sprintf("glob-%02d", i)) {
			shown++
		}
	}
	missing := 20 - shown
	if missing == 0 {
		t.Fatalf("fixture did not cut rows:\n%s", out)
	}
	if !strings.Contains(out, fmt.Sprintf("(%d rows were cut", missing)) {
		t.Fatalf("unresolved project did not disclose %d cut rows:\n%s", missing, out)
	}
}

func TestProjectContextPinnedLineInsertionStaysUnderCap(t *testing.T) {
	for size := 300; size <= 520; size++ {
		st := reviewStore(t)
		ctx := context.Background()
		now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 20; i++ {
			id := fmt.Sprintf("p-%02d", i)
			if _, err := st.CreateWithIDFromCorpus(ctx, "vproj", id, memory.Memory{
				Category: "fact", Content: fmt.Sprintf("p%02d %s", i, strings.Repeat("x", size)), Importance: 0.9, Source: "mcp",
			}); err != nil {
				t.Fatalf("create project: %v", err)
			}
			if err := st.TogglePinInProject(ctx, "vproj", id, true); err != nil {
				t.Fatalf("pin project: %v", err)
			}
		}
		for i := 0; i < 15; i++ {
			id := fmt.Sprintf("g-%02d", i)
			if _, err := st.CreateWithIDFromCorpus(ctx, memory.GlobalProjectID, id, memory.Memory{
				Category: "fact", Content: fmt.Sprintf("g%02d %s", i, strings.Repeat("y", size)), Importance: 0.9, Source: "mcp",
			}); err != nil {
				t.Fatalf("create global: %v", err)
			}
			if err := st.TogglePinInProject(ctx, memory.GlobalProjectID, id, true); err != nil {
				t.Fatalf("pin global: %v", err)
			}
		}
		if err := st.UpdateLearnedContext(ctx, "vproj", strings.Repeat("L", 550), ""); err != nil {
			t.Fatalf("UpdateLearnedContext: %v", err)
		}
		if out, err := ProjectContextAt(ctx, st, "vproj", 20, now); err != nil {
			t.Fatalf("ProjectContextAt size %d: %v", size, err)
		} else if len(out) > searchResponseMaxBytes {
			t.Fatalf("ProjectContextAt size %d is %d bytes, over cap", size, len(out))
		}
		if out, err := ProjectResourceAt(ctx, st, "vproj", now); err != nil {
			t.Fatalf("ProjectResourceAt size %d: %v", size, err)
		} else if len(out) > searchResponseMaxBytes {
			t.Fatalf("ProjectResourceAt size %d is %d bytes, over cap", size, len(out))
		}
	}
}

func TestProjectContextCutNoticeKeepsFullAdvice(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		name := "unpinned"
		if pinned {
			name = "pinned"
		}
		t.Run(name, func(t *testing.T) {
			for size := 700; size <= 1893; size += 17 {
				st := reviewStore(t)
				ctx := context.Background()
				now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
				for i := 0; i < 20; i++ {
					id := fmt.Sprintf("row-%02d", i)
					if _, err := st.CreateWithIDFromCorpus(ctx, "vproj", id, memory.Memory{
						Category: "fact", Content: fmt.Sprintf("row %02d %s", i, strings.Repeat("m", size)), Importance: 0.5, Source: "mcp",
					}); err != nil {
						t.Fatalf("create: %v", err)
					}
					if pinned {
						if err := st.TogglePinInProject(ctx, "vproj", id, true); err != nil {
							t.Fatalf("pin: %v", err)
						}
					}
				}
				outputs := map[string]string{}
				if out, err := ProjectContextAt(ctx, st, "vproj", 20, now); err != nil {
					t.Fatalf("tool size %d: %v", size, err)
				} else {
					outputs["tool"] = out
				}
				if out, err := ProjectResourceAt(ctx, st, "vproj", now); err != nil {
					t.Fatalf("resource size %d: %v", size, err)
				} else {
					outputs["resource"] = out
				}
				for surface, out := range outputs {
					if len(out) > searchResponseMaxBytes {
						t.Fatalf("%s size %d over cap: %d", surface, size, len(out))
					}
					shown := 0
					for i := 0; i < 20; i++ {
						if strings.Contains(out, fmt.Sprintf("row-%02d", i)) {
							shown++
						}
					}
					if shown == 20 {
						continue
					}
					if !strings.Contains(out, "rows were cut") && !strings.Contains(out, "row was cut") {
						t.Fatalf("%s size %d cut notice missing for %d cut rows:\n%s", surface, size, 20-shown, out)
					}
					if !strings.Contains(out, "ghost_memories_list") {
						t.Fatalf("%s size %d cut notice lost advice:\n%s", surface, size, out)
					}
					if pinned && !strings.Contains(out, "of the cut rows") {
						t.Fatalf("%s size %d cut notice lost pinned sentence:\n%s", surface, size, out)
					}
				}
			}
		})
	}
}

func TestUnregisteredProjectAndGlobalResourcePinnedLineStayInCap(t *testing.T) {
	st := reviewStore(t)
	ctx := context.Background()
	sizes := []int{7510, 7510, 350}
	for i, size := range sizes {
		id := fmt.Sprintf("big-pin-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(ctx, memory.GlobalProjectID, id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("pin %02d %s", i, strings.Repeat("x", size)), Importance: 0.9, Source: "mcp",
		}); err != nil {
			t.Fatalf("create pinned global: %v", err)
		}
		if err := st.TogglePinInProject(ctx, memory.GlobalProjectID, id, true); err != nil {
			t.Fatalf("pin global: %v", err)
		}
	}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("small-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(ctx, memory.GlobalProjectID, id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("small %02d %s", i, strings.Repeat("y", 200)), Importance: 0.5, Source: "mcp",
		}); err != nil {
			t.Fatalf("create unpinned global: %v", err)
		}
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	session := connectedClient(t, srv)
	toolOut := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "nosuch"}))
	if len(toolOut) > searchResponseMaxBytes {
		t.Fatalf("unregistered project answer is %d bytes, over cap", len(toolOut))
	}
	if !strings.Contains(toolOut, "1 pinned global memory cut to fit the block's limits") {
		t.Fatalf("unregistered project answer lost pinned line:\n%s", toolOut)
	}
	res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://memories/global"})
	if err != nil {
		t.Fatalf("ReadResource global: %v", err)
	}
	resOut := res.Contents[0].Text
	if len(resOut) > searchResponseMaxBytes {
		t.Fatalf("global resource answer is %d bytes, over cap", len(resOut))
	}
}

func TestProjectContextSoleOversizedRowKeepsCappedNotice(t *testing.T) {
	st := reviewStore(t)
	ctx := context.Background()
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	big := strings.Repeat("\n", 5000) + strings.Repeat("a", 3000)
	if _, err := st.CreateWithIDFromCorpus(ctx, "vproj", "big-00001", memory.Memory{
		Category: "fact", Content: big, Importance: 1.0, Source: "mcp",
	}); err != nil {
		t.Fatalf("create big: %v", err)
	}
	if _, err := st.CreateWithIDFromCorpus(ctx, "vproj", "small-00002", memory.Memory{
		Category: "fact", Content: "small row", Importance: 0.1, Source: "mcp",
	}); err != nil {
		t.Fatalf("create small: %v", err)
	}
	if err := st.UpdateLearnedContext(ctx, "vproj", strings.Repeat("L", 5000), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	out, err := ProjectContextAt(ctx, st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if !strings.Contains(out, "big-00001") {
		t.Fatalf("oversized row missing:\n%s", out)
	}
	if strings.Contains(out, "small-00002") || strings.Contains(out, "LLLLLLLLLL") {
		t.Fatalf("re-cap restored rows cut by the first cap:\n%s", out)
	}
	if !strings.Contains(out, "shown in full rather than dropped") {
		t.Fatalf("sole oversized row disclosure vanished:\n%s", out)
	}
}
