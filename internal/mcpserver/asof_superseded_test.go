package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/memory"
)

func containsLineFor(out, id, want string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "] `"+id+"` (") && strings.Contains(line, want) {
			return true
		}
	}
	return false
}

func lineForID(out, id string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "] `"+id+"` (") {
			return line
		}
	}
	return ""
}

type supersedesLinker interface {
	CreateLink(ctx context.Context, sourceID, targetID, relation string, strength float32, source string) error
}

func saveMemoryID(t *testing.T, session *mcp.ClientSession, projectID, content string, importance float64) string {
	t.Helper()
	args := map[string]any{"content": content, "category": "fact", "importance": importance}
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

func linkSupersedes(t *testing.T, srv *Server, newer, older string) {
	t.Helper()
	lc, ok := srv.store.(supersedesLinker)
	if !ok {
		t.Fatalf("store does not support CreateLink")
	}
	if err := lc.CreateLink(context.Background(), newer, older, "supersedes", 1, "manual"); err != nil {
		t.Fatalf("CreateLink(%s supersedes %s): %v", newer, older, err)
	}
}

func TestProjectContextAsOfKeepsSupersededMarker(t *testing.T) {
	srv, session := newCapSession(t)

	oldProj := saveMemoryID(t, session, "test-project", "old project fact", 0.8)
	newProj := saveMemoryID(t, session, "test-project", "new project fact", 0.7)
	oldGlobal := saveMemoryID(t, session, "_global", "old global fact", 0.8)
	newGlobal := saveMemoryID(t, session, "_global", "new global fact", 0.7)
	linkSupersedes(t, srv, newProj, oldProj)
	linkSupersedes(t, srv, newGlobal, oldGlobal)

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

func TestProjectContextAsOfOmitsSupersederOutsideLimit(t *testing.T) {
	srv, session := newCapSession(t)
	oldID := saveMemoryID(t, session, "test-project", "old project fact kept by the limit", 0.9)
	newID := saveMemoryID(t, session, "test-project", "new project fact outside the limit", 0.1)
	linkSupersedes(t, srv, newID, oldID)

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
		"limit":      1,
	}))
	oldLine := lineForID(out, oldID)
	if oldLine == "" {
		t.Fatalf("old row missing from limited answer:\n%s", out)
	}
	if line := lineForID(out, newID); line != "" {
		t.Fatalf("the superseder was rendered despite limit=1:\n%s", out)
	}
	if strings.Contains(oldLine, "superseded_by=") || strings.Contains(oldLine, "[superseded by a newer note]") {
		t.Errorf("old row names superseder outside limit: %q", oldLine)
	}
}

func TestProjectContextAsOfMarksThroughCoPresentSupersederWhenNewestIsOutsideLimit(t *testing.T) {
	srv, session := newCapSession(t)
	target := saveMemoryID(t, session, "test-project", "old project fact kept by the limit", 0.9)
	coPresent := saveMemoryID(t, session, "test-project", "project fact on the page", 0.5)
	newest := saveMemoryID(t, session, "test-project", "newest superseder outside the limit", 0.1)
	linkSupersedes(t, srv, coPresent, target)
	linkSupersedes(t, srv, newest, target)

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
		"limit":      2,
	}))
	if line := lineForID(out, newest); line != "" {
		t.Fatalf("the newest superseder was rendered despite limit=2:\n%s", out)
	}
	line := lineForID(out, target)
	if line == "" {
		t.Fatalf("target missing from the limited answer:\n%s", out)
	}
	if !strings.Contains(line, "[superseded by a newer note]") || !strings.Contains(line, "superseded_by=`"+coPresent+"`") {
		t.Errorf("co-present live superseder did not mark the target: %q", line)
	}
}

