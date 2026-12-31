package mcpserver

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

func bulkyContent(i int, noun string) string {
	return fmt.Sprintf("entry %02d %s%s", i, noun, strings.Repeat(fmt.Sprintf("tok%02d ", i), 1100))
}

var dumpedCut = regexp.MustCompile(`\((\d+) rows? (?:was|were) cut from (?:the end of )?this answer`)

func cutCount(t *testing.T, out string) int {
	t.Helper()
	m := dumpedCut.FindStringSubmatch(out)
	if m == nil {
		return -1
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("cut count %q is not a number: %v", m[1], err)
	}
	return n
}

func assertWithinBudget(t *testing.T, out string) {
	t.Helper()
	if len(out) > searchResponseMaxBytes {
		t.Errorf("answer is %d bytes, over the %d-byte cap", len(out), searchResponseMaxBytes)
	}
}

func TestCapRowsToResponseBudget(t *testing.T) {
	rows := []string{"- [fact] `a` first row\n", "- [fact] `b` second row\n"}
	want := strings.Join(rows, "")
	for _, budget := range []int{len(want), len(want) + 1000} {
		if got, cut := capRowsToResponseBudget("", rows, budget, "Advise."); got != want || cut != 0 {
			t.Fatalf("budget %d: cut=%d bytes=%d", budget, cut, len(got))
		}
	}
	big := []string{"- [fact] `a` first row " + strings.Repeat("A", 1000) + "\n", "- [fact] `b` second row " + strings.Repeat("B", 1000) + "\n"}
	full := strings.Join(big, "")
	got, cut := capRowsToResponseBudget("", big, len(full)-1, "Advise.")
	if cut != 1 || !strings.HasPrefix(got, big[0]) || strings.Contains(got, "second row") || len(got) > len(full)-1 {
		t.Fatalf("cut=%d len=%d", cut, len(got))
	}
	framing := strings.Repeat("F", 200)
	rows2 := []string{"row one\n", "row two\n"}
	if got, cut := capRowsToResponseBudget(framing, rows2, 10, "Advise."); got != framing+strings.Join(rows2, "") || cut != 0 {
		t.Fatalf("framing excess: cut=%d", cut)
	}
}

func TestCapResponsePartsNeverDropsEveryRow(t *testing.T) {
	row := "### big\n" + strings.Repeat("D", 16000) + "\n\n"
	got, cut := capResponseParts([]responsePart{{text: "## Decisions\n\n"}, {text: row, cuttable: true}}, 500, "Advise.")
	if cut != 0 || !strings.Contains(got, row) {
		t.Fatalf("cut=%d hasRow=%v", cut, strings.Contains(got, row))
	}
}

