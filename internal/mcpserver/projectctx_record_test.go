package mcpserver

// #850: the project-context surface records the calls it rendered.
// carried a `project_context` source value since #646, and the per-source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

const projectContextSentinel = "SENTINEL-PROJECT-CONTEXT-TEXT-7b2e"

func projectRecordStore(t *testing.T) (*memory.Store, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB(%s): %v", dbPath, err)
	}
	t.Cleanup(func() { _ = db.Close() })

	st := memory.NewStore(db, recordTestLogger())
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global project: %v", err)
	}
	if err := st.EnsureProject(ctx, "vproj", t.TempDir(), "vproj"); err != nil {
		t.Fatalf("EnsureProject vproj: %v", err)
	}
	return st, dbPath
}

func recordTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestProjectContextRecordsTheCallItRendered(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	id := saveValidityRow(t, session, projectContextSentinel, nil)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
	if !strings.Contains(out, projectContextSentinel) {
		t.Fatalf("the block did not render the fixture's memory, so nothing below is about a rendered row:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("one project-context call recorded %d rows, want exactly 1 — the tool reads the union window once and "+
			"renders its Global section out of that same window, so a second row would be a read that never happened. "+
			"Recorded: %+v", len(records), records)
	}

	got := records[0]
	if got.Source != "project_context" {
		t.Errorf("source = %q, want project_context — the audit splits its denominators by this column", got.Source)
	}
	if got.ProjectID != "vproj" {
		t.Errorf("project_id = %q, want vproj", got.ProjectID)
	}
	if got.QueryHash != "" {
		t.Errorf("query_hash = %q, want empty — this call carried no question, and a digest of \"\" would be the same "+
			"constant on every listing", got.QueryHash)
	}
	if got.SessionID != "" {
		t.Errorf("session_id = %q, want empty: this fixture pins CLAUDE_CODE_SESSION_ID empty with t.Setenv, and the "+
			"server reads it once at construction, so the id it records is \"\"; the fixture's transport assigns no id either", got.SessionID)
	}
	if got.AsOf != "" {
		t.Errorf("as_of = %q, want empty for a current read", got.AsOf)
	}
	if got.Outcome == "" {
		t.Error("outcome = \"\", want the assembler's own verdict: the audit reads it, and an absent one is a hole rather " +
			"than an answer")
	}
	if len(got.Verdicts) != 1 || got.Verdicts[0].ID != id || !got.Verdicts[0].Kept {
		t.Errorf("verdicts = %+v, want the one rendered row %s kept", got.Verdicts, id)
	}
}