func TestProjectContextAsOfIgnoresScopeConflictingSuperseder(t *testing.T) {
	srv, session := newCapSession(t)
	saveScoped := func(content string, importance float64, environment string) string {
		res := callTool(t, session, "ghost_memory_save", map[string]any{
			"project_id": "test-project", "content": content, "category": "fact",
			"importance": importance, "scope": map[string]any{"environment": environment},
		})
		if res.IsError {
			t.Fatalf("save: %s", resultText(res))
		}
		id, ok := extractID(resultText(res))
		if !ok {
			t.Fatalf("no id in %q", resultText(res))
		}
		return id
	}
	target := saveScoped("target fact in production", 0.9, "production")
	dev := saveScoped("superseder fact in development", 0.5, "development")
	linkSupersedes(t, srv, dev, target)

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
	}))
	line := lineForID(out, target)
	if line == "" {
		t.Fatalf("target missing from answer:\n%s", out)
	}
	if strings.Contains(line, "superseded_by=") || strings.Contains(line, "[superseded by a newer note]") {
		t.Errorf("conflicting-scope superseder marked the target: %q", line)
	}
}

func TestProjectContextAsOfTruncatedAnswerKeepsCutNotice(t *testing.T) {
	srv, session := newCapSession(t)
	srv.searchMaxBytes = 2500
	for i := 0; i < 8; i++ {
		saveMemoryID(t, session, "test-project", fmt.Sprintf("large fact text %d ", i)+strings.Repeat("x", 900), 0.7)
	}
	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
	}))
	if !strings.Contains(out, "7 rows were cut") {
		t.Fatalf("truncated as_of answer does not report the cut rows:\n%s", out)
	}
	if !strings.Contains(out, "2500-byte response budget") {
		t.Fatalf("truncated as_of answer does not name the budget:\n%s", out)
	}
	if len(out) > 2500 {
		t.Errorf("truncated as_of answer is %d bytes, over the 2500-byte budget", len(out))
	}
}

func TestProjectContextAsOfCapOmitsCutSuperseder(t *testing.T) {
	srv, session := newCapSession(t)
	oldID := saveMemoryID(t, session, "test-project", "old project fact "+strings.Repeat("a", 900), 0.9)
	newID := saveMemoryID(t, session, "test-project", "new project fact "+strings.Repeat("b", 900), 0.1)
	linkSupersedes(t, srv, newID, oldID)
	srv.searchMaxBytes = 2500

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
	}))
	oldLine := lineForID(out, oldID)
	if oldLine == "" {
		t.Fatalf("old row missing from capped answer:\n%s", out)
	}
	if lineForID(out, newID) != "" {
		t.Fatalf("superseder was not cut by the response cap:\n%s", out)
	}
	if strings.Contains(oldLine, "superseded_by=") || strings.Contains(oldLine, "[superseded by a newer note]") {
		t.Errorf("old row names superseder cut by the response cap: %q", oldLine)
	}
	if !strings.Contains(out, "1 row was cut") {
		t.Fatalf("capped answer does not report the cut row:\n%s", out)
	}
}

func countMemoryLines(out string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "- [") && strings.Contains(line, "] `") {
			n++
		}
	}
	return n
}

func TestProjectContextAsOfCapDoesNotOvercutForOffPageSuperseder(t *testing.T) {
	srv, session := newCapSession(t)
	srv.searchMaxBytes = 5000
	ctx := context.Background()
	projectIDs := make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		id := saveMemoryID(t, session, "test-project", fmt.Sprintf("project fact %02d %s", i, strings.Repeat("p", 160)), 0.9)
		projectIDs = append(projectIDs, id)
	}
	globalID := saveMemoryID(t, session, "_global", fmt.Sprintf("global superseder %s", strings.Repeat("g", 160)), 0.5)

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	noLinks := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
		"limit":      100,
	}))
	noLinksCount := countMemoryLines(noLinks)
	if noLinksCount == 0 || noLinksCount >= 31 {
		t.Fatalf("fixture did not force a cap cut without links (rows=%d):\n%s", noLinksCount, noLinks)
	}

	lc, ok := srv.store.(supersedesLinker)
	if !ok {
		t.Fatalf("store does not support CreateLink")
	}
	for _, id := range projectIDs {
		if err := lc.CreateLink(ctx, globalID, id, "supersedes", 1, "manual"); err != nil {
			t.Fatalf("CreateLink(%s supersedes %s): %v", globalID, id, err)
		}
	}

	withLinks := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
		"limit":      100,
	}))
	withLinksCount := countMemoryLines(withLinks)
	if withLinksCount != noLinksCount {
		t.Fatalf("off-page superseder changed capped row count: noLinks=%d withLinks=%d\nnoLinks:\n%s\nwithLinks:\n%s", noLinksCount, withLinksCount, noLinks, withLinks)
	}
	if strings.Contains(withLinks, "superseded_by=`"+globalID+"`") || strings.Contains(withLinks, "[superseded by a newer note]") {
		t.Fatalf("cut superseder was named in capped answer:\n%s", withLinks)
	}
}

