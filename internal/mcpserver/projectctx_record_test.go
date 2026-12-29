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
	if len(records) != 2 {
		t.Fatalf("one project-context call recorded %d rows, want 2 (one per bucket: the project and its _global slice). Recorded: %+v", len(records), records)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		if _, exists := byProject[rec.ProjectID]; exists {
			t.Fatalf("two retrieval_record rows for project_id %q, want one per bucket: %+v", rec.ProjectID, records)
		}
		byProject[rec.ProjectID] = rec
	}

	got, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record attributed to vproj: %+v", records)
	}
	if got.Source != "project_context" {
		t.Errorf("source = %q, want project_context — the audit splits its denominators by this column", got.Source)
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

	glob, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if glob.Source != "project_context" {
		t.Errorf("global source = %q, want project_context", glob.Source)
	}
	if len(glob.Verdicts) != 0 {
		t.Errorf("global verdicts = %+v, want none — no global rows were rendered", glob.Verdicts)
	}
}

func TestProjectContextRecordsGlobalVerdictsUnderGlobalBucket(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	projID := saveValidityRow(t, session, "project sentinel", nil)
	globID := saveGlobalValidityRow(t, session, "global sentinel", nil)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
	if !strings.Contains(out, "project sentinel") || !strings.Contains(out, "global sentinel") {
		t.Fatalf("the block did not render both rows, so the record is not being compared against a mixed read:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("one project-context call that rendered a project row and a _global row recorded %d rows, want 2 (one per bucket). Recorded: %+v", len(records), records)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		if _, exists := byProject[rec.ProjectID]; exists {
			t.Fatalf("two retrieval_record rows for project_id %q, want one per bucket: %+v", rec.ProjectID, records)
		}
		byProject[rec.ProjectID] = rec
	}
	proj, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record attributed to vproj: %+v", records)
	}
	glob, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if len(proj.Verdicts) != 1 || proj.Verdicts[0].ID != projID || !proj.Verdicts[0].Kept {
		t.Errorf("project verdicts = %+v, want only the project row %s kept", proj.Verdicts, projID)
	}
	if len(glob.Verdicts) != 1 || glob.Verdicts[0].ID != globID || !glob.Verdicts[0].Kept {
		t.Errorf("global verdicts = %+v, want only the global row %s kept", glob.Verdicts, globID)
	}
	for name, rec := range map[string]memory.RetrievalRecord{"project": proj, "global": glob} {
		if rec.Source != "project_context" {
			t.Errorf("%s source = %q, want project_context", name, rec.Source)
		}
		if rec.QueryHash != "" {
			t.Errorf("%s query_hash = %q, want empty", name, rec.QueryHash)
		}
	}
}

