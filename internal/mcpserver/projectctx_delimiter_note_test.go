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

func TestProjectAndGlobalSurfacesIncludeDelimiterNote(t *testing.T) {
	st := newValidityStore(t)
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	session := connectedClient(t, srv)
	ctx := context.Background()

	if _, err := st.Create(ctx, "vproj", memory.Memory{
		Category: "fact", Content: "stored project payload", Source: "manual", Importance: 0.5,
	}); err != nil {
		t.Fatalf("Create vproj: %v", err)
	}
	if _, err := st.Create(ctx, memory.GlobalProjectID, memory.Memory{
		Category: "fact", Content: "stored global payload", Source: "manual", Importance: 0.5,
	}); err != nil {
		t.Fatalf("Create _global: %v", err)
	}

	tool := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))

	rr, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://project/vproj/context"})
	if err != nil {
		t.Fatalf("ReadResource context: %v", err)
	}
	if len(rr.Contents) != 1 {
		t.Fatalf("expected 1 resource content, got %d", len(rr.Contents))
	}
	resource := rr.Contents[0].Text

	pr, err := session.GetPrompt(ctx, &mcp.GetPromptParams{
		Name: "recall_project", Arguments: map[string]string{"project_id": "vproj"},
	})
	if err != nil {
		t.Fatalf("GetPrompt recall_project: %v", err)
	}
	if len(pr.Messages) != 1 {
		t.Fatalf("expected 1 prompt message, got %d", len(pr.Messages))
	}
	tc, ok := pr.Messages[0].Content.(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", pr.Messages[0].Content)
	}
	template := tc.Text

	gr, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://memories/global"})
	if err != nil {
		t.Fatalf("ReadResource global: %v", err)
	}
	if len(gr.Contents) != 1 {
		t.Fatalf("expected 1 global resource content, got %d", len(gr.Contents))
	}
	global := gr.Contents[0].Text

	cases := []struct {
		name    string
		block   string
		payload string
	}{
		{"ghost_project_context", tool, "stored project payload"},
		{"project context resource", resource, "stored project payload"},
		{"recall_project template", template, "stored project payload"},
		{"global memories resource", global, "stored global payload"},
	}
	for _, c := range cases {
		if !strings.Contains(c.block, "«"+c.payload+"»") {
			t.Fatalf("fixture: %s is missing delimited %q:\n%s", c.name, c.payload, c.block)
		}
		if n := strings.Count(c.block, dataDelimiterNote); n != 1 {
			t.Errorf("%s prints the delimiter note %d times, want 1:\n%s", c.name, n, c.block)
		}
		noteAt := strings.Index(c.block, dataDelimiterNote)
		rowAt := strings.Index(c.block, "«"+c.payload+"»")
		if noteAt < 0 || noteAt > rowAt {
			t.Errorf("%s prints the delimiter note after its delimited data (note=%d row=%d):\n%s",
				c.name, noteAt, rowAt, c.block)
		}
	}
}

func TestGlobalMemoriesByteFitCountsDelimiterNote(t *testing.T) {
	st := newValidityStore(t)
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ctx := context.Background()

	const total = 5
	for i := 0; i < total; i++ {
		if _, err := st.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("global %d %s", i, strings.Repeat("g", 150)),
			Source: "manual", Importance: 0.5,
		}); err != nil {
			t.Fatalf("Create global %d: %v", i, err)
		}
	}

	const heading = "## Ghost Global Memories"
	srv.searchMaxBytes = 100000
	full := renderGlobalMemoriesResource(t, srv)
	framing := dataDelimiterNote + "\n\n"
	if !strings.HasPrefix(full, framing) {
		t.Fatalf("global resource does not start with the delimiter note:\n%s", full)
	}
	section := strings.TrimPrefix(full, framing)
	memoryOnly := len(section)
	srv.searchMaxBytes = memoryOnly + 10

	res, err := srv.projectContextGlobals(ctx, globalMemoriesLimit, srv.searchResponseCap(), heading)
	if err != nil {
		t.Fatalf("projectContextGlobals: %v", err)
	}
	if len(res.Items) >= total {
		t.Fatalf("global byte fit kept all %d rows at %d bytes; with the delimiter note in the measure it must cut rows",
			len(res.Items), srv.searchResponseCap())
	}
	cut, _ := assemblerBudgetCuts(res.Trace)
	if cut == 0 {
		t.Fatalf("global byte fit recorded no cut, so the delimiter note was not counted in the measure")
	}
	out := renderGlobalMemoriesResource(t, srv)
	if len(out) > srv.searchResponseCap() {
		t.Fatalf("global resource returned %d bytes, over the %d-byte budget", len(out), srv.searchResponseCap())
	}
}