func TestReadToolsStayWithinBudget(t *testing.T) {
	_, session := newCapSession(t)
	for i := 0; i < 8; i++ {
		callTool(t, session, "ghost_memory_save", map[string]any{"project_id": "test-project", "content": bulkyContent(i, "memory"), "category": "fact"})
	}
	for _, args := range []map[string]any{
		{"project_id": "test-project"},
		{"project_id": "test-project", "query": "entry"},
	} {
		name := "ghost_memories_list"
		if _, ok := args["query"]; ok {
			name = "ghost_memory_search"
		}
		assertWithinBudget(t, resultText(callTool(t, session, name, args)))
	}
	assertWithinBudget(t, resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project"})))
	for i := 0; i < 5; i++ {
		callTool(t, session, "ghost_task_create", map[string]any{"project_id": "test-project", "title": "task " + strings.Repeat("t", 200) + fmt.Sprint(i), "description": strings.Repeat("d", 2000)})
	}
	assertWithinBudget(t, resultText(callTool(t, session, "ghost_task_list", map[string]any{"project_id": "test-project"})))
	for i := 0; i < 5; i++ {
		callTool(t, session, "ghost_decision_record", map[string]any{"project_id": "test-project", "title": "decision " + fmt.Sprint(i), "decision": strings.Repeat("D", 2000), "rationale": strings.Repeat("R", 2000)})
	}
	assertWithinBudget(t, resultText(callTool(t, session, "ghost_decisions_list", map[string]any{"project_id": "test-project"})))
}

func TestOversizedRowsAreKeptAndNoMatchAbstains(t *testing.T) {
	_, session := newCapSession(t)
	res := callTool(t, session, "ghost_decision_record", map[string]any{"project_id": "test-project", "title": "big", "decision": strings.Repeat("D", 8000), "rationale": strings.Repeat("R", 8000)})
	if res.IsError {
		t.Fatalf("record: %s", resultText(res))
	}
	out := resultText(callTool(t, session, "ghost_decisions_list", map[string]any{"project_id": "test-project"}))
	if !strings.Contains(out, "big") || strings.Contains(out, "No decisions recorded yet.") {
		t.Fatalf("oversized decision missing: %q", out[:min(200, len(out))])
	}
	_, session = newCapSession(t)
	huge := "entry huge " + strings.Repeat("payload ", 3500)
	if res := callTool(t, session, "ghost_memory_save", map[string]any{"project_id": "test-project", "content": huge, "category": "fact"}); res.IsError {
		t.Fatalf("save: %s", resultText(res))
	}
	out = resultText(callTool(t, session, "ghost_memory_search", map[string]any{"project_id": "test-project", "query": "entry"}))
	if !strings.Contains(out, "entry huge") {
		t.Fatalf("oversized memory missing: %q", out[:min(200, len(out))])
	}
	_, session = newCapSession(t)
	callTool(t, session, "ghost_memory_save", map[string]any{"project_id": "test-project", "content": "an unrelated memory about giraffes", "category": "fact"})
	out = resultText(callTool(t, session, "ghost_memory_search", map[string]any{"project_id": "test-project", "query": "zebra"}))
	if !strings.Contains(out, "[ghost:outcome=empty") || strings.Contains(out, "shown in full") {
		t.Fatalf("unexpected abstention: %q", out)
	}
}

// TestMemorySearchKeepsAMemoryLargerThanTheBudget is #1483's tool-level
// regression. A memory saved whole at the store's content cap whose line breaks
// fold to the 3-byte `⏎` renders past the 16,000-byte search budget, and search
// used to drop it and abstain with all_over_budget, `limit: 1` included, while
// ghost_memories_list returned the same row whole. Search now keeps its first
// row the same way, with a notice, on a current and on an as_of read.
func TestMemorySearchKeepsAMemoryLargerThanTheBudget(t *testing.T) {
	srv, session := newCapSession(t)
	content := "zebra" + strings.Repeat("\nx", 3997)
	if len(content) != 7999 {
		t.Fatalf("fixture is %d bytes, want 7999", len(content))
	}
	if _, stored := saveAndFetchContent(t, srv, session, content); stored != content {
		t.Fatalf("precondition: the content was not stored whole (%d of %d bytes)", len(stored), len(content))
	}

	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"no limit", map[string]any{}},
		{"limit 1", map[string]any{"limit": 1}},
		{"as_of", map[string]any{"as_of": "2035-01-01T00:00:00Z"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"project_id": "test-project", "query": "zebra"}
			maps.Copy(args, tc.args)
			res := callTool(t, session, "ghost_memory_search", args)
			if res.IsError {
				t.Fatalf("search failed: %s", resultText(res))
			}
			out := resultText(res)
			if len(out) <= searchResponseMaxBytes {
				t.Fatalf("the answer is %d bytes, inside the budget: the fixture never put the row over it", len(out))
			}
			if !strings.Contains(out, assemble.Data(content)) {
				t.Errorf("the memory is not in the answer whole:\n%s", tail(out, 400))
			}
			if strings.Contains(out, "outcome=empty") || strings.Contains(out, "all_over_budget") {
				t.Errorf("the answer abstains over a row it could return:\n%s", tail(out, 400))
			}
			if !strings.Contains(out, "The first row alone is larger than the 16000-byte response budget, so it is shown in full") {
				t.Errorf("the notice does not say the oversized row was kept whole:\n%s", tail(out, 400))
			}
		})
	}
}

