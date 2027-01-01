package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/memory"
)

func budgetTestStore(t *testing.T) *memory.Store {
	t.Helper()
	store := testStore(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	for i := 0; i < 20; i++ {
		content := fmt.Sprintf("project memory %d %s", i, strings.Repeat("a", 7900))
		if _, _, _, err := store.Upsert(ctx, "abc123", "fact", content, "mcp", 0.5, nil); err != nil {
			t.Fatalf("Upsert project: %v", err)
		}
	}
	for i := 0; i < 20; i++ {
		content := fmt.Sprintf("global memory %d %s", i, strings.Repeat("b", 7900))
		if _, _, _, err := store.Upsert(ctx, "_global", "fact", content, "mcp", 0.5, nil); err != nil {
			t.Fatalf("Upsert global: %v", err)
		}
	}
	return store
}

func mustFit(t *testing.T, name, text string, want ...string) {
	t.Helper()
	if len(text) > searchResponseMaxBytes {
		t.Errorf("%s is %d bytes, budget is %d", name, len(text), searchResponseMaxBytes)
	}
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s missing %q", name, w)
		}
	}
}

func TestProjectContextBudgetSurfacesFit(t *testing.T) {
	store := budgetTestStore(t)
	srv := New(store, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})), "test")
	session := connectedClient(t, srv)
	ctx := context.Background()

	res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://project/abc123/context"})
	if err != nil {
		t.Fatalf("ReadResource context: %v", err)
	}
	mustFit(t, "project context resource", res.Contents[0].Text, "cut")

	res, err = session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://memories/global"})
	if err != nil {
		t.Fatalf("ReadResource global: %v", err)
	}
	mustFit(t, "global memories resource", res.Contents[0].Text, "cut")

	prompt, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "recall_project", Arguments: map[string]string{"project_id": "abc123"}})
	if err != nil {
		t.Fatalf("GetPrompt: %v", err)
	}
	text := prompt.Messages[0].Content.(*mcp.TextContent).Text
	mustFit(t, "recall_project", text, "Recall what Ghost knows", "cut")
	if !strings.Contains(text, "project memory") && !strings.Contains(text, "global memory") {
		t.Errorf("no whole memory row survived")
	}
}

func TestProjectContextResourceLargeDecisionsFitBudget(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if _, _, _, err := store.RecordDecision(ctx, "abc123", fmt.Sprintf("title %d", i), strings.Repeat("d", 8000), "", nil, nil); err != nil {
			t.Fatalf("RecordDecision: %v", err)
		}
	}
	session := connectedClient(t, New(store, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})), "test"))
	res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://project/abc123/context"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	mustFit(t, "resource", res.Contents[0].Text, "cut")
}

func TestProjectContextResourcePinnedRowFitsBudget(t *testing.T) {
	store := budgetTestStore(t)
	ctx := context.Background()
	mems, err := store.GetTopMemories(ctx, "abc123", 1)
	if err != nil || len(mems) == 0 {
		t.Fatalf("GetTopMemories: %v %d", err, len(mems))
	}
	if err := store.TogglePin(ctx, mems[0].ID, true); err != nil {
		t.Fatalf("TogglePin: %v", err)
	}
	session := connectedClient(t, New(store, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})), "test"))
	res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ghost://project/abc123/context"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	mustFit(t, "resource", res.Contents[0].Text, "pinned")
}

func longIDToolStore(t *testing.T) *memory.Store {
	t.Helper()
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	store := memory.NewStore(db, logger)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	for i := 0; i < 20; i++ {
		content := fmt.Sprintf("global memory %d %s", i, strings.Repeat("b", 7900))
		if _, _, _, err := store.Upsert(ctx, "_global", "fact", content, "mcp", 0.5, nil); err != nil {
			t.Fatalf("Upsert global: %v", err)
		}
	}
	return store
}

func projectContextToolText(t *testing.T, session *mcp.ClientSession, projectID string) string {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "ghost_project_context",
		Arguments: map[string]any{"project_id": projectID},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	text := ""
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	return text
}