func TestProjectContextAsOfRecordsTheCallItRendered(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, dbPath := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	id := saveValidityRow(t, session, projectContextSentinel, nil)

	const instant = "2035-01-01T00:00:00Z"
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      instant,
	}))
	if !strings.Contains(out, projectContextSentinel) || !strings.Contains(out, "as_of "+instant) {
		t.Fatalf("the historical block did not render the fixture's memory at %s, so nothing below is about a rendered row:\n%s", instant, out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("one historical project-context call recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
	}

	got := records[0]
	if got.Source != "project_context" {
		t.Errorf("source = %q, want project_context", got.Source)
	}
	if got.ProjectID != "vproj" {
		t.Errorf("project_id = %q, want vproj", got.ProjectID)
	}
	if got.QueryHash != "" {
		t.Errorf("query_hash = %q, want empty — a listing carries no question", got.QueryHash)
	}
	if got.SessionID != "" {
		t.Errorf("session_id = %q, want empty under the pinned empty host session id", got.SessionID)
	}
	if got.AsOf != instant {
		t.Errorf("as_of = %q, want %q — the record names the instant the historical read was answered at", got.AsOf, instant)
	}
	if got.Outcome != "answerable" || got.Reason != "not_applicable" {
		t.Errorf("outcome/reason = (%q, %q), want (answerable, not_applicable)", got.Outcome, got.Reason)
	}
	if len(got.Verdicts) != 1 || got.Verdicts[0].ID != id || !got.Verdicts[0].Kept {
		t.Errorf("verdicts = %+v, want the one rendered row %s kept", got.Verdicts, id)
	}

	db, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("OpenReadDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	for _, column := range []string{"project_id", "session_id", "source", "query_hash", "as_of", "reason", "verdicts", "outcome", "recorded_at"} {
		var leaked int
		if err := db.QueryRow(`SELECT count(*) FROM retrieval_record WHERE instr(`+column+`, ?) > 0`, projectContextSentinel).Scan(&leaked); err != nil {
			t.Fatalf("scan retrieval_record.%s for the sentinel: %v", column, err)
		}
		if leaked != 0 {
			t.Errorf("retrieval_record.%s holds the rendered memory's text in %d row(s)", column, leaked)
		}
	}
}

func TestProjectContextAsOfRecordsTheGlobalReadForAnUnresolvedProject(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	res := callTool(t, session, "ghost_save_global", map[string]any{
		"content": "a cross-project preference", "category": "preference",
	})
	if res.IsError {
		t.Fatalf("save_global: %s", resultText(res))
	}
	id, ok := extractID(resultText(res))
	if !ok {
		t.Fatalf("save_global carried no memory id: %q", resultText(res))
	}

	const instant = "2035-01-01T00:00:00Z"
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "no-such-project-record",
		"as_of":      instant,
	}))
	if !strings.Contains(out, "a cross-project preference") || !strings.Contains(out, "as_of "+instant) {
		t.Fatalf("the historical block did not render the global row at %s:\n%s", instant, out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("one historical call for an unresolved project recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
	}
	got := records[0]
	if got.Source != "project_context" {
		t.Errorf("source = %q, want project_context", got.Source)
	}
	if got.ProjectID != memory.GlobalProjectID {
		t.Errorf("project_id = %q, want %q — the record names the bucket the read answered from", got.ProjectID, memory.GlobalProjectID)
	}
	if got.AsOf != instant {
		t.Errorf("as_of = %q, want %q", got.AsOf, instant)
	}
	if got.Outcome != "answerable" || got.Reason != "not_applicable" {
		t.Errorf("outcome/reason = (%q, %q), want (answerable, not_applicable)", got.Outcome, got.Reason)
	}
	if len(got.Verdicts) != 1 || got.Verdicts[0].ID != id || !got.Verdicts[0].Kept {
		t.Errorf("verdicts = %+v, want the one rendered global row %s kept", got.Verdicts, id)
	}
}

func TestProjectContextAsOfRecordsWithheldAndCutRowsAsDropped(t *testing.T) {
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	liveA := saveValidityRow(t, session, "zephyr quartz policy", nil)
	liveB := saveValidityRow(t, session, "marble fountain note", nil)
	expired := saveValidityRow(t, session, "cobalt retired claim", map[string]any{
		"valid_from":  "2020-01-01",
		"valid_until": "2021-01-01",
	})

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
		"limit":      1,
	}))
	if strings.Contains(out, "cobalt retired claim") {
		t.Fatalf("the validity-withheld row reached the historical block:\n%s", out)
	}
	if !strings.Contains(out, "zephyr quartz policy") && !strings.Contains(out, "marble fountain note") {
		t.Fatalf("the historical block rendered neither live row:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
	}
	keptID := ""
	dropped := map[string]memory.RowVerdict{}
	for _, v := range records[0].Verdicts {
		if v.Kept {
			keptID = v.ID
			continue
		}
		dropped[v.ID] = v
	}
	if keptID != liveA && keptID != liveB {
		t.Errorf("kept verdict = %q, want one of the two live rows %s/%s: %+v", keptID, liveA, liveB, records[0].Verdicts)
	}
	cutID := liveA
	if keptID == liveA {
		cutID = liveB
	}
	cut, ok := dropped[cutID]
	if !ok {
		t.Fatalf("over-limit live row %s absent from verdicts: %+v", cutID, records[0].Verdicts)
	}
	if cut.Stage != "budget" || cut.Reason != "slice_budget" {
		t.Errorf("over-limit row %s stage/reason = (%q, %q), want budget/slice_budget", cutID, cut.Stage, cut.Reason)
	}
	var expiredVerdict memory.RowVerdict
	found := false
	for _, v := range records[0].Verdicts {
		if v.ID == expired {
			expiredVerdict = v
			found = true
		}
	}
	if !found {
		t.Fatalf("validity-withheld row %s absent from verdicts: %+v", expired, records[0].Verdicts)
	}
	if expiredVerdict.Kept || expiredVerdict.Stage != "validity" || expiredVerdict.Reason != "expired" {
		t.Errorf("validity-withheld row verdict = %+v, want dropped at validity/expired", expiredVerdict)
	}
}