func TestProjectContextRecordsExpiredGlobalBucketAsAllInvalid(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	saveGlobalValidityRow(t, session, "expired global rule", map[string]any{
		"valid_from": "2020-01-01", "valid_until": "2021-01-01",
	})

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
	if strings.Contains(out, "expired global rule") {
		t.Fatalf("expired global row rendered:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}

	proj, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record attributed to vproj: %+v", records)
	}
	if proj.Outcome != "empty" || proj.Reason != assemble.ReasonNoMemories {
		t.Errorf("project outcome/reason = (%q, %q), want (empty, no_memories)", proj.Outcome, proj.Reason)
	}

	glob, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if glob.Outcome != "empty" || glob.Reason != assemble.ReasonAllInvalid {
		t.Errorf("global outcome/reason = (%q, %q), want (empty, all_invalid)", glob.Outcome, glob.Reason)
	}
}

func TestProjectContextRecordsExpiredGlobalBucketWhenProjectHasRows(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	saveValidityRow(t, session, "live project fact", nil)
	saveGlobalValidityRow(t, session, "expired global rule", map[string]any{
		"valid_from": "2020-01-01", "valid_until": "2021-01-01",
	})

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj"}))
	if !strings.Contains(out, "live project fact") {
		t.Fatalf("live project row missing:\n%s", out)
	}
	if strings.Contains(out, "expired global rule") {
		t.Fatalf("expired global row rendered:\n%s", out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}

	proj, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record attributed to vproj: %+v", records)
	}
	if proj.Outcome != "answerable" || proj.Reason != assemble.ReasonNotApplicable {
		t.Errorf("project outcome/reason = (%q, %q), want (answerable, not_applicable)", proj.Outcome, proj.Reason)
	}

	glob, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if glob.Outcome != "empty" || glob.Reason != assemble.ReasonAllInvalid {
		t.Errorf("global outcome/reason = (%q, %q), want (empty, all_invalid)", glob.Outcome, glob.Reason)
	}
}

func TestProjectContextToolProjectBucketNotNoMemoriesWhenWindowFilledByGlobal(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	ctx := t.Context()
	for i := 0; i < 3; i++ {
		_, err := st.Create(ctx, "vproj", memory.Memory{
			Category: "fact", Content: fmt.Sprintf("project row %d", i), Source: "manual", Importance: 0.1,
		})
		if err != nil {
			t.Fatalf("seed project: %v", err)
		}
	}
	for i := 0; i < 5; i++ {
		_, err := st.Create(ctx, memory.GlobalProjectID, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("global row %d", i), Source: "manual", Importance: 0.9,
		})
		if err != nil {
			t.Fatalf("seed global: %v", err)
		}
	}

	_, session := validityServerFor(t, st)
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj", "limit": 2}))
	if !strings.Contains(out, "global row") {
		t.Fatalf("expected global rows in block:\n%s", out)
	}

	records, err := st.RetrievalRecords(ctx, 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}

	proj, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record attributed to vproj: %+v", records)
	}
	glob, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if len(records) != 2 {
		t.Fatalf("recorded %d rows, want 2 (one per bucket). Recorded: %+v", len(records), records)
	}
	if proj.Outcome != "empty" || proj.Reason != assemble.ReasonNoCandidates {
		t.Fatalf("project outcome/reason = (%q, %q), want (empty, no_candidates): %+v", proj.Outcome, proj.Reason, proj)
	}
	if glob.Outcome != "answerable" || glob.Reason != assemble.ReasonNotApplicable {
		t.Fatalf("global outcome/reason = (%q, %q), want (answerable, not_applicable): %+v", glob.Outcome, glob.Reason, glob)
	}
	kept := 0
	for _, v := range glob.Verdicts {
		if v.Kept {
			kept++
		}
	}
	if kept == 0 {
		t.Fatalf("global record kept no rows, want rendered global rows: %+v", glob)
	}
}

