package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/memory"
)

// assembler (#581), each pinned by its own fixture rather than by the golden beside

func saveGlobalValidityRow(t *testing.T, session *mcp.ClientSession, content string, extra map[string]any) string {
	t.Helper()
	args := map[string]any{"content": content, "category": "fact"}
	for k, v := range extra {
		args[k] = v
	}
	res := callTool(t, session, "ghost_save_global", args)
	if res.IsError {
		t.Fatalf("save global %q: %s", content, resultText(res))
	}
	id, ok := extractID(resultText(res))
	if !ok {
		t.Fatalf("save global %q carried no memory id: %q", content, resultText(res))
	}
	return id
}

func TestTheGlobalMemoriesResourceWithholdsARowWhoseWindowHasClosed(t *testing.T) {
	srv, session := newValiditySession(t)

	live := saveGlobalValidityRow(t, session, "global: a durable cross-project preference", nil)
	openWindow := saveGlobalValidityRow(t, session, "global: a policy with an open window",
		map[string]any{"valid_from": "2020-01-01", "valid_until": "2999-12-31", "verified": true})
	unverified := saveGlobalValidityRow(t, session, "global: a claim with a window nobody checked",
		map[string]any{"valid_from": "2020-01-01", "valid_until": "2999-12-31"})
	expired := saveGlobalValidityRow(t, session, "global: a migration that has been rolled back",
		map[string]any{"valid_from": "2020-01-01", "valid_until": "2021-01-01"})
	future := saveGlobalValidityRow(t, session, "global: a policy that starts next year",
		map[string]any{"valid_from": "2999-01-01", "valid_until": "2999-12-31"})

	out := renderGlobalMemoriesResource(t, srv)

	for _, present := range []string{live, openWindow, unverified} {
		if !strings.Contains(out, present) {
			t.Errorf("%s is missing from the listing; a row inside its window must survive:\n%s", present, out)
		}
	}
	if !strings.Contains(out, "unverified") {
		t.Errorf("a live global row nobody re-verified lost its [unverified] marker, so the state is no longer reported:\n%s", out)
	}
	for _, absent := range []string{expired, future} {
		if strings.Contains(out, absent) {
			t.Errorf("%s reached the listing; a row whose validity window has closed, or has not opened, is not a current claim:\n%s", absent, out)
		}
	}
	for _, marker := range []string{"expired", "not yet valid"} {
		if strings.Contains(out, marker) {
			t.Errorf("the listing still carries the %q verdict for a row stage 2 dropped, so the row reached the renderer:\n%s", marker, out)
		}
	}
}

func TestTheGlobalMemoriesResourceSaysRowsWereExcludedRatherThanThatNothingWasSaved(t *testing.T) {
	srv, session := newValiditySession(t)
	expired := saveGlobalValidityRow(t, session, "global: the one cross-project row, long retired",
		map[string]any{"valid_from": "2020-01-01", "valid_until": "2021-01-01"})

	withheld := renderGlobalMemoriesResource(t, srv)
	if strings.Contains(withheld, "No global memories saved yet") {
		t.Errorf("the census claimed nothing had ever been saved, but Ghost holds %s and withheld it as out of date:\n%s", expired, withheld)
	}
	for _, want := range []string{"ghost_memories_list", "out of date"} {
		if !strings.Contains(withheld, want) {
			t.Errorf("the withheld answer does not say %q, so a caller is told what happened with nothing to do about it:\n%s", want, withheld)
		}
	}

	bare, _ := newValiditySession(t)
	if census := renderGlobalMemoriesResource(t, bare); !strings.Contains(census, "No global memories saved yet") {
		t.Errorf("a store holding no global rows lost the census, so an agent that has saved nothing is told nothing to do:\n%s", census)
	}
}

