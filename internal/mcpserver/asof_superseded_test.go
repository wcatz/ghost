package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"
)

func containsLineFor(out, id, want string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "] `"+id+"` (") && strings.Contains(line, want) {
			return true
		}
	}
	return false
}

func TestProjectContextAsOfKeepsSupersededMarker(t *testing.T) {
	srv, session := newCapSession(t)
	ctx := context.Background()

	save := func(projectID, content string) string {
		t.Helper()
		args := map[string]any{"content": content, "category": "fact"}
		tool := "ghost_memory_save"
		if projectID == "_global" {
			tool = "ghost_save_global"
		} else {
			args["project_id"] = projectID
		}
		res := callTool(t, session, tool, args)
		if res.IsError {
			t.Fatalf("save: %s", resultText(res))
		}
		id, ok := extractID(resultText(res))
		if !ok {
			t.Fatalf("no id in %q", resultText(res))
		}
		return id
	}

	oldProj := save("test-project", "old project fact")
	newProj := save("test-project", "new project fact")
	oldGlobal := save("_global", "old global fact")
	newGlobal := save("_global", "new global fact")

	type linkCreator interface {
		CreateLink(ctx context.Context, sourceID, targetID, relation string, strength float32, source string) error
	}
	lc, ok := srv.store.(linkCreator)
	if !ok {
		t.Fatalf("store does not support CreateLink")
	}
	for _, pair := range [][2]string{{newProj, oldProj}, {newGlobal, oldGlobal}} {
		if err := lc.CreateLink(ctx, pair[0], pair[1], "supersedes", 1, "manual"); err != nil {
			t.Fatalf("CreateLink(%s supersedes %s): %v", pair[0], pair[1], err)
		}
	}

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
	}))

	if !containsLineFor(out, oldProj, "[superseded by a newer note]") {
		t.Fatalf("old project row missing superseded marker:\n%s", out)
	}
	if !containsLineFor(out, oldProj, "superseded_by=`"+newProj+"`") {
		t.Fatalf("old project row missing superseded_by:\n%s", out)
	}
	if containsLineFor(out, newProj, "superseded_by=") || containsLineFor(out, newProj, "[superseded by a newer note]") {
		t.Fatalf("new project row should not be marked superseded:\n%s", out)
	}
	if !containsLineFor(out, oldGlobal, "[superseded by a newer note]") {
		t.Fatalf("old global row missing superseded marker:\n%s", out)
	}
	if !containsLineFor(out, oldGlobal, "superseded_by=`"+newGlobal+"`") {
		t.Fatalf("old global row missing superseded_by:\n%s", out)
	}
	if containsLineFor(out, newGlobal, "superseded_by=") || containsLineFor(out, newGlobal, "[superseded by a newer note]") {
		t.Fatalf("new global row should not be marked superseded:\n%s", out)
	}
}