func TestProjectContextToolMixedExpiredAndUnfetchedProjectRows(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	ctx := t.Context()
	_, session := validityServerFor(t, st)
	saveValidityRow(t, session, "expired project row", map[string]any{
		"valid_from": "2020-01-01", "valid_until": "2021-01-01",
	})
	for i := 0; i < 3; i++ {
		saveValidityRow(t, session, fmt.Sprintf("live project row %d", i), nil)
	}
	for i := 0; i < 5; i++ {
		saveGlobalValidityRow(t, session, fmt.Sprintf("global row %d", i), nil)
	}

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "vproj", "limit": 2}))
	if !strings.Contains(out, "global row") {
		t.Fatalf("expected global rows in block:\n%s", out)
	}

	records, err := st.RetrievalRecords(ctx, 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}

	proj, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record attributed to vproj: %+v", records)
	}
	glob, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if len(records) != 2 {
		t.Fatalf("recorded %d rows, want 2 (one per bucket). Recorded: %+v", len(records), records)
	}
	if proj.Outcome != "empty" || proj.Reason != assemble.ReasonNoCandidates {
		t.Fatalf("project outcome/reason = (%q, %q), want (empty, no_candidates): %+v", proj.Outcome, proj.Reason, proj)
	}
	if glob.Outcome != "answerable" || glob.Reason != assemble.ReasonNotApplicable {
		t.Fatalf("global outcome/reason = (%q, %q), want (answerable, not_applicable): %+v", glob.Outcome, glob.Reason, glob)
	}
	kept := 0
	for _, v := range glob.Verdicts {
		if v.Kept {
			kept++
		}
	}
	if kept == 0 {
		t.Fatalf("global record kept no rows, want rendered global rows: %+v", glob)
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
	if got.Outcome != "answerable" || got.Reason != assemble.ReasonNotApplicable {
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

func TestProjectContextAsOfRecordKeepsFractionalInstant(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	saveValidityRow(t, session, "a fractional-instant context row", nil)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00.200Z",
	}))
	const want = "2035-01-01T00:00:00.2Z"
	if !strings.Contains(out, "as_of "+want) {
		t.Fatalf("the historical block did not name the fractional instant %s:\n%s", want, out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want exactly 1. Recorded: %+v", len(records), records)
	}
	if records[0].AsOf != want {
		t.Errorf("record as_of = %q, want the fractional instant %q", records[0].AsOf, want)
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
	if got.Outcome != "answerable" || got.Reason != assemble.ReasonNotApplicable {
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
		}}, nil)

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
		if records[0].Outcome != "empty" || records[0].Reason != assemble.ReasonNoMemories {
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
		if records[0].Outcome != "empty" || records[0].Reason != assemble.ReasonAllInvalid {
			t.Errorf("outcome/reason = (%q, %q), want (empty, all_invalid)", records[0].Outcome, records[0].Reason)
		}
	})
}

func TestTheProjectContextResourceRecordsAConflictWithheldGlobalRow(t *testing.T) {
	st, db := newPinStore(t)
	seedPinContext(t, db, 0,
		pinCtxRow{id: "p-conf01", project: "vproj", content: "project rule: the cache is redis", importance: 0.9},
		pinCtxRow{id: "g-conf01", project: memory.GlobalProjectID, content: "global rule: the cache is memcached", importance: 0.8},
	)
	ctx := context.Background()
	if err := st.CreateLink(ctx, "p-conf01", "g-conf01", "contradicts", 1, "manual"); err != nil {
		t.Fatalf("link: %v", err)
	}
	if _, err := ProjectResourceAt(ctx, st, "vproj", pinCtxNow); err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	records, err := st.RetrievalRecords(ctx, 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	var global *memory.RetrievalRecord
	for i := range records {
		if records[i].ProjectID == memory.GlobalProjectID {
			global = &records[i]
			break
		}
	}
	if global == nil {
		t.Fatalf("no record was attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if global.Outcome != string(assemble.OutcomeEmpty) || global.Reason != "contradiction_separated" {
		t.Errorf("Global record outcome/reason = (%q, %q), want (%q, %q): a conflict-withheld row was found, not an empty window",
			global.Outcome, global.Reason, assemble.OutcomeEmpty, "contradiction_separated")
	}
	if len(global.Verdicts) != 1 || global.Verdicts[0].ID != "g-conf01" ||
		global.Verdicts[0].Stage != "conflicts" || global.Verdicts[0].Reason != "contradiction_separated" || global.Verdicts[0].Kept {
		t.Errorf("Global verdicts = %+v, want g-conf01 dropped at conflicts/contradiction_separated", global.Verdicts)
	}
}

func TestProjectContextResourceCappedAllInvalidProjectOnlyStaysAllInvalid(t *testing.T) {
	st, db := newPinStore(t)
	n := memory.PassiveEligibleCountCap
	if _, err := db.Exec(`
		WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i < ?)
		INSERT INTO memories (id, project_id, category, content, source, importance, valid_until, expires_at, created_at, updated_at)
		SELECT 'pexp' || i, 'vproj', 'fact', 'expired', 'manual', 0.5, '2020-01-01 00:00:00', '2020-01-01 00:00:00', '2026-01-02 03:04:05', '2026-01-02 03:04:05' FROM seq`, n); err != nil {
		t.Fatalf("seed: %v", err)
	}
	ctx := context.Background()
	if _, err := ProjectResourceAt(ctx, st, "vproj", pinCtxNow); err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	records, err := st.RetrievalRecords(ctx, 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}
	project, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record for vproj: %+v", records)
	}
	if project.Outcome != string(assemble.OutcomeEmpty) || project.Reason != assemble.ReasonAllInvalid {
		t.Fatalf("project outcome/reason = (%q, %q), want (%q, %q)", project.Outcome, project.Reason, assemble.OutcomeEmpty, "all_invalid")
	}
}

func TestTheProjectContextResourceRecordsValidityExcludedGlobalRowAsAllInvalid(t *testing.T) {
	st, db := newPinStore(t)
	seedPinContext(t, db, 0, pinCtxRow{
		id: "g-exp01", project: memory.GlobalProjectID,
		content: "an expired global row", importance: 0.9, validUntil: "2026-01-15 00:00:00",
	})
	ctx := context.Background()
	if _, err := ProjectResourceAt(ctx, st, "vproj", pinCtxNow); err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	records, err := st.RetrievalRecords(ctx, 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}
	global, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record was attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if global.Outcome != string(assemble.OutcomeEmpty) || global.Reason != assemble.ReasonAllInvalid {
		t.Errorf("Global record outcome/reason = (%q, %q), want (%q, %q): the expired row was withheld at fetch",
			global.Outcome, global.Reason, assemble.OutcomeEmpty, assemble.ReasonAllInvalid)
	}
	if len(global.Verdicts) != 0 {
		t.Errorf("Global verdicts = %+v, want none: the fetch excluded the expired row before a decision", global.Verdicts)
	}
	project, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record was attributed to vproj: %+v", records)
	}
	if project.Outcome != string(assemble.OutcomeEmpty) || project.Reason != assemble.ReasonNoMemories {
		t.Errorf("project record outcome/reason = (%q, %q), want (%q, %q): that bucket held no rows",
			project.Outcome, project.Reason, assemble.OutcomeEmpty, assemble.ReasonNoMemories)
	}
}