func TestProjectContextToolCapKeepsOwnRowsNoteWhenOnlyOwnRowIsCut(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}

	ownID, _, _, err := store.Upsert(ctx, "abc123", "fact", "project memory "+strings.Repeat("p", 7942), "mcp", 0.5, nil)
	if err != nil {
		t.Fatalf("Upsert project: %v", err)
	}
	globalID, _, _, err := store.Upsert(ctx, "_global", "fact", "global memory "+strings.Repeat("g", 7944), "mcp", 0.5, nil)
	if err != nil {
		t.Fatalf("Upsert global: %v", err)
	}
	if err := store.TogglePin(ctx, globalID, true); err != nil {
		t.Fatalf("TogglePin global: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	srv := New(store, logger, "test")
	session := connectedClient(t, srv)

	text := projectContextToolText(t, session, "abc123")
	if len(text) > searchResponseMaxBytes {
		t.Fatalf("answer is %d bytes, budget is %d", len(text), searchResponseMaxBytes)
	}
	if !strings.Contains(text, "global memory ") {
		t.Fatalf("pinned global row missing from answer: %.400s", text)
	}
	if strings.Contains(text, "project memory ") {
		t.Fatalf("own row should have been cut to fit the budget: %.400s", text)
	}
	if !strings.Contains(text, "1 row was cut") {
		t.Fatalf("cut notice missing: %.400s", text)
	}
	if !strings.Contains(text, "Ghost holds 1 memory for this project and none of it is in the block above.") {
		t.Fatalf("own-rows note missing after cap removed the only own row: %.800s", text)
	}
	_ = ownID
}

func TestProjectContextResourceCapKeepsOwnRowsNoteWhenOnlyOwnRowIsCut(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "_global", "_global", "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}

	_, _, _, err := store.Upsert(ctx, "abc123", "fact", "project memory "+strings.Repeat("p", 7942), "mcp", 0.5, nil)
	if err != nil {
		t.Fatalf("Upsert project: %v", err)
	}
	globalID, _, _, err := store.Upsert(ctx, "_global", "fact", "global memory "+strings.Repeat("g", 7944), "mcp", 0.5, nil)
	if err != nil {
		t.Fatalf("Upsert global: %v", err)
	}
	if err := store.TogglePin(ctx, globalID, true); err != nil {
		t.Fatalf("TogglePin global: %v", err)
	}

	text, err := ProjectResourceAt(ctx, store, "abc123", pinCtxNow)
	if err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	if len(text) > searchResponseMaxBytes {
		t.Fatalf("answer is %d bytes, budget is %d", len(text), searchResponseMaxBytes)
	}
	if !strings.Contains(text, "global memory ") {
		t.Fatalf("pinned global row missing from answer: %.400s", text)
	}
	if strings.Contains(text, "project memory ") {
		t.Fatalf("own row should have been cut to fit the budget: %.400s", text)
	}
	if !strings.Contains(text, "Ghost holds 1 memory for this project and none of it is in the block above.") {
		t.Fatalf("own-rows note missing after cap removed the only own row: %.800s", text)
	}
}

func TestProjectContextToolWithAnUnknownProjectIDStaysWithinBudget(t *testing.T) {
	const notRegistered = `Project "no-such-project" is not registered with Ghost yet — nothing has ever been ` +
		`saved for it. Call ghost_memory_save to create it.`
	cases := []struct {
		name         string
		projectID    string
		wantEchoed   bool
		wantSentence string
	}{
		{
			name:       "an id at the bound is echoed whole",
			projectID:  strings.Repeat("a", 512),
			wantEchoed: true,
		},
		{
			name:      "an id past the bound is withheld",
			projectID: strings.Repeat("a", 513),
		},
		{
			name:      "a very long id is withheld",
			projectID: strings.Repeat("a", 20000),
		},
		{
			name:         "an ordinary name is unchanged",
			projectID:    "no-such-project",
			wantEchoed:   true,
			wantSentence: notRegistered,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := longIDToolStore(t)
			logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
			srv := New(store, logger, "test")
			session := connectedClient(t, srv)

			text := projectContextToolText(t, session, tc.projectID)
			if len(text) > searchResponseMaxBytes {
				t.Errorf("answer is %d bytes, budget is %d", len(text), searchResponseMaxBytes)
			}
			if !strings.Contains(text, projectContextCutAdvice) {
				t.Errorf("no cut notice in the answer: %.200s", text)
			}
			if tc.wantEchoed {
				if !strings.Contains(text, tc.projectID) {
					t.Errorf("the %d-byte id was not echoed whole", len(tc.projectID))
				}
				if strings.Contains(text, "withheld") {
					t.Errorf("the %d-byte id was withheld: %.200s", len(tc.projectID), text)
				}
			} else {
				if strings.Contains(text, tc.projectID) {
					t.Errorf("the %d-byte id was echoed", len(tc.projectID))
				}
				if !strings.Contains(text, "withheld") {
					t.Errorf("the %d-byte id was not withheld: %.200s", len(tc.projectID), text)
				}
			}
			if tc.wantSentence != "" && !strings.Contains(text, tc.wantSentence) {
				t.Errorf("the not-registered sentence changed: %.200s", text)
			}
		})
	}
}