func TestProjectContextLearnedContextStaysInsideTheResponseBudget(t *testing.T) {
	srv, session := newCapSession(t)
	const n = 5
	for i := range n {
		saveMemory(t, session, fmt.Sprintf("small durable fact number %d", i))
	}
	// 26 bytes repeating 800 times is 20800 bytes: over the whole 16000-byte
	// budget by itself, before any memory row is counted.
	learned := strings.Repeat("learned summary sentence. ", 800)
	if len(learned) != 20800 {
		t.Fatalf("fixture learned context is %d bytes, want 20800", len(learned))
	}
	if err := srv.store.UpdateLearnedContext(context.Background(), "abc123", learned, ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}

	res := callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"limit":      100,
	})
	if res.IsError {
		t.Fatalf("project_context failed: %s", resultText(res))
	}
	out := resultText(res)

	assertWithinBudget(t, out)
	if cut := cutCount(t, out); cut < 1 {
		t.Errorf("no cut notice was reported, so the oversized learned summary was returned whole: bytes=%d",
			len(out))
	}
	if strings.Contains(out, "learned summary sentence.") {
		t.Errorf("the learned paragraph survived the cut it should have been: bytes=%d", len(out))
	}
	if strings.Contains(out, "## Learned Context") {
		t.Errorf("the heading survived its cut section: %s", tail(out, 400))
	}
	if !strings.Contains(out, projectLearnedCutNote) {
		t.Errorf("the notice does not name the cut learned summary: %s", tail(out, 400))
	}
	if kept := countItemLines(out); kept != n {
		t.Errorf("%d memory rows kept, want %d: cutting the learned summary must not cost a memory row: %s",
			kept, n, tail(out, 400))
	}

	// Parity: the resource renders the same store inside the same budget.
	resource, err := srv.buildProjectContext(context.Background(), "abc123", "", searchResponseMaxBytes)
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	if len(resource) > searchResponseMaxBytes {
		t.Errorf("the resource answer is %d bytes, over the %d-byte cap", len(resource), searchResponseMaxBytes)
	}
}

func TestProjectContextLearnedContextUnderMemoryOverflow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		learned  string
		wantKept bool
	}{
		{name: "a short summary stays as framing", learned: "SHORTLEARNED summary.", wantKept: true},
		{name: "a large summary under the budget is cut", learned: strings.Repeat("large learned summary. ", 260)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, session := newCapSession(t)
			const n = 40
			for i := range n {
				saveMemory(t, session, fmt.Sprintf("durable fact number %d %s", i,
					strings.Repeat(fmt.Sprintf("detail%d ", i), 100)))
			}
			if err := srv.store.UpdateLearnedContext(context.Background(), "abc123", tc.learned, ""); err != nil {
				t.Fatalf("UpdateLearnedContext: %v", err)
			}

			res := callTool(t, session, "ghost_project_context", map[string]any{
				"project_id": "test-project",
				"limit":      100,
			})
			if res.IsError {
				t.Fatalf("project_context failed: %s", resultText(res))
			}
			out := resultText(res)

			assertWithinBudget(t, out)
			if kept := countItemLines(out); kept == 0 || kept >= n {
				t.Fatalf("%d of %d memory rows kept, want the rows to overflow", kept, n)
			}
			if got := strings.Contains(out, tc.learned); got != tc.wantKept {
				t.Errorf("learned summary kept=%v, want %v: %s", got, tc.wantKept, tail(out, 400))
			}
			if got := strings.Contains(out, "## Learned Context"); got != tc.wantKept {
				t.Errorf("learned heading kept=%v, want %v: %s", got, tc.wantKept, tail(out, 400))
			}
			if got := strings.Contains(out, projectLearnedCutNote); got == tc.wantKept {
				t.Errorf("cut note present=%v with summary kept=%v: %s", got, tc.wantKept, tail(out, 400))
			}
			if tc.wantKept {
				return
			}

			// A summary under the budget comes back once fewer rows leave room
			// for it, so the cut note must not say that no argument shows it.
			res = callTool(t, session, "ghost_project_context", map[string]any{
				"project_id": "test-project",
				"limit":      1,
			})
			if res.IsError {
				t.Fatalf("project_context failed: %s", resultText(res))
			}
			lower := resultText(res)
			assertWithinBudget(t, lower)
			if !strings.Contains(lower, tc.learned) {
				t.Errorf("a lower limit did not return the learned summary: %s", tail(lower, 400))
			}
			if strings.Contains(out, "no listing argument") {
				t.Errorf("the cut note denies what a lower limit just did: %s", tail(out, 400))
			}
		})
	}
}