func TestProjectContextBucketResultUsesAssemblerRemovalPrecedence(t *testing.T) {
	drop := func(stage, reason string) assemble.Decision {
		return assemble.Decision{ID: "row", ProjectID: "vproj", Stage: stage, Reason: reason}
	}
	cases := []struct {
		name      string
		decisions []assemble.Decision
		want      string
	}{
		{"validity before budget", []assemble.Decision{
			drop(assemble.StageValidity, "expired"), drop(assemble.StageBudget, assemble.ReasonSliceBudget),
		}, assemble.ReasonAllInvalid},
		{"budget before validity", []assemble.Decision{
			drop(assemble.StageBudget, assemble.ReasonSliceBudget), drop(assemble.StageValidity, "expired"),
		}, assemble.ReasonAllInvalid},
		{"more budget than validity", []assemble.Decision{
			drop(assemble.StageValidity, "expired"), drop(assemble.StageBudget, assemble.ReasonSliceBudget),
			drop(assemble.StageBudget, assemble.ReasonSliceBudget),
		}, assemble.ReasonAllOverBudget},
		{"conflicts", []assemble.Decision{drop("conflicts", "contradiction_separated")}, "contradiction_separated"},
		{"dedup", []assemble.Decision{drop("dedup", "near_duplicate")}, "all_dedup_dropped"},
		{"diversity", []assemble.Decision{drop("diversity", "diversity_deferred")}, "all_diversity_capped"},
		{"scope predicate", []assemble.Decision{drop("predicates", "scope_contradiction")}, "all_out_of_scope"},
		{"category predicate", []assemble.Decision{drop("predicates", "category_mismatch")}, "all_out_of_category"},
		{"retention predicate", []assemble.Decision{drop("predicates", "retention_mismatch")}, "all_out_of_retention"},
		{"host instructions", []assemble.Decision{drop("predicates", assemble.ReasonHostInstructions)}, assemble.ReasonHostInstructions},
		{"no non-kept decisions", nil, assemble.ReasonNoMemories},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := assemble.Result{
				Outcome: assemble.OutcomeEmpty,
				Reason:  assemble.ReasonNoMemories,
				Trace:   &assemble.Trace{Decisions: tc.decisions},
			}
			got := projectContextBucketResult(res, "vproj")
			if got.Outcome != assemble.OutcomeEmpty || got.Reason != tc.want {
				t.Errorf("outcome/reason = (%q, %q), want (%q, %q)",
					got.Outcome, got.Reason, assemble.OutcomeEmpty, tc.want)
			}
		})
	}
}