func TestProjectContextAsOfRecordsRowsCutByResponseCapAsDropped(t *testing.T) {
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	var ids []string
	for i := 0; i < 6; i++ {
		content := fmt.Sprintf("project row %02d %s", i, strings.Repeat(fmt.Sprintf("alpha%02d ", i), 220))
		ids = append(ids, saveValidityRow(t, session, content, map[string]any{"importance": 0.2}))
	}
	for i := 0; i < 4; i++ {
		content := fmt.Sprintf("global row %02d %s", i, strings.Repeat(fmt.Sprintf("beta%02d ", i), 220))
		ids = append(ids, saveGlobalValidityRow(t, session, content, map[string]any{"importance": 0.9}))
	}

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	rendered := map[string]bool{}
	for _, id := range ids {
		if strings.Contains(out, id) {
			rendered[id] = true
		}
	}
	if len(rendered) == 0 || len(rendered) == len(ids) {
		t.Fatalf("fixture did not overflow the response cap: %d of %d rows rendered\n%s", len(rendered), len(ids), out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
	}
	if len(records[0].Verdicts) != len(ids) {
		t.Fatalf("verdicts = %d, want one per considered row (%d): %+v", len(records[0].Verdicts), len(ids), records[0].Verdicts)
	}
	kept := map[string]bool{}
	for _, v := range records[0].Verdicts {
		if v.Kept {
			kept[v.ID] = true
			continue
		}
		if v.Stage != "response_fit" || v.Reason != "response_budget" {
			t.Errorf("row %s dropped at (%q, %q), want (response_fit, response_budget)", v.ID, v.Stage, v.Reason)
		}
	}
	if len(kept) != len(rendered) {
		t.Errorf("recorded kept = %d ids, rendered = %d ids: kept=%v rendered=%v", len(kept), len(rendered), kept, rendered)
	}
	for id := range kept {
		if !rendered[id] {
			t.Errorf("row %s is recorded as kept but is not in the answer", id)
		}
	}
	for id := range rendered {
		if !kept[id] {
			t.Errorf("row %s is in the answer but is not recorded as kept", id)
		}
	}
}

func TestProjectContextAsOfRecordsSoleOversizedRowAsKept(t *testing.T) {
	st, _ := projectRecordStore(t)
	srv := New(st, recordTestLogger(), "test")
	srv.searchMaxBytes = 1000
	session := connectedClient(t, srv)
	id := saveValidityRow(t, session, "oversized "+strings.Repeat("solitary ", 300), nil)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	if !strings.Contains(out, id) {
		t.Fatalf("the sole oversized row was not kept whole in the answer:\n%s", out)
	}
	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 || len(records[0].Verdicts) != 1 || records[0].Verdicts[0].ID != id || !records[0].Verdicts[0].Kept {
		t.Fatalf("records = %+v, want one row verdict keeping the sole oversized row %s", records, id)
	}
}

func TestRecordAsOfProjectContextReportsAllOverBudgetWhenCapCutEveryRow(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	srv := New(st, recordTestLogger(), "test")
	const cutID = "cutbycap"
	srv.recordAsOfProjectContext(t.Context(), "vproj", time.Date(2035, 1, 1, 0, 0, 0, 0, time.UTC), 1, nil,
		[]assemble.Decision{{
			ID: cutID, ProjectID: "vproj", Stage: assemble.StageResponseFit, Reason: assemble.ReasonBudgetDropped,
		}})

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
	}
	if records[0].Outcome != string(assemble.OutcomeEmpty) || records[0].Reason != assemble.ReasonAllOverBudget {
		t.Errorf("outcome/reason = (%q, %q), want (empty, all_over_budget)", records[0].Outcome, records[0].Reason)
	}
	if len(records[0].Verdicts) != 1 || records[0].Verdicts[0].ID != cutID || records[0].Verdicts[0].Kept ||
		records[0].Verdicts[0].Stage != assemble.StageResponseFit || records[0].Verdicts[0].Reason != assemble.ReasonBudgetDropped {
		t.Errorf("verdicts = %+v, want one response_fit drop for %s", records[0].Verdicts, cutID)
	}
}