func TestProjectContextAsOfCapReportsCumulativeCutCount(t *testing.T) {
	srv, session := newCapSession(t)
	srv.searchMaxBytes = 1900
	for i := 0; i < 5; i++ {
		saveMemoryID(t, session, "test-project", fmt.Sprintf("project fact %02d %s", i, strings.Repeat("p", 180)), 0.9)
	}
	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
		"limit":      100,
	}))
	rows := countMemoryLines(out)
	if rows == 0 || rows >= 5 {
		t.Fatalf("fixture did not force a cap cut (rows=%d len=%d):\n%s", rows, len(out), out)
	}
	want := fmt.Sprintf("%d rows were cut", 5-rows)
	if 5-rows == 1 {
		want = "1 row was cut"
	}
	if !strings.Contains(out, want) {
		t.Fatalf("answer does not report cumulative cut count %q:\n%s", want, out)
	}
	if len(out) > 1900 {
		t.Fatalf("answer over budget: len=%d", len(out))
	}
	st, ok := srv.store.(*memory.Store)
	if !ok {
		t.Fatalf("store is not *memory.Store")
	}
	records, err := st.RetrievalRecords(context.Background(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want 1", len(records))
	}
	kept, dropped := 0, 0
	for _, v := range records[0].Verdicts {
		if v.Kept {
			kept++
		} else {
			dropped++
		}
	}
	if kept != rows || dropped != 5-rows {
		t.Fatalf("record kept=%d dropped=%d, want kept=%d dropped=%d", kept, dropped, rows, 5-rows)
	}
}

func TestProjectContextAsOfCapKeepsLastRowAndRecordsIt(t *testing.T) {
	srv, session := newCapSession(t)
	srv.searchMaxBytes = 1200
	for i := 0; i < 5; i++ {
		saveMemoryID(t, session, "test-project", fmt.Sprintf("project fact %02d %s", i, strings.Repeat("p", 180)), 0.9)
	}
	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
		"limit":      100,
	}))
	if rows := countMemoryLines(out); rows != 1 {
		t.Fatalf("low-cap as_of answer rendered %d rows, want the sole first row kept:\n%s", rows, out)
	}
	st, ok := srv.store.(*memory.Store)
	if !ok {
		t.Fatalf("store is not *memory.Store")
	}
	records, err := st.RetrievalRecords(context.Background(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want 1", len(records))
	}
	kept := 0
	for _, v := range records[0].Verdicts {
		if v.Kept {
			kept++
		}
	}
	if kept != 1 {
		t.Fatalf("record keeps %d rows, want the 1 rendered row: %+v", kept, records[0].Verdicts)
	}
}

func TestProjectContextAsOfDemotesSupersededRowBelowSuperseder(t *testing.T) {
	srv, session := newCapSession(t)

	oldID := saveMemoryID(t, session, "test-project", "old project fact", 1.0)
	newID := saveMemoryID(t, session, "test-project", "new project fact", 0.1)
	linkSupersedes(t, srv, newID, oldID)

	asOf := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"as_of":      asOf,
	}))

	oldLine := lineForID(out, oldID)
	newLine := lineForID(out, newID)
	if oldLine == "" || newLine == "" {
		t.Fatalf("expected both rows in output:\n%s", out)
	}
	if !strings.Contains(oldLine, "[superseded by a newer note]") {
		t.Fatalf("old row missing superseded marker:\n%s", out)
	}
	oldPos := strings.Index(out, "`"+oldID+"`")
	newPos := strings.Index(out, "`"+newID+"`")
	if oldPos < newPos {
		t.Errorf("superseded row appears before its superseder:\n%s", out)
	}
}