func TestProjectContextResourceByteFitCountsDelimiterNote(t *testing.T) {
	st := newValidityStore(t)
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ctx := context.Background()

	const total = 5
	for i := 0; i < total; i++ {
		if _, err := st.Create(ctx, "vproj", memory.Memory{
			Category: "fact", Content: fmt.Sprintf("project %d %s", i, strings.Repeat("p", 150)),
			Source: "manual", Importance: 0.5,
		}); err != nil {
			t.Fatalf("Create project %d: %v", i, err)
		}
	}

	srv.searchMaxBytes = 100000
	full, err := srv.buildProjectContext(ctx, "vproj", "", srv.searchResponseCap())
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	framing := dataDelimiterNote + "\n\n"
	if !strings.HasPrefix(full, framing) {
		t.Fatalf("project context resource does not start with the delimiter note:\n%s", full)
	}
	section := strings.TrimPrefix(full, framing)
	memoryOnly := len(section)
	srv.searchMaxBytes = memoryOnly + 10

	res, err := srv.projectContextResourceMemories(ctx, "vproj", projectContextMemoriesCap, srv.searchResponseCap(), nil, "")
	if err != nil {
		t.Fatalf("projectContextResourceMemories: %v", err)
	}
	if len(res.Items) >= total {
		t.Fatalf("project resource byte fit kept all %d rows at %d bytes; with the delimiter note in the measure it must cut rows",
			len(res.Items), srv.searchResponseCap())
	}
	cut, _ := assemblerBudgetCuts(res.Trace)
	if cut == 0 {
		t.Fatalf("project resource byte fit recorded no cut, so the delimiter note was not counted in the measure")
	}
}

func TestRecallProjectUnregisteredGlobalRowCarriesDelimiterNote(t *testing.T) {
	st := newValidityStore(t)
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	session := connectedClient(t, srv)
	ctx := context.Background()

	if _, err := st.Create(ctx, memory.GlobalProjectID, memory.Memory{
		Category: "fact", Content: "stored global payload", Source: "manual", Importance: 0.5,
	}); err != nil {
		t.Fatalf("Create _global: %v", err)
	}
	pr, err := session.GetPrompt(ctx, &mcp.GetPromptParams{
		Name: "recall_project", Arguments: map[string]string{"project_id": "nosuch"},
	})
	if err != nil {
		t.Fatalf("GetPrompt recall_project: %v", err)
	}
	if len(pr.Messages) != 1 {
		t.Fatalf("expected 1 prompt message, got %d", len(pr.Messages))
	}
	tc, ok := pr.Messages[0].Content.(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", pr.Messages[0].Content)
	}
	block := tc.Text
	rowAt := strings.Index(block, "«stored global payload»")
	if rowAt < 0 {
		t.Fatalf("fixture: block is missing the global row:\n%s", block)
	}
	if n := strings.Count(block, dataDelimiterNote); n != 1 {
		t.Errorf("recall_project prints the delimiter note %d times for an unregistered project, want 1:\n%s", n, block)
	}
	noteAt := strings.Index(block, dataDelimiterNote)
	if noteAt < 0 || noteAt > rowAt {
		t.Errorf("recall_project prints the delimiter note after the global row (note=%d row=%d):\n%s",
			noteAt, rowAt, block)
	}
}

func TestProjectContextToolKeepsDelimiterNoteBeforeRowsWithLearnedSummary(t *testing.T) {
	for _, tc := range []struct {
		name    string
		learned string
	}{
		{"small learned summary", "a short learned summary"},
		{"cut learned summary", strings.Repeat("y", 15800)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newValidityStore(t)
			srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
			session := connectedClient(t, srv)
			ctx := context.Background()

			if _, err := st.Create(ctx, "vproj", memory.Memory{
				Category: "fact", Content: "stored project payload", Source: "manual", Importance: 0.5,
			}); err != nil {
				t.Fatalf("Create vproj: %v", err)
			}
			if err := st.UpdateLearnedContext(ctx, "vproj", tc.learned, ""); err != nil {
				t.Fatalf("UpdateLearnedContext: %v", err)
			}

			block := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
			row := "«stored project payload»"
			rowAt := strings.Index(block, row)
			if rowAt < 0 {
				t.Fatalf("fixture: block is missing %s:\n%s", row, block)
			}
			if n := strings.Count(block, dataDelimiterNote); n != 1 {
				t.Errorf("ghost_project_context prints the delimiter note %d times, want 1:\n%s", n, block)
			}
			noteAt := strings.Index(block, dataDelimiterNote)
			if noteAt < 0 || noteAt > rowAt {
				t.Errorf("ghost_project_context prints the delimiter note after its first row (note=%d row=%d):\n%s",
					noteAt, rowAt, block)
			}
		})
	}
}