func TestTheGlobalMemoriesResourceDoesNotCallResolvedRowsNeverSaved(t *testing.T) {
	st := newValidityStore(t)
	srv, session := validityServerFor(t, st)
	id := saveGlobalValidityRow(t, session, "global: a cross-project preference that was withdrawn", nil)
	stamped, err := st.SetResolved(context.Background(), []string{id})
	if err != nil || stamped != 1 {
		t.Fatalf("SetResolved = (%d, %v), want 1 and no error", stamped, err)
	}

	out := renderGlobalMemoriesResource(t, srv)
	if strings.Contains(out, "No global memories saved yet") {
		t.Errorf("the census claimed nothing had ever been saved, but Ghost holds %s and it was resolved:\n%s", id, out)
	}
	if want := "No memories found among the cross-project rows."; !strings.Contains(out, want) {
		t.Errorf("the resource answer does not match the cross-project empty answer %q:\n%s", want, out)
	}
	if tool := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": memory.GlobalProjectID})); out != tool {
		t.Errorf("the resource and ghost_project_context disagree about the same resolved store:\n--- resource ---\n%s\n--- tool ---\n%s", out, tool)
	}
}

func TestUnknownProjectContextExplainsExpiredGlobalBucket(t *testing.T) {
	srv, session := newValiditySession(t)
	saveGlobalValidityRow(t, session, "global: the only cross-project row, long retired",
		map[string]any{"valid_from": "2020-01-01", "valid_until": "2021-01-01"})
	const wanted = "never-seen-project"

	globalResource := renderGlobalMemoriesResource(t, srv)
	if !strings.Contains(globalResource, "withheld as out of date") ||
		!strings.Contains(globalResource, "ghost_memories_list") {
		t.Fatalf("fixture: the global resource did not report the withheld bucket:\n%s", globalResource)
	}

	check := func(surface, out string) {
		t.Helper()
		if strings.Contains(out, "global: the only cross-project row, long retired") {
			t.Errorf("%s rendered the expired global row:\n%s", surface, out)
		}
		if !strings.Contains(out, "withheld as out of date") {
			t.Errorf("%s reported only the missing project and dropped the withheld-globals explanation:\n%s", surface, out)
		}
		if !strings.Contains(out, "ghost_memories_list") {
			t.Errorf("%s did not point at ghost_memories_list as the global resource does:\n%s", surface, out)
		}
		if !strings.Contains(out, "is not registered with Ghost yet") {
			t.Errorf("%s dropped the not-registered sentence:\n%s", surface, out)
		}
		if !strings.Contains(out, wanted) {
			t.Errorf("%s did not name the project the caller asked for:\n%s", surface, out)
		}
	}

	check("ghost_project_context", resultText(callTool(t, session, "ghost_project_context",
		map[string]any{"project_id": wanted})))

	ctx := context.Background()
	rr, err := session.ReadResource(ctx, &mcp.ReadResourceParams{
		URI: "ghost://project/" + wanted + "/context",
	})
	if err != nil {
		t.Fatalf("ReadResource context: %v", err)
	}
	if len(rr.Contents) != 1 {
		t.Fatalf("expected 1 resource content, got %d", len(rr.Contents))
	}
	check("the context resource", rr.Contents[0].Text)

	pr, err := session.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      "recall_project",
		Arguments: map[string]string{"project_id": wanted},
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
	check("the recall_project prompt", tc.Text)
}

type countFailsStore struct{ *memory.Store }

func (countFailsStore) CountMemories(context.Context, string) (int, error) {
	return 0, errors.New("count refused")
}

func TestTheGlobalMemoriesResourceReturnsAFailedCountRatherThanTheCensus(t *testing.T) {
	srv := New(countFailsStore{newValidityStore(t)}, slog.New(slog.NewTextHandler(os.Stderr, nil)), "test")
	rr, err := connectedClient(t, srv).ReadResource(context.Background(), &mcp.ReadResourceParams{URI: "ghost://memories/global"})
	if err == nil {
		t.Fatalf("a failed count was reported as an answer: %q", rr.Contents[0].Text)
	}
}