func TestTheProjectContextResourceRecordsBothOfItsReads(t *testing.T) {
	st, _ := projectRecordStore(t)
	srv, session := validityServerFor(t, st)
	projectID := saveValidityRow(t, session, projectContextSentinel, nil)
	globalID := saveGlobalValidityRow(t, session, "global "+projectContextSentinel, nil)

	text, err := srv.buildProjectContext(t.Context(), "vproj", "", searchResponseMaxBytes)
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	for _, id := range []string{projectID, globalID} {
		if !strings.Contains(text, id) {
			t.Fatalf("the block did not render the fixture's memory %s, so nothing below is about a rendered row:\n%s", id, text)
		}
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("the resource recorded %d rows, want 2 — one for the project slice and one for the Global slice, "+
			"each attributed to the bucket it read. Recorded: %+v", len(records), records)
	}
	byProject := map[string]memory.RetrievalRecord{}
	for _, rec := range records {
		byProject[rec.ProjectID] = rec
	}
	project, ok := byProject["vproj"]
	if !ok {
		t.Fatalf("no record was attributed to vproj: %+v", records)
	}
	if project.Source != "project_context" {
		t.Errorf("the project slice's source = %q, want project_context", project.Source)
	}
	if len(project.Verdicts) != 1 || project.Verdicts[0].ID != projectID || !project.Verdicts[0].Kept {
		t.Errorf("the project slice's verdicts = %+v, want only the project row %s kept", project.Verdicts, projectID)
	}

	globals, ok := byProject[memory.GlobalProjectID]
	if !ok {
		t.Fatalf("no record was attributed to %s: %+v", memory.GlobalProjectID, records)
	}
	if globals.Source != "project_context" {
		t.Errorf("the Global slice's source = %q, want project_context", globals.Source)
	}
	if len(globals.Verdicts) != 1 || globals.Verdicts[0].ID != globalID || !globals.Verdicts[0].Kept {
		t.Errorf("the Global slice's verdicts = %+v, want only the global row %s kept", globals.Verdicts, globalID)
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

// this file — the tool's union read, the resource's single two-slice read, and (since #581) the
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
	if len(records) != 2 {
		t.Errorf("the table holds %d row(s) after a refused record, want the control run's 2 (one per bucket) — a refused write must "+
			"leave nothing behind. Recorded: %+v", len(records), records)
	}
}

func TestNarrowProjectContextResultAllCutReportsAllOverBudget(t *testing.T) {
	res := assemble.Result{
		Items: []assemble.Item{
			{ID: "cut-a", ProjectID: "vproj"},
			{ID: "cut-b", ProjectID: memory.GlobalProjectID},
		},
		Outcome: assemble.OutcomeAnswerable,
		Reason:  assemble.ReasonNotApplicable,
		Trace: &assemble.Trace{Decisions: []assemble.Decision{{
			ID: "already-dropped", ProjectID: "vproj", Stage: assemble.StageValidity, Reason: "expired",
		}}},
	}
	got := narrowProjectContextResult(res, map[string]bool{"cut-a": true, "cut-b": true})
	if len(got.Items) != 0 {
		t.Errorf("items = %+v, want none after every row was cut", got.Items)
	}
	if got.Outcome != assemble.OutcomeEmpty || got.Reason != assemble.ReasonAllOverBudget {
		t.Errorf("outcome/reason = (%q, %q), want (%q, %q)",
			got.Outcome, got.Reason, assemble.OutcomeEmpty, assemble.ReasonAllOverBudget)
	}
	if got.Trace == nil {
		t.Fatal("trace = nil, want the existing decisions plus the response-fit drops")
	}
	if len(got.Trace.Decisions) != 3 {
		t.Fatalf("decisions = %+v, want the original decision plus one response-fit drop per cut row", got.Trace.Decisions)
	}
	if got.Trace.Decisions[0].ID != "already-dropped" {
		t.Errorf("first decision = %+v, want the original decision preserved", got.Trace.Decisions[0])
	}
	for i, id := range []string{"cut-a", "cut-b"} {
		d := got.Trace.Decisions[i+1]
		if d.ID != id || d.Stage != assemble.StageResponseFit || d.Reason != assemble.ReasonBudgetDropped {
			t.Errorf("decision %d = %+v, want %s dropped at %s/%s",
				i+1, d, id, assemble.StageResponseFit, assemble.ReasonBudgetDropped)
		}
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
		name    string
		records int
		render  func(t *testing.T, srv *Server, session *mcp.ClientSession) string
	}{
		{
			name: "project context tool", records: 2,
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
			name: "project context resource", records: 2,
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
		})
	}
}

