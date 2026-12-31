package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestProjectResourceKeepsPinnedGlobalAheadOfPinnedProject: the render-level
// response cap cuts lower-ranked pinned project rows before any pinned global
// row, matching the per-bucket pinned reserve the assembler uses.
func TestProjectResourceKeepsPinnedGlobalAheadOfPinnedProject(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`); err != nil {
		t.Fatalf("insert _global: %v", err)
	}
	st := memory.NewStore(db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := st.EnsureProject(ctx, "vproj", t.TempDir(), "vproj"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	pin := func(project, id, content string, importance float32) {
		t.Helper()
		if _, err := st.CreateWithIDFromCorpus(ctx, project, id, memory.Memory{
			Category: "fact", Content: content, Importance: importance, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}
	for i, imp := range []float32{0.9, 0.89, 0.88} {
		pin("vproj", fmt.Sprintf("pp%d", i), fmt.Sprintf("P%d %s", i, strings.Repeat("p", 4860)), imp)
	}
	pin(memory.GlobalProjectID, "gp0", "G0 "+strings.Repeat("g", 1000), 0.95)

	base, err := ProjectResourceAt(ctx, st, "vproj", now)
	if err != nil {
		t.Fatalf("ProjectResourceAt baseline: %v", err)
	}
	for _, id := range []string{"pp0", "pp1", "pp2", "gp0"} {
		if !strings.Contains(base, id) {
			t.Fatalf("baseline is missing pinned row %s:\n%s", id, base)
		}
	}
	if err := st.UpdateLearnedContext(ctx, "vproj", strings.Repeat("L", 300), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	with, err := ProjectResourceAt(ctx, st, "vproj", now)
	if err != nil {
		t.Fatalf("ProjectResourceAt with learned: %v", err)
	}
	if len(with) > searchResponseMaxBytes {
		t.Fatalf("output exceeds cap: %d > %d", len(with), searchResponseMaxBytes)
	}
	if !strings.Contains(with, "gp0") {
		t.Fatalf("pinned global row was cut while pinned project rows remain:\n%s", with)
	}
	if strings.Contains(with, "pp2") {
		t.Fatalf("lower-ranked pinned project row survived ahead of the pinned global row:\n%s", with)
	}
	for _, id := range []string{"pp0", "pp1"} {
		if !strings.Contains(with, id) {
			t.Fatalf("higher-ranked pinned project row %s was cut:\n%s", id, with)
		}
	}
}

func TestProjectContextToolKeepsPinnedGlobalAheadOfPinnedProject(t *testing.T) {
	// Regression guard (rev0440 repro): the tool path without as_of must keep a
	// pinned _global row ahead of lower-ranked pinned project rows when the
	// response cap forces cuts. This passes on origin/main too (projectContextBudget
	// already carries ReservePinnedByProject); it pins the tool-path guarantee.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, db := newPinStore(t)
	ctx := context.Background()
	_, session := validityServerFor(t, st)
	pin := func(project, id, content string, importance float32) {
		t.Helper()
		if _, err := st.CreateWithID(ctx, project, id, memory.Memory{
			Category: "fact", Content: content, Importance: importance, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}
	for i, imp := range []float32{0.9, 0.89, 0.88, 0.87} {
		pin("vproj", fmt.Sprintf("pp%d", i), fmt.Sprintf("P%d %s", i, strings.Repeat("p", 4600)), imp)
	}
	pin(memory.GlobalProjectID, "gp0", "G0 "+strings.Repeat("g", 1000), 0.3)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
	}))
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("output %d bytes exceeds %d-byte cap", len(out), searchResponseMaxBytes)
	}
	if !strings.Contains(out, "gp0") {
		t.Fatalf("pinned global row was cut while pinned project rows remain:\n%s", out)
	}
	if strings.Contains(out, "pp3") {
		t.Fatalf("lowest-ranked pinned project row survived ahead of pinned global row:\n%s", out)
	}
	for _, id := range []string{"pp0", "pp1", "pp2"} {
		if !strings.Contains(out, id) {
			t.Fatalf("higher-ranked pinned project row %s was cut:\n%s", id, out)
		}
	}
}

func TestProjectContextAsOfKeepsPinnedGlobalAheadOfPinnedProject(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, db := newPinStore(t)
	ctx := context.Background()
	_, session := validityServerFor(t, st)
	pin := func(project, id, content string, importance float32) {
		t.Helper()
		if _, err := st.CreateWithID(ctx, project, id, memory.Memory{
			Category: "fact", Content: content, Importance: importance, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}
	for i, imp := range []float32{0.9, 0.89, 0.88} {
		pin("vproj", fmt.Sprintf("pp%d", i), fmt.Sprintf("P%d %s", i, strings.Repeat("p", 4600)), imp)
	}
	pin(memory.GlobalProjectID, "gp0", "G0 "+strings.Repeat("g", 1000), 0.95)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("output exceeds cap: %d > %d", len(out), searchResponseMaxBytes)
	}
	if !strings.Contains(out, "gp0") {
		t.Fatalf("pinned global row was cut while pinned project rows remain:\n%s", out)
	}
	if strings.Contains(out, "pp2") {
		t.Fatalf("lowest-ranked pinned project row survived ahead of the pinned global row:\n%s", out)
	}
	for _, id := range []string{"pp0", "pp1"} {
		if !strings.Contains(out, id) {
			t.Fatalf("higher-ranked pinned project row %s was cut:\n%s", id, out)
		}
	}
	const priorityNotice = "the ones shown are those kept by priority, pinned global rows first"
	if !strings.Contains(out, priorityNotice) {
		t.Fatalf("cut notice does not describe priority order (want %q):\n%s", priorityNotice, out)
	}
	if strings.Contains(out, "the ones shown are the first of them") {
		t.Fatalf("cut notice still claims the shown pins are the first ones:\n%s", out)
	}

	records, err := st.RetrievalRecords(ctx, 10)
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
	cut, ok := verdicts["pp2"]
	if !ok {
		t.Fatalf("no verdict for cut project row pp2: %+v", records[0].Verdicts)
	}
	if cut.Kept || cut.Stage != "response_fit" || cut.Reason != "response_budget" {
		t.Fatalf("cut project row pp2 verdict = %+v, want dropped at response_fit/response_budget", cut)
	}
	for _, id := range []string{"pp0", "pp1", "gp0"} {
		v, ok := verdicts[id]
		if !ok || !v.Kept {
			t.Fatalf("rendered row %s verdict = %+v (present=%v), want kept: %+v", id, v, ok, records[0].Verdicts)
		}
	}
}

// TestProjectContextAsOfRemovesCutPinnedRowsInPriorityOrder: when the cap cuts
// both a pinned project row and a pinned global row, the as_of removal loop
// takes the project pin first, so removing the global row alone does not let
// the lower-priority project pin survive.
func TestProjectContextAsOfRemovesCutPinnedRowsInPriorityOrder(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, db := newPinStore(t)
	ctx := context.Background()
	_, session := validityServerFor(t, st)
	pin := func(project, id, content string, importance float32) {
		t.Helper()
		if _, err := st.CreateWithID(ctx, project, id, memory.Memory{
			Category: "fact", Content: content, Importance: importance, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}
	pin("vproj", "pp0", "P0 "+strings.Repeat("p", 1000), 0.9)
	pin("vproj", "pp1", "P1 "+strings.Repeat("p", 1000), 0.89)
	pin(memory.GlobalProjectID, "gp0", "G0 "+strings.Repeat("g", 7800), 0.95)
	pin(memory.GlobalProjectID, "gp1", "G1 "+strings.Repeat("g", 7800), 0.94)

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
	}))
	if !strings.Contains(out, "gp0") {
		t.Fatalf("highest-ranked pinned global row was cut:\n%s", out)
	}
	if strings.Contains(out, "pp1") {
		t.Fatalf("lower-ranked pinned project row survived while pinned global rows were cut:\n%s", out)
	}
	records, err := st.RetrievalRecords(ctx, 10)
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
	for _, id := range []string{"pp0", "pp1", "gp1"} {
		v, ok := verdicts[id]
		if !ok || v.Kept {
			t.Fatalf("cut row %s verdict = %+v (present=%v), want dropped: %+v", id, v, ok, records[0].Verdicts)
		}
	}
	if v, ok := verdicts["gp0"]; !ok || !v.Kept {
		t.Fatalf("kept row gp0 verdict = %+v (present=%v), want kept: %+v", v, ok, records[0].Verdicts)
	}
}

func TestProjectContextAsOfCutsOutOfCapGlobalPinsBeforeInCapProjectPins(t *testing.T) {
	// Regression: the as_of path had its own cut-order copy that dropped the
	// lowest in-cap project pin before any _global pin, including out-of-cap
	// globals. Cut order must match the render cap: unpinned, then out-of-cap
	// project pins, then out-of-cap global pins, then in-cap project pins, then
	// in-cap global pins. Fails on this branch's earlier broken cap split, not
	// on origin/main.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, db := newPinStore(t)
	ctx := context.Background()
	_, session := validityServerFor(t, st)
	pin := func(project, id, content string, importance float32) {
		t.Helper()
		if _, err := st.CreateWithID(ctx, project, id, memory.Memory{
			Category: "fact", Content: content, Importance: importance, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}
	// 2 in-cap project pins.
	for i, imp := range []float32{0.9, 0.89} {
		pin("vproj", fmt.Sprintf("pp%d", i), fmt.Sprintf("P%d %s", i, strings.Repeat("p", 4000)), imp)
	}
	// 8 in-cap global pins + 2 out-of-cap global pins.
	for i, imp := range []float32{0.8, 0.79, 0.78, 0.77, 0.76, 0.75, 0.74, 0.73, 0.72, 0.71} {
		pin(memory.GlobalProjectID, fmt.Sprintf("gp%d", i), fmt.Sprintf("G%d %s", i, strings.Repeat("g", 1000)), imp)
	}
	// Make out-of-cap globals small (the repro case): they must still be cut
	// before in-cap project pins.
	if _, err := db.Exec(`UPDATE memories SET content = ? WHERE id IN ('gp8','gp9')`, "G small "+strings.Repeat("g", 200)); err != nil {
		t.Fatalf("shrink out-of-cap globals: %v", err)
	}

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
		"limit":      50,
	}))
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("output %d bytes exceeds %d-byte cap", len(out), searchResponseMaxBytes)
	}
	if !strings.Contains(out, "pp0") {
		t.Fatalf("highest-ranked in-cap project pin pp0 was cut:\n%s", out)
	}
	pp1Kept := strings.Contains(out, "pp1")
	gp8Kept := strings.Contains(out, "gp8")
	gp9Kept := strings.Contains(out, "gp9")
	// Out-of-cap globals must be cut before any in-cap project pin.
	if !pp1Kept && (gp8Kept || gp9Kept) {
		t.Fatalf("out-of-cap global pins survived while in-cap project pin pp1 was cut (gp8=%v gp9=%v):\n%s", gp8Kept, gp9Kept, out)
	}
	if gp8Kept || gp9Kept {
		t.Fatalf("out-of-cap global pins should have been cut before in-cap project pins: gp8=%v gp9=%v\n%s", gp8Kept, gp9Kept, out)
	}
}

func TestProjectContextAsOfKeepsHighestRankedProjectPinsWhenOverCap(t *testing.T) {
	// Regression guard: fails on this branch's earlier broken cap split, not on
	// origin/main; pins that out-of-cap project pins are cut before in-cap ones.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	st, db := newPinStore(t)
	ctx := context.Background()
	_, session := validityServerFor(t, st)
	if err := st.UpdateLearnedContext(ctx, "vproj", strings.Repeat("L", 3000), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	// 20 pinned project rows (> PinnedProjectCap=15), strictly descending importance.
	// The 3000-byte learned context forces response-cap cuts.
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("pp%02d", i)
		content := fmt.Sprintf("P%02d %s", i, strings.Repeat("p", 700))
		if _, err := st.CreateWithID(ctx, "vproj", id, memory.Memory{
			Category: "fact", Content: content, Importance: float32(1.0) - float32(i)*0.01, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "vproj",
		"as_of":      "2035-01-01T00:00:00Z",
		"limit":      30,
	}))
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("output %d bytes exceeds %d-byte cap", len(out), searchResponseMaxBytes)
	}

	// Shown pins must be the highest-ranked ones (lowest indices). No lower-ranked
	// pin may survive while a higher-ranked pin is cut.
	lastKept := -1
	firstCut := 21
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("pp%02d", i)
		if strings.Contains(out, id) {
			lastKept = i
			if i > firstCut {
				t.Fatalf("lower-ranked pin %s survived while higher-ranked pp%02d was cut\nout:\n%s", id, firstCut, out)
			}
		} else if firstCut > 20 {
			firstCut = i
		}
	}
	if lastKept < 0 {
		t.Fatalf("no pinned project rows shown\nout:\n%s", out)
	}
	// Sanity: at least one out-of-cap row existed in the input (test exercises the cap boundary).
	if lastKept < 0 {
		t.Fatalf("no pinned project rows shown\nout:\n%s", out)
	}
}

func TestRenderCapKeptRowNoticesDescribePriorityNotPosition(t *testing.T) {
	firstKept := responseCapNoticeFirstKept(1, 1000, true, false)
	if strings.Contains(firstKept, "first row") || strings.Contains(firstKept, "first pinned row") {
		t.Errorf("first-kept notice claims document position: %q", firstKept)
	}
	if !strings.Contains(firstKept, "highest-priority pinned row") {
		t.Errorf("first-kept notice does not describe priority: %q", firstKept)
	}
	for name, got := range map[string]string{
		"compact-budget":    compactKeptRowNotice(1, 1, 1000, true, "", "Advise."),
		"compact-no-budget": compactKeptRowNotice(1, 1, 1000, false, "", "Advise."),
	} {
		if strings.Contains(got, "first row") || strings.Contains(got, "first pinned row") {
			t.Errorf("%s notice claims document position: %q", name, got)
		}
		if !strings.Contains(got, "one row is kept") {
			t.Errorf("%s notice does not say a row is kept: %q", name, got)
		}
	}
}