func TestProjectContextAsOfRecordsEmptyOutcomeReasons(t *testing.T) {
	t.Run("no memories", func(t *testing.T) {
		st, _ := projectRecordStore(t)
		_, session := validityServerFor(t, st)
		saveValidityRow(t, session, "zephyr quartz policy", nil)

		out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
			"project_id": "vproj",
			"as_of":      "2020-01-01T00:00:00Z",
		}))
		if strings.Contains(out, "zephyr quartz policy") {
			t.Fatalf("a row that did not exist yet was rendered:\n%s", out)
		}
		records, err := st.RetrievalRecords(t.Context(), 10)
		if err != nil {
			t.Fatalf("RetrievalRecords: %v", err)
		}
		if len(records) != 1 {
			t.Fatalf("recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
		}
		if records[0].Outcome != "empty" || records[0].Reason != "no_memories" {
			t.Errorf("outcome/reason = (%q, %q), want (empty, no_memories)", records[0].Outcome, records[0].Reason)
		}
	})
	t.Run("all invalid", func(t *testing.T) {
		st, _ := projectRecordStore(t)
		_, session := validityServerFor(t, st)
		saveValidityRow(t, session, "cobalt retired claim", map[string]any{
			"valid_from":  "2020-01-01",
			"valid_until": "2021-01-01",
		})

		out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
			"project_id": "vproj",
			"as_of":      "2035-01-01T00:00:00Z",
		}))
		if strings.Contains(out, "cobalt retired claim") {
			t.Fatalf("a validity-withheld row was rendered:\n%s", out)
		}
		records, err := st.RetrievalRecords(t.Context(), 10)
		if err != nil {
			t.Fatalf("RetrievalRecords: %v", err)
		}
		if len(records) != 1 {
			t.Fatalf("recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
		}
		if records[0].Outcome != "empty" || records[0].Reason != "all_invalid" {
			t.Errorf("outcome/reason = (%q, %q), want (empty, all_invalid)", records[0].Outcome, records[0].Reason)
		}
	})
}

func TestTheProjectContextResourceRecordsBothOfItsReads(t *testing.T) {
	st, _ := projectRecordStore(t)
	srv, session := validityServerFor(t, st)
	id := saveValidityRow(t, session, projectContextSentinel, nil)

	text, err := srv.buildProjectContext(t.Context(), "vproj", "", searchResponseMaxBytes)
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	if !strings.Contains(text, projectContextSentinel) {
		t.Fatalf("the block did not render the fixture's memory, so nothing below is about a rendered row:\n%s", text)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("the resource recorded %d rows, want 2 — the union window plus the Global section's own read at its own "+
			"cap, and each is a retrieval with its own budget and verdicts. Recorded: %+v", len(records), records)
	}

	union := records[len(records)-1]
	if union.Source != "project_context" {
		t.Errorf("the union read's source = %q, want project_context", union.Source)
	}
	if union.ProjectID != "vproj" {
		t.Errorf("the union read's project_id = %q, want vproj", union.ProjectID)
	}
	if len(union.Verdicts) != 1 || union.Verdicts[0].ID != id || !union.Verdicts[0].Kept {
		t.Errorf("the union read's verdicts = %+v, want the one rendered row %s kept", union.Verdicts, id)
	}

	globals := records[0]
	if globals.Source != "project_context" {
		t.Errorf("the Global section's row has source = %q, want project_context", globals.Source)
	}
	if globals.ProjectID != memory.GlobalProjectID {
		t.Errorf("the Global section's row has project_id = %q, want %q — it read the global bucket, and attributing it "+
			"to the requesting project would put a window of other projects' rows in that project's denominator",
			globals.ProjectID, memory.GlobalProjectID)
	}
	if len(globals.Verdicts) != 0 {
		t.Errorf("the Global section's row kept %d row(s) (%+v), want none: this fixture holds no `_global` memory",
			len(globals.Verdicts), globals.Verdicts)
	}
}