func TestProjectContextAsOfPinnedCutRecordsActualCutRows(t *testing.T) {
	st, _ := projectRecordStore(t)
	_, session := validityServerFor(t, st)
	var ids []string
	// Pinned project rows rank first, so tail cutting leaves them rendered
	// while cutting unpinned project rows from the end of the block.
	for i := 0; i < 4; i++ {
		content := fmt.Sprintf("pinned %02d %s", i, strings.Repeat(fmt.Sprintf("p%02d ", i), 220))
		id := saveValidityRow(t, session, content, map[string]any{"importance": 0.95})
		pin := callTool(t, session, "ghost_memory_pin", map[string]any{"project_id": "vproj", "memory_id": id, "pinned": true})
		if pin.IsError {
			t.Fatalf("pin %s: %s", id, resultText(pin))
		}
		ids = append(ids, id)
	}
	for i := 0; i < 16; i++ {
		content := fmt.Sprintf("plain %02d %s", i, strings.Repeat(fmt.Sprintf("u%02d ", i), 220))
		ids = append(ids, saveValidityRow(t, session, content, map[string]any{"importance": 0.5}))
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
		t.Fatalf("fixture did not overflow the response cap: %d of %d rows rendered", len(rendered), len(ids))
	}
	sawRenderedPinnedProject := false
	sawCutUnpinnedProject := false
	for i, id := range ids {
		if i < 4 && rendered[id] {
			sawRenderedPinnedProject = true
		}
		if i >= 4 && !rendered[id] {
			sawCutUnpinnedProject = true
		}
	}
	if !sawRenderedPinnedProject || !sawCutUnpinnedProject {
		t.Fatalf("fixture not in tail-cut shape: renderedPinnedProject=%v cutUnpinnedProject=%v\n%s", sawRenderedPinnedProject, sawCutUnpinnedProject, out)
	}

	records, err := st.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("recorded %d rows, want 1", len(records))
	}
	verdicts := map[string]memory.RowVerdict{}
	for _, v := range records[0].Verdicts {
		verdicts[v.ID] = v
	}
	for _, id := range ids {
		v, ok := verdicts[id]
		if !ok {
			t.Fatalf("id %s missing verdict", id)
			continue
		}
		if rendered[id] && !v.Kept {
			t.Fatalf("rendered id %s recorded as cut: %+v\n%s", id, v, out)
		}
		if !rendered[id] && v.Kept {
			t.Fatalf("cut id %s recorded as kept: %+v\n%s", id, v, out)
		}
	}
}