func TestCapResponsePartsCountsTheCutNote(t *testing.T) {
	rows := []responsePart{
		{text: strings.Repeat("a", 1000), cuttable: true},
		{text: strings.Repeat("b", 1000), cuttable: true},
		{text: strings.Repeat("c", 1000), cuttable: true, cutNote: strings.Repeat("n", 80)},
	}
	plain, cut := capResponseParts(rows[:2:2], 4000, "Advise.")
	if cut != 0 || len(plain) != 2000 {
		t.Fatalf("fitting parts changed: cut=%d bytes=%d", cut, len(plain))
	}
	// Room for two rows and the count notice, but not for the note as well.
	budget := 2000 + len(responseCapNotice(1, 2999, "Advise.")) + 10
	out, cut := capResponseParts(rows, budget, "Advise.")
	if len(out) > budget {
		t.Errorf("answer is %d bytes, over the %d-byte budget", len(out), budget)
	}
	if cut != 2 || !strings.Contains(out, rows[2].cutNote) {
		t.Errorf("cut=%d, want 2 with the note: %s", cut, out)
	}
}

// The first-row-kept notice is a second path out of capResponseParts, and it
// carries the cut note too.
func TestCapResponsePartsKeepsTheCutNoteBesideTheFirstKeptRow(t *testing.T) {
	rows := []responsePart{
		{text: strings.Repeat("a", 2000), cuttable: true},
		{text: strings.Repeat("b", 1000), cuttable: true, cutNote: "(the named part was cut)\n"},
	}
	out, cut := capResponseParts(rows, 1500, "Advise.")
	if cut != 1 || !strings.HasPrefix(out, rows[0].text) || strings.Contains(out, rows[1].text) {
		t.Fatalf("cut=%d, want the first row kept and the last cut: %s", cut, tail(out, 400))
	}
	if !strings.Contains(out, rows[1].cutNote) {
		t.Errorf("the cut note is missing: %s", tail(out, 400))
	}
}

func TestProjectContextOversizedLearnedOnlyStaysInsideBudget(t *testing.T) {
	srv, session := newCapSession(t)
	learned := strings.Repeat("learned summary sentence. ", 800)
	if len(learned) != 20800 {
		t.Fatalf("fixture learned context is %d bytes, want 20800", len(learned))
	}
	if err := srv.store.UpdateLearnedContext(context.Background(), "abc123", learned, ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}

	res := callTool(t, session, "ghost_project_context", map[string]any{
		"project_id": "test-project",
		"limit":      100,
	})
	if res.IsError {
		t.Fatalf("project_context failed: %s", resultText(res))
	}
	out := resultText(res)

	assertWithinBudget(t, out)
	if cut := cutCount(t, out); cut < 1 {
		t.Errorf("no cut notice was reported, so the oversized learned summary was returned whole: bytes=%d", len(out))
	}
	if strings.Contains(out, "learned summary sentence.") {
		t.Errorf("the learned paragraph survived the cut it should have been: bytes=%d", len(out))
	}
	if strings.Contains(out, "## Learned Context") {
		t.Errorf("the heading survived its cut section: %s", tail(out, 400))
	}
	if !strings.Contains(out, projectLearnedCutNote) {
		t.Errorf("the notice does not name the cut learned summary: %s", tail(out, 400))
	}
	for _, advice := range []string{"lower `limit`", "browse the rest"} {
		if strings.Contains(out, advice) {
			t.Errorf("nothing but the summary was cut, yet the notice says %q: %s", advice, tail(out, 400))
		}
	}
}