func TestProjectContextResourceMeasureAccountsForFixedSections(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	projectID := "abc123"
	if err := store.EnsureProject(ctx, projectID, projectID, ""); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject global: %v", err)
	}
	learned := strings.Repeat("L", 8050)
	if err := store.UpdateLearnedContext(ctx, projectID, learned, "summary"); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	for i := 0; i < 20; i++ {
		content := fmt.Sprintf("project memory %02d %s", i, strings.Repeat("p", 250))
		if _, _, _, err := store.Upsert(ctx, projectID, "fact", content, "mcp", 0.5, nil); err != nil {
			t.Fatalf("Upsert project: %v", err)
		}
	}
	for i := 0; i < 15; i++ {
		content := fmt.Sprintf("global memory %02d %s", i, strings.Repeat("g", 250))
		if _, _, _, err := store.Upsert(ctx, memory.GlobalProjectID, "fact", content, "mcp", 0.5, nil); err != nil {
			t.Fatalf("Upsert global: %v", err)
		}
	}

	srv := New(store, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})), "test")

	memRes, err := srv.projectContextResourceMemories(ctx, projectID, 20, 16000, nil, learned)
	if err != nil {
		t.Fatalf("projectContextResourceMemories: %v", err)
	}
	text, err := srv.buildProjectContext(ctx, projectID, "", 16000)
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	if len(text) > 16000 {
		t.Fatalf("rendered answer is %d bytes, want <= 16000", len(text))
	}
	renderedRows := strings.Count(text, "\n- [")
	if len(memRes.Items) > renderedRows {
		t.Fatalf("assembler admitted %d memory rows but the rendered answer kept only %d (%d bytes); fixed sections were omitted from the byte measure",
			len(memRes.Items), renderedRows, len(text))
	}
}

func TestProjectContextResourceMeasureMatchesRenderOrderWithEmptyOwnSection(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	projectID := memory.GlobalProjectID
	if err := store.EnsureProject(ctx, projectID, projectID, "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	learned := strings.Repeat("L", 200)
	if err := store.UpdateLearnedContext(ctx, projectID, learned, "summary"); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	for i := 0; i < 15; i++ {
		content := fmt.Sprintf("global memory %02d %s", i, strings.Repeat("g", 250))
		if _, _, _, err := store.Upsert(ctx, projectID, "fact", content, "mcp", 0.5, nil); err != nil {
			t.Fatalf("Upsert global: %v", err)
		}
	}

	srv := New(store, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})), "test")
	learnedText, err := store.GetLearnedContext(ctx, projectID)
	if err != nil {
		t.Fatalf("GetLearnedContext: %v", err)
	}
	decisions, err := store.LiveDecisions(ctx, projectID, 5)
	if err != nil {
		t.Fatalf("LiveDecisions: %v", err)
	}
	memRes, err := srv.projectContextResourceMemories(ctx, projectID, 20, 16000, decisions, learnedText)
	if err != nil {
		t.Fatalf("projectContextResourceMemories: %v", err)
	}

	ownM, globalsM := projectContextSplit(memRes.Items)
	ownLineM, foldedOwnM, globalLineM := projectContextPinnedLines(memRes, projectID, ownM, globalsM, 20, 20)
	hasMemoryRows := len(memRes.Items) > 0

	// Render order: own, fixed, global.
	var render []responsePart
	render = append(render, responseItemSection(responsePartsLen(render), memorySectionHeading, ownM, ownLineM)...)
	fixed := projectContextFixedParts(decisions, learnedText, hasMemoryRows)
	render = append(render, fixed...)
	render = append(render, responseItemSection(responsePartsLen(render), globalSectionHeading, globalsM, foldedOwnM+globalLineM)...)
	want := responsePartsLen(render)
	if hasMemoryRows {
		want += len(dataDelimiterFraming)
	}

	measure := projectContextMemoryMeasure(projectID, 20, 20, 16000, decisions, learnedText)
	got := measure(memRes.Items, memRes.Trace)
	cut, pinned := assemblerBudgetCuts(memRes.Trace)
	reserve := projectContextNoticeReserve(cut, pinned, 16000, memRes.Items, "")
	if got-reserve != want {
		t.Fatalf("measure structural bytes=%d render bytes=%d (diff=%d): measure order does not match render order", got-reserve, want, got-reserve-want)
	}
}