// records, because it moved onto the assembler and #850's rule is that every surface
// assumed. Before #581 the resource read `_global` through `Store.GetTopMemories`,
func TestTheGlobalMemoriesResourceRecordsItsRead(t *testing.T) {
	st, _ := projectRecordStore(t)
	srv, session := validityServerFor(t, st)
	id := saveGlobalValidityRow(t, session, projectContextSentinel, nil)

	out := renderGlobalMemoriesResource(t, srv)
	if !strings.Contains(out, projectContextSentinel) {
		t.Fatalf("the resource did not render the fixture's memory, so the verdicts below are about a row nobody saw:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("one read of ghost://memories/global recorded %d rows, want exactly 1 — the surface reads the bucket once. "+
			"Recorded: %+v", len(records), records)
	}

	got := records[0]
	if got.Source != "project_context" {
		t.Errorf("source = %q, want project_context — this surface reaches the assembler through "+
			"assembleProjectContextTo and writes its record after the render cap, and the audit splits its denominators by this column", got.Source)
	}
	if got.ProjectID != memory.GlobalProjectID {
		t.Errorf("project_id = %q, want %q — it read the cross-project bucket, so that is what the row is a statement about",
			got.ProjectID, memory.GlobalProjectID)
	}
	if got.QueryHash != "" {
		t.Errorf("query_hash = %q, want empty — a listing carried no question, and a digest of \"\" would be the same "+
			"constant on every read of this resource", got.QueryHash)
	}
	if got.Outcome == "" {
		t.Error("outcome = \"\", want the assembler's own verdict: the audit reads it, and an absent one is a hole rather " +
			"than an answer")
	}
	if len(got.Verdicts) != 1 || got.Verdicts[0].ID != id || !got.Verdicts[0].Kept {
		t.Errorf("verdicts = %+v, want the one rendered row %s kept", got.Verdicts, id)
	}
}

type refusingRecordStore struct {
	*memory.Store
	calls atomic.Int32
}

func (s *refusingRecordStore) RecordRetrieval(context.Context, memory.RetrievalRecord) error {
	s.calls.Add(1)
	return errors.New("the audit is on fire")
}

// this file — the tool's union read, the resource's two reads, and (since #581) the
func TestTheProjectContextToolRecordsOneRowOnBothOfItsUnmatchedShapes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		projectID string
		why       string
	}{
		{"the bucket itself", memory.GlobalProjectID,
			"IncludeGlobal is unset when the project IS `_global`, so this read is `_global`-only rather than a union " +
				"with an empty half — one read, one row"},
		{"an unresolved name", "nosuchproject",
			"the unresolved branch renders the Global section alone and SKIPS the project-keyed read, so again one " +
				"read and one row; a union here would have matched nothing and still been recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := projectRecordStore(t)
			_, session := validityServerFor(t, st)
			id := saveGlobalValidityRow(t, session, projectContextSentinel, nil)

			out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": tc.projectID}))
			if !strings.Contains(out, projectContextSentinel) {
				t.Fatalf("the block did not render the fixture's global memory, so the row below is about a read "+
					"that returned nothing:\n%s", out)
			}

			records, err := st.RetrievalRecords(t.Context(), 10)
			if err != nil {
				t.Fatalf("RetrievalRecords: %v", err)
			}
			if len(records) != 1 {
				t.Fatalf("recorded %d rows, want exactly 1 — %s. Recorded: %+v", len(records), tc.why, records)
			}
			got := records[0]
			if got.Source != "project_context" {
				t.Errorf("source = %q, want project_context", got.Source)
			}
			if got.ProjectID != memory.GlobalProjectID {
				t.Errorf("project_id = %q, want %q — this read named the `_global` bucket, and attributing it to "+
					"anything else would put another bucket's window in that project's denominator", got.ProjectID, memory.GlobalProjectID)
			}
			if got.QueryHash != "" {
				t.Errorf("query_hash = %q, want empty — a listing carried no question", got.QueryHash)
			}
			if len(got.Verdicts) != 1 || got.Verdicts[0].ID != id || !got.Verdicts[0].Kept {
				t.Errorf("verdicts = %+v, want the one rendered global row %s kept — a verdict naming any other id "+
					"would make the per-call figure in the audit a claim about a row this read never returned",
					got.Verdicts, id)
			}
		})
	}
}