func TestCapResponsePartsTrackedCutsOutOfCapPinsBeforeInCap(t *testing.T) {
	// Regression guard: fails on this branch's earlier broken cap split (447514d68
	// pre-fix shape), not on origin/main. Out-of-cap pins must be cut before
	// in-cap pins.
	// 20 pinned project rows: indices 0-14 in-cap (PinnedProjectCap=15), 15-19 out-of-cap.
	{
		parts := make([]responsePart, 0, 20)
		for i := 0; i < 20; i++ {
			parts = append(parts, responsePart{
				text:     fmt.Sprintf("[pp%02d %s]\n", i, strings.Repeat("x", 180)),
				cuttable: true, pinned: true, global: false,
			})
		}
		budget := 2200
		out, cut, cutSet, _ := capResponsePartsTrackedWithNotice(parts, budget, "Advise.", 0, 0, 0)
		if len(out) > budget {
			t.Fatalf("output %d bytes exceeds budget %d", len(out), budget)
		}
		if cut == 0 {
			t.Fatalf("expected cuts, got 0")
		}
		for i := 0; i < 20; i++ {
			id := fmt.Sprintf("pp%02d", i)
			kept := strings.Contains(out, id)
			wasCut := i < len(cutSet) && cutSet[i]
			if kept == wasCut {
				t.Fatalf("row %s: kept=%v cutSet=%v (inconsistent)", id, kept, wasCut)
			}
		}
		for j := memory.PinnedProjectCap; j < 20; j++ {
			outCap := fmt.Sprintf("pp%02d", j)
			if !strings.Contains(out, outCap) {
				continue
			}
			for i := 0; i < memory.PinnedProjectCap; i++ {
				inCap := fmt.Sprintf("pp%02d", i)
				if !strings.Contains(out, inCap) {
					t.Fatalf("out-of-cap project pin %s survived while in-cap %s was cut\nout:\n%s", outCap, inCap, out)
				}
			}
		}
	}

	// 3 in-cap project pins + 10 global pins (8 in-cap, 2 out-of-cap).
	// Out-of-cap globals (gp08,gp09) must be cut before in-cap project pins.
	{
		parts := make([]responsePart, 0, 13)
		for i := 0; i < 3; i++ {
			parts = append(parts, responsePart{text: fmt.Sprintf("[pp%02d %s]\n", i, strings.Repeat("p", 480)), cuttable: true, pinned: true, global: false})
		}
		for i := 0; i < 10; i++ {
			parts = append(parts, responsePart{text: fmt.Sprintf("[gp%02d %s]\n", i, strings.Repeat("g", 480)), cuttable: true, pinned: true, global: true})
		}
		budget := 5500
		out, _, cutSet, _ := capResponsePartsTrackedWithNotice(parts, budget, "Advise.", 0, 0, 0)
		if len(out) > budget {
			t.Fatalf("output %d bytes exceeds budget %d", len(out), budget)
		}
		for i, p := range parts {
			id := strings.TrimSpace(strings.SplitN(strings.TrimPrefix(p.text, "["), " ", 2)[0])
			t.Logf("part[%d] id=%s cut=%v global=%v pinned=%v", i, id, i < len(cutSet) && cutSet[i], p.global, p.pinned)
		}
		for j := memory.PinnedGlobalCap; j < 10; j++ {
			gid := fmt.Sprintf("gp%02d", j)
			if !strings.Contains(out, gid) {
				continue
			}
			for i := 0; i < 3; i++ {
				id := fmt.Sprintf("pp%02d", i)
				if !strings.Contains(out, id) {
					t.Fatalf("out-of-cap global %s survived while in-cap project pin %s was cut\nout:\n%s", gid, id, out)
				}
			}
		}
		// At least one in-cap project pin must survive (budget allows it) and no
		// out-of-cap global may survive while an in-cap project pin was cut.
		keptProject := 0
		for i := 0; i < 3; i++ {
			if strings.Contains(out, fmt.Sprintf("pp%02d", i)) {
				keptProject++
			}
		}
		if keptProject == 0 {
			t.Fatalf("all in-cap project pins were cut\nout:\n%s", out)
		}
	}
}

func TestCapResponsePartsAdvisesByWhatWasCut(t *testing.T) {
	const budget = 1000
	const advice, note, lower = "Browse the rest.", "(The summary was cut.)\n", "A lower limit can help."
	row := func(n int) responsePart { return responsePart{text: strings.Repeat("r", n), cuttable: true} }
	summary := func(n, floor int) responsePart {
		return responsePart{text: strings.Repeat("s", n), cuttable: true, dropSole: true, cutNote: note, limitAdvice: lower, lowerFloor: floor}
	}
	for _, tc := range []struct {
		name               string
		parts              []responsePart
		wantCut            int
		wantAdvice, wantLo bool
	}{
		{name: "summary alone", parts: []responsePart{summary(2000, 0)}, wantCut: 1},
		{name: "summary cut, rows kept", parts: []responsePart{row(300), row(300), summary(600, 300)}, wantCut: 1, wantLo: true},
		{name: "summary too large for any limit", parts: []responsePart{row(100), summary(2000, 100)}, wantCut: 1},
		{name: "summary fits only without any row", parts: []responsePart{row(100), summary(950, 100)}, wantCut: 1},
		{name: "rows cut too", parts: []responsePart{row(500), row(500), summary(600, 500)}, wantCut: 2, wantAdvice: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, cut := capResponseParts(tc.parts, budget, advice)
			if cut != tc.wantCut {
				t.Fatalf("cut=%d, want %d: %q", cut, tc.wantCut, tail(out, 400))
			}
			if got := strings.Contains(out, advice); got != tc.wantAdvice {
				t.Errorf("row advice present=%v, want %v: %q", got, tc.wantAdvice, tail(out, 400))
			}
			if got := strings.Contains(out, lower); got != tc.wantLo {
				t.Errorf("limit advice present=%v, want %v: %q", got, tc.wantLo, tail(out, 400))
			}
			if !strings.Contains(out, note) || strings.Contains(out, " )") {
				t.Errorf("malformed notice: %q", tail(out, 400))
			}
		})
	}
}