func TestTheProjectContextRecordCarriesNoMemoryText(t *testing.T) {
	st, dbPath := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	saveValidityRow(t, session, projectContextSentinel, nil)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
	if !strings.Contains(out, projectContextSentinel) {
		t.Fatalf("the block did not render the fixture's memory, so the scan below would be vacuous:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) == 0 {
		t.Fatal("the call recorded no row at all, so the scan below would pass on an empty table")
	}

	db, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("OpenReadDB: %v", err)
	}
	defer func() { _ = db.Close() }()

	columns := []string{"project_id", "session_id", "source", "query_hash", "as_of", "reason", "verdicts", "outcome", "recorded_at"}
	for _, column := range columns {
		var leaked int
		if err := db.QueryRow(`SELECT count(*) FROM retrieval_record WHERE instr(`+column+`, ?) > 0`, projectContextSentinel).Scan(&leaked); err != nil {
			t.Fatalf("scan retrieval_record.%s for the sentinel: %v", column, err)
		}
		if leaked != 0 {
			t.Errorf("retrieval_record.%s holds a rendered memory's text in %d row(s): the record is verdicts and ids, "+
				"and a memory's content here outlives the call and travels through every backup", column, leaked)
		}
	}
}

func TestTheGlobalMemoriesResourceRecordCarriesNoQueryOrMemoryText(t *testing.T) {
	st, dbPath := projectRecordStore(t)
	srv, session := validityServerFor(t, st)
	saveGlobalValidityRow(t, session, projectContextSentinel, nil)

	if out := renderGlobalMemoriesResource(t, srv); !strings.Contains(out, projectContextSentinel) {
		t.Fatalf("the resource did not render the fixture's memory, so the scan below would be vacuous:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) == 0 {
		t.Fatal("the read recorded no row at all, so the scan below would pass on an empty table")
	}

	db, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("OpenReadDB: %v", err)
	}
	defer func() { _ = db.Close() }()

	for _, column := range []string{"project_id", "session_id", "source", "query_hash", "as_of", "reason", "verdicts", "outcome", "recorded_at"} {
		var leaked int
		if err := db.QueryRow(`SELECT count(*) FROM retrieval_record WHERE instr(`+column+`, ?) > 0`, projectContextSentinel).Scan(&leaked); err != nil {
			t.Fatalf("scan retrieval_record.%s for the sentinel: %v", column, err)
		}
		if leaked != 0 {
			t.Errorf("retrieval_record.%s holds a rendered global memory's text in %d row(s): the record is verdicts and "+
				"ids, and it now outlives every read of this resource", column, leaked)
		}
	}
}

func TestAProjectContextWhoseRecordIsRefusedStillRendersTheSameBlock(t *testing.T) {
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	saveValidityRow(t, session, projectContextSentinel, nil)

	control := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
	if !strings.Contains(control, projectContextSentinel) {
		t.Fatalf("the control block did not render the fixture's memory:\n%s", control)
	}

	refusing := &refusingRecordStore{Store: st}
	refused := resultText(callTool(t, connectedClient(t, New(refusing, recordTestLogger(), "test")),
		"ghost_project_context", map[string]any{"project_id": "vproj"}))

	if refused != control {
		t.Errorf("the block with the record refused differs from the control block, so a failed measurement changed the "+
			"answer. control:\n%s\nrefused:\n%s", control, refused)
	}
	if got := refusing.calls.Load(); got == 0 {
		t.Error("the refusing store was never asked to record, so this test passed without exercising the refusal: a " +
			"surface that recorded nothing at all would render the same block")
	}
	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Errorf("the table holds %d row(s) after a refused record, want the control run's 1 — a refused write must "+
			"leave nothing behind. Recorded: %+v", len(records), records)
	}
}