func TestProjectContextCutSummaryOffersALowerLimitWhenRowsAreKept(t *testing.T) {
	srv, session := newCapSession(t)
	ctx := context.Background()
	for i := range 13 {
		if _, err := srv.store.Create(ctx, "abc123", memory.Memory{
			Category: "fact", Content: fmt.Sprintf("row %d %s", i, strings.Repeat("x", 900)), Source: "mcp", Importance: 0.5,
		}); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	if err := srv.store.UpdateLearnedContext(ctx, "abc123", strings.Repeat("s", 5060), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project", "limit": 100}))

	assertWithinBudget(t, out)
	if cut := cutCount(t, out); cut != 1 {
		t.Fatalf("cut=%d, want only the summary: %s", cut, tail(out, 600))
	}
	if !strings.Contains(out, projectLearnedLimitAdvice) {
		t.Errorf("a lower limit is not offered: %s", tail(out, 600))
	}
	if strings.Contains(out, projectContextCutAdvice) {
		t.Errorf("the notice offers to browse rows when none was cut: %s", tail(out, 600))
	}
}

func TestProjectContextCutSummaryOffersALowerLimitWhenAllRowsArePinned(t *testing.T) {
	srv, session := newCapSession(t)
	ctx := context.Background()
	for i := range 12 {
		id, err := srv.store.Create(ctx, "abc123", memory.Memory{
			Category: "fact", Content: fmt.Sprintf("row %d %s", i, strings.Repeat("x", 900)), Source: "mcp", Importance: 0.5,
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := srv.store.TogglePin(ctx, id, true); err != nil {
			t.Fatalf("TogglePin: %v", err)
		}
	}
	learned := strings.Repeat("s", 6000)
	if err := srv.store.UpdateLearnedContext(ctx, "abc123", learned, ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}

	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project", "limit": 100}))

	assertWithinBudget(t, out)
	if cut := cutCount(t, out); cut != 1 || strings.Contains(out, learned) {
		t.Fatalf("cut=%d, want only the summary: %s", cut, tail(out, 600))
	}
	if !strings.Contains(out, projectLearnedLimitAdvice) {
		t.Errorf("a lower limit is not offered: %s", tail(out, 600))
	}

	lower := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project", "limit": 1}))
	assertWithinBudget(t, lower)
	if !strings.Contains(lower, learned) {
		t.Errorf("a lower limit did not return the learned summary: %s", tail(lower, 600))
	}
}

const capRowStamp = "2026-06-01 00:00:00"

// capRowID is a fixed 32-hex id, the same length Create mints, so ordering by
// id is stable on every run.
func capRowID(projectID string, i int) string {
	seed := uint64(i + 1)
	if projectID == memory.GlobalProjectID {
		seed += 1 << 32
	}
	return fmt.Sprintf("%032x", seed)
}

// createCapRows stamps every row with one fixed time. datetime('now') is
// second-resolution, so rows created a few microseconds apart can otherwise
// straddle a second boundary; distinct created_at stamps let the lexical
// replacement pass mark older rows, which changes the answer's byte length.
func createCapRows(t *testing.T, db *sql.DB, store *memory.Store, projectID string, n int, pin bool) {
	t.Helper()
	ctx := context.Background()
	for i := range n {
		id := capRowID(projectID, i)
		if _, err := store.CreateWithID(ctx, projectID, id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("%s row %d %s", projectID, i, strings.Repeat("x", 900)), Source: "mcp", Importance: 0.5,
		}); err != nil {
			t.Fatalf("CreateWithID: %v", err)
		}
		if _, err := db.ExecContext(ctx,
			`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`,
			capRowStamp, capRowStamp, id); err != nil {
			t.Fatalf("stamp row %s: %v", id, err)
		}
		if pin {
			if err := store.TogglePin(ctx, id, true); err != nil {
				t.Fatalf("TogglePin: %v", err)
			}
		}
	}
}

// The limit caps project and global rows together, and limit 1 can bring in
// text a larger limit lacks, so the offer of a lower limit is checked against
// what limit 1 answers.
func TestProjectContextLowerLimitOfferMatchesWhatLimitOneReturns(t *testing.T) {
	for _, tc := range []struct {
		name             string
		project, globals int
		pin              bool
		learned          int
		wantOffer        bool
	}{
		{name: "project and global rows", project: 11, globals: 4, learned: 14000, wantOffer: true},
		{name: "the pinned-cut line leaves no room", project: 12, pin: true, learned: 14750},
		{name: "the summary fits only without any row", project: 12, learned: 15500},
		{name: "the summary is too large for any limit", project: 12, learned: 20800},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, store, srv := newStoreWithDB(t)
			session := connectedClient(t, srv)
			createCapRows(t, db, store, "abc123", tc.project, tc.pin)
			if tc.globals > 0 {
				if err := store.EnsureProject(context.Background(), memory.GlobalProjectID, memory.GlobalProjectID, memory.GlobalProjectID); err != nil {
					t.Fatalf("EnsureProject: %v", err)
				}
				createCapRows(t, db, store, memory.GlobalProjectID, tc.globals, false)
			}
			learned := strings.Repeat("s", tc.learned)
			if err := store.UpdateLearnedContext(context.Background(), "abc123", learned, ""); err != nil {
				t.Fatalf("UpdateLearnedContext: %v", err)
			}

			out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project", "limit": 100}))
			assertWithinBudget(t, out)
			if cut := cutCount(t, out); cut != 1 || strings.Contains(out, learned) {
				t.Fatalf("cut=%d, want only the summary: %s", cut, tail(out, 600))
			}
			lower := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project", "limit": 1}))
			assertWithinBudget(t, lower)
			if got := strings.Contains(lower, learned); got != tc.wantOffer {
				t.Fatalf("limit 1 returns the summary=%v, want %v: %s", got, tc.wantOffer, tail(lower, 600))
			}
			if got := strings.Contains(out, projectLearnedLimitAdvice); got != tc.wantOffer {
				t.Errorf("lower limit offered=%v, want %v: %s", got, tc.wantOffer, tail(out, 600))
			}
		})
	}
}

// Composing the limit 1 answer to decide on the offer is not a read the caller
// made, so it leaves no retrieval record.
func TestProjectContextLowerLimitCheckRecordsNothing(t *testing.T) {
	db, store, srv := newStoreWithDB(t)
	session := connectedClient(t, srv)
	createCapRows(t, db, store, "abc123", 13, false)
	if err := store.UpdateLearnedContext(context.Background(), "abc123", strings.Repeat("s", 5060), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	out := resultText(callTool(t, session, "ghost_project_context", map[string]any{"project_id": "test-project", "limit": 100}))
	if !strings.Contains(out, projectLearnedLimitAdvice) {
		t.Fatalf("the fixture did not reach the lower limit check: %s", tail(out, 600))
	}
	records, err := store.RetrievalRecords(t.Context(), 10)
	if err != nil {
		t.Fatalf("RetrievalRecords: %v", err)
	}
	if len(records) != 2 {
		t.Errorf("recorded %d rows, want 2 (one per bucket, and none from the lower-limit check)", len(records))
	}
}