func TestProjectContextRenderCapRecordsCutRowsAsDropped(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	seed := func(t *testing.T, st *memory.Store) []string {
		t.Helper()
		ctx := context.Background()
		ids := make([]string, 0, 40)
		for i := 0; i < 20; i++ {
			pid := fmt.Sprintf("projrow%02d", i)
			if _, err := st.CreateWithIDFromCorpus(ctx, "vproj", pid, memory.Memory{
				Category: "fact", Content: fmt.Sprintf("project row %02d %s", i, strings.Repeat("p", 7900)),
				Source: "mcp", Importance: 0.6,
			}); err != nil {
				t.Fatalf("seed project row %s: %v", pid, err)
			}
			ids = append(ids, pid)
			gid := fmt.Sprintf("globrow%02d", i)
			if _, err := st.CreateWithIDFromCorpus(ctx, memory.GlobalProjectID, gid, memory.Memory{
				Category: "fact", Content: fmt.Sprintf("global row %02d %s", i, strings.Repeat("g", 7900)),
				Source: "mcp", Importance: 0.5,
			}); err != nil {
				t.Fatalf("seed global row %s: %v", gid, err)
			}
			ids = append(ids, gid)
		}
		return ids
	}

	cases := []struct {
		name          string
		records       int
		wantEmptyRead bool
		render        func(t *testing.T, srv *Server, session *mcp.ClientSession) string
	}{
		{
			name: "project context tool", records: 1,
			render: func(t *testing.T, _ *Server, session *mcp.ClientSession) string {
				return resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
			},
		},
		{
			name: "project context tool unknown project", records: 1,
			render: func(t *testing.T, _ *Server, session *mcp.ClientSession) string {
				return resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "nosuchproject"}))
			},
		},
		{
			name: "project context resource", records: 2, wantEmptyRead: true,
			render: func(t *testing.T, srv *Server, _ *mcp.ClientSession) string {
				text, err := srv.buildProjectContext(context.Background(), "vproj", "", searchResponseMaxBytes)
				if err != nil {
					t.Fatalf("buildProjectContext: %v", err)
				}
				return text
			},
		},
		{
			name: "project context resource global bucket", records: 1,
			render: func(t *testing.T, srv *Server, _ *mcp.ClientSession) string {
				text, err := srv.buildProjectContext(context.Background(), memory.GlobalProjectID, "", searchResponseMaxBytes)
				if err != nil {
					t.Fatalf("buildProjectContext: %v", err)
				}
				return text
			},
		},
		{
			name: "global memories resource", records: 1,
			render: func(t *testing.T, srv *Server, _ *mcp.ClientSession) string {
				return renderGlobalMemoriesResource(t, srv)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := projectRecordStore(t)
			ids := seed(t, st)
			srv, session := validityServerFor(t, st)
			out := tc.render(t, srv, session)

			rendered := map[string]bool{}
			for _, id := range ids {
				if strings.Contains(out, id) {
					rendered[id] = true
				}
			}
			if len(rendered) == 0 || len(rendered) == len(ids) {
				t.Fatalf("fixture did not overflow the response cap: %d of %d rows rendered", len(rendered), len(ids))
			}

			records, err := st.RetrievalRecords(t.Context(), 10)
			if err != nil {
				t.Fatalf("RetrievalRecords: %v", err)
			}
			if len(records) != tc.records {
				t.Fatalf("recorded %d rows, want %d. Recorded: %+v", len(records), tc.records, records)
			}

			keptAnywhere := map[string]bool{}
			responseFitDropped := 0
			emptyRecords := 0
			for i, rec := range records {
				keptCount := 0
				for _, v := range rec.Verdicts {
					if v.Kept {
						keptCount++
						keptAnywhere[v.ID] = true
						if _, ok := rendered[v.ID]; !ok {
							t.Errorf("record %d keeps %s, but the answer does not render it", i, v.ID)
						}
						continue
					}
					if v.Stage == "response_fit" && v.Reason == "response_budget" {
						responseFitDropped++
						if _, ok := rendered[v.ID]; ok {
							t.Errorf("record %d dropped %s at response_fit, but the answer renders it", i, v.ID)
						}
					}
				}
				if keptCount == 0 {
					emptyRecords++
					if rec.Outcome == string(assemble.OutcomeAnswerable) || rec.Outcome != string(assemble.OutcomeEmpty) ||
						rec.Reason != assemble.ReasonAllOverBudget {
						t.Errorf("record %d has no kept verdict; outcome/reason = (%q, %q), want (%q, %q)",
							i, rec.Outcome, rec.Reason, assemble.OutcomeEmpty, assemble.ReasonAllOverBudget)
					}
				}
			}
			for id := range rendered {
				if !keptAnywhere[id] {
					t.Errorf("rendered row %s is not recorded as kept in any record: %+v", id, records)
				}
			}
			if responseFitDropped == 0 {
				t.Error("no row cut by the render-level response cap was recorded as dropped at response_fit")
			}
			if tc.wantEmptyRead && emptyRecords == 0 {
				t.Errorf("no read had all its rows removed by the render cap; records: %+v", records)
			}
		})
	}
}
