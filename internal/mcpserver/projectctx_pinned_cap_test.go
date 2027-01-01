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

func TestProjectContextPinnedCutsCountedWhenResponseCapTrims(t *testing.T) {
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

	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	long := strings.Repeat("x", 900)

	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		_, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category:   "fact",
			Content:    fmt.Sprintf("project pinned %02d %s", i, long),
			Importance: 0.9,
			Source:     "mcp",
		})
		if err != nil {
			t.Fatalf("create project pin %d: %v", i, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin project %d: %v", i, err)
		}
	}
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		_, err := st.CreateWithIDFromCorpus(context.Background(), memory.GlobalProjectID, id, memory.Memory{
			Category:   "fact",
			Content:    fmt.Sprintf("global pinned %02d %s", i, long),
			Importance: 0.9,
			Source:     "mcp",
		})
		if err != nil {
			t.Fatalf("create global pin %d: %v", i, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin global %d: %v", i, err)
		}
	}

	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	parts, memories, _, err := srv.projectContextParts(context.Background(), "vproj", 20, "")
	if err != nil {
		t.Fatalf("projectContextParts: %v", err)
	}
	if memories.Trace == nil {
		t.Fatal("expected trace")
	}
	rendered := responsePartsLen(parts)
	if rendered > srv.searchResponseCap() {
		t.Fatalf("rendered parts exceed cap: %d > %d", rendered, srv.searchResponseCap())
	}
	totalCut := 0
	for _, n := range memories.Trace.PinnedCut {
		totalCut += n
	}
	// All rows are pinned; every cut row must be counted.
	if got := len(memories.Items) + totalCut; got != 50 {
		t.Fatalf("items+PinnedCut=%d, want 50 (all rows accounted for); items=%d pinnedCut=%v", got, len(memories.Items), memories.Trace.PinnedCut)
	}
	if memories.Trace.PinnedCut["vproj"] == 0 {
		t.Fatalf("expected project pinned cuts, got %v", memories.Trace.PinnedCut)
	}
	if memories.Trace.PinnedCut[memory.GlobalProjectID] == 0 {
		t.Fatalf("expected global pinned cuts, got %v", memories.Trace.PinnedCut)
	}

	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("output exceeds cap: %d > %d", len(out), searchResponseMaxBytes)
	}
	if !strings.Contains(out, "pinned memories cut") {
		t.Fatalf("expected project pinned cut notice, got:\n%s", out)
	}
	if !strings.Contains(out, "pinned global memories cut") {
		t.Fatalf("expected global pinned cut notice, got:\n%s", out)
	}
}

func TestProjectContextResourceAndGlobalResourceByteFit(t *testing.T) {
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
	long := strings.Repeat("x", 2000)
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{Category: "fact", Content: fmt.Sprintf("project pinned %02d %s", i, long), Importance: 0.9, Source: "mcp"}); err != nil {
			t.Fatalf("create project: %v", err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin project: %v", err)
		}
	}
	for i := 0; i < 25; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), memory.GlobalProjectID, id, memory.Memory{Category: "fact", Content: fmt.Sprintf("global pinned %02d %s", i, long), Importance: 0.9, Source: "mcp"}); err != nil {
			t.Fatalf("create global: %v", err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin global: %v", err)
		}
	}

	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ctx := context.Background()
	res, err := srv.projectContextResourceMemories(ctx, "vproj", projectContextMemoriesCap, srv.searchResponseCap(), nil, "")
	if err != nil {
		t.Fatalf("projectContextResourceMemories: %v", err)
	}
	if res.Trace == nil {
		t.Fatal("expected trace")
	}
	totalCut := 0
	for _, n := range res.Trace.PinnedCut {
		totalCut += n
	}
	if len(res.Items)+totalCut != 50 {
		t.Fatalf("items+PinnedCut=%d, want 50; items=%d pinnedCut=%v", len(res.Items)+totalCut, len(res.Items), res.Trace.PinnedCut)
	}
	if totalCut <= 15 {
		t.Fatalf("expected byte-fit cuts beyond item cap, got totalCut=%d pinnedCut=%v items=%d", totalCut, res.Trace.PinnedCut, len(res.Items))
	}
	if res.Trace.PinnedCut["vproj"] == 0 || res.Trace.PinnedCut[memory.GlobalProjectID] == 0 {
		t.Fatalf("expected pinned cuts in both buckets: %v", res.Trace.PinnedCut)
	}

	gres, err := srv.projectContextGlobals(ctx, globalMemoriesLimit, srv.searchResponseCap(), globalSectionHeading)
	if err != nil {
		t.Fatalf("projectContextGlobals: %v", err)
	}
	if gres.Trace == nil {
		t.Fatal("expected trace")
	}
	gCut := 0
	for _, n := range gres.Trace.PinnedCut {
		gCut += n
	}
	if len(gres.Items)+gCut != 25 {
		t.Fatalf("global items+PinnedCut=%d, want 25; items=%d pinnedCut=%v", len(gres.Items)+gCut, len(gres.Items), gres.Trace.PinnedCut)
	}
	if gCut <= 10 {
		t.Fatalf("expected global byte-fit cuts beyond item cap, got totalCut=%d pinnedCut=%v items=%d", gCut, gres.Trace.PinnedCut, len(gres.Items))
	}
}

func TestProjectContextKeepsSoleOversizedRow(t *testing.T) {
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
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", "big-00001", memory.Memory{
		Category: "fact", Content: strings.Repeat("x", 17000) + "TAIL-END", Importance: 1.0, Source: "mcp",
	}); err != nil {
		t.Fatalf("create big: %v", err)
	}
	if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", "small-00002", memory.Memory{
		Category: "fact", Content: "a smaller row that is cut before the oversized row", Importance: 0.1, Source: "mcp",
	}); err != nil {
		t.Fatalf("create small: %v", err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	_, memories, _, err := srv.projectContextParts(context.Background(), "vproj", 20, "")
	if err != nil {
		t.Fatalf("projectContextParts: %v", err)
	}
	if len(memories.Items) != 1 || memories.Items[0].ID != "big-00001" {
		t.Fatalf("assembly did not keep the sole oversized row via KeepLastRow: items=%+v", memories.Items)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if !strings.Contains(out, "big-00001") || !strings.Contains(out, "TAIL-END") {
		t.Fatalf("sole oversized row was dropped:\n%s", out)
	}
	if !strings.Contains(out, "shown in full rather than dropped") {
		t.Fatalf("sole oversized row was not disclosed as kept:\n%s", out)
	}
}

func TestProjectContextPinnedCutNoticeCountsAllPinnedByteFitCuts(t *testing.T) {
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
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	const totalRows = 20
	for i := 0; i < totalRows; i++ {
		id := fmt.Sprintf("pin-%02d", i)
		_, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("%02d %s", i, strings.Repeat("x", 1500)), Importance: 0.9, Source: "mcp",
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin: %v", err)
		}
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	parts, asm, _, err := srv.projectContextParts(context.Background(), "vproj", 20, "")
	if err != nil {
		t.Fatalf("projectContextParts: %v", err)
	}
	if asm.Trace == nil {
		t.Fatal("expected trace")
	}
	asmCut, asmPinnedCut := assemblerBudgetCuts(asm.Trace)
	if asmCut == 0 || asmPinnedCut == 0 {
		t.Fatalf("expected assembler byte-fit cuts, got cut=%d pinned=%d trace=%v items=%d partsLen=%d", asmCut, asmPinnedCut, asm.Trace.PinnedCut, len(asm.Items), responsePartsLen(parts))
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("over cap: %d", len(out))
	}
	shown := 0
	for i := 0; i < totalRows; i++ {
		if strings.Contains(out, fmt.Sprintf("pin-%02d", i)) {
			shown++
		}
	}
	missing := totalRows - shown
	if missing < asmCut {
		t.Fatalf("rendered missing=%d less than assembler cut=%d shown=%d items=%d\n%s", missing, asmCut, shown, len(asm.Items), out)
	}
	if shown > len(asm.Items) {
		t.Fatalf("rendered shown=%d > assembler kept %d items\n%s", shown, len(asm.Items), out)
	}
	section := fmt.Sprintf("(%s cut to fit the block's limits", pinnedMemoryLabel(missing, ""))
	if !strings.Contains(out, section) {
		t.Fatalf("missing section pinned line %q\n%s", section, out)
	}
	want := fmt.Sprintf("(%d of the cut rows were pinned", missing)
	if missing == 1 {
		want = "(1 of the cut rows was pinned"
	}
	if !strings.Contains(out, want) {
		t.Fatalf("want %q in output:\n%s", want, out)
	}
	totalNotice := fmt.Sprintf("(%d rows were cut", missing)
	if !strings.Contains(out, totalNotice) {
		t.Fatalf("want %q in output:\n%s", totalNotice, out)
	}
}

func TestProjectContextBigLearnedSummaryStillDisclosesCuts(t *testing.T) {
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
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	const totalRows = 12
	for i := 0; i < totalRows; i++ {
		id := fmt.Sprintf("row-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("row %02d %s", i, strings.Repeat("m", 5500)), Importance: 0.5, Source: "mcp",
		}); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if err := st.UpdateLearnedContext(context.Background(), "vproj", strings.Repeat("L", 4540), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	_, asm, _, err := srv.projectContextParts(context.Background(), "vproj", 20, "")
	if err != nil {
		t.Fatalf("projectContextParts: %v", err)
	}
	asmCut, _ := assemblerBudgetCuts(asm.Trace)
	if asmCut == 0 {
		t.Fatalf("expected assembler byte-fit cuts, got 0 (items=%d)", len(asm.Items))
	}
	if len(asm.Items) >= totalRows {
		t.Fatalf("byte-aware assembly kept all %d rows; origin/main does this", len(asm.Items))
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("over cap: %d", len(out))
	}
	shown := 0
	for i := 0; i < totalRows; i++ {
		if strings.Contains(out, fmt.Sprintf("row-%02d", i)) {
			shown++
		}
	}
	missing := totalRows - shown
	if missing <= 0 {
		t.Fatalf("fixture did not cut rows")
	}
	if !strings.Contains(out, "rows were cut") {
		t.Fatalf("missing cut notice (shown=%d missing=%d)\n%s", shown, missing, out)
	}
	if !strings.Contains(out, projectLearnedCutNote) {
		t.Fatalf("learned summary was not disclosed as cut:\n%s", out)
	}
	// The learned summary is one of the cut rows, so the notice count is the
	// missing memory rows plus the summary.
	want := fmt.Sprintf("(%d rows were cut", missing+1)
	if !strings.Contains(out, want) {
		t.Fatalf("missing exact count notice: want %q (shown=%d missing=%d)\n%s", want, shown, missing, out)
	}
}

func TestProjectContextPinnedSectionLineMatchesPostCapCount(t *testing.T) {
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
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	const totalRows = 20
	for i := 0; i < totalRows; i++ {
		id := fmt.Sprintf("pin-%02d", i)
		_, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("%02d %s", i, strings.Repeat("x", 1500)), Importance: 0.9, Source: "mcp",
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin: %v", err)
		}
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("over cap: %d", len(out))
	}
	shown := 0
	for i := 0; i < totalRows; i++ {
		if strings.Contains(out, fmt.Sprintf("pin-%02d", i)) {
			shown++
		}
	}
	missing := totalRows - shown
	if missing <= 0 {
		t.Fatalf("fixture did not cut rows")
	}
	section := fmt.Sprintf("(%s cut to fit the block's limits", pinnedMemoryLabel(missing, ""))
	if !strings.Contains(out, section) {
		t.Fatalf("section pinned line does not match post-cap count %d:\n%s", missing, out)
	}
	want := fmt.Sprintf("(%d of the cut rows were pinned", missing)
	if missing == 1 {
		want = "(1 of the cut rows was pinned"
	}
	if !strings.Contains(out, want) {
		t.Fatalf("cap pinned notice does not match post-cap count %d:\n%s", missing, out)
	}
}

func TestProjectContextResourceKeepsGuaranteedGlobalPinsOverOutOfCapProjectPins(t *testing.T) {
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
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		importance := float32(0.9)
		if i >= 15 {
			importance = 0.5
		}
		_, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category:   "fact",
			Content:    fmt.Sprintf("project pin %02d %s", i, strings.Repeat("p", 780)),
			Importance: importance,
			Source:     "mcp",
		})
		if err != nil {
			t.Fatalf("create project pin %d: %v", i, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin project %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		_, err := st.CreateWithIDFromCorpus(context.Background(), memory.GlobalProjectID, id, memory.Memory{
			Category:   "fact",
			Content:    fmt.Sprintf("global pin %02d %s", i, strings.Repeat("g", 220)),
			Importance: 1.0,
			Source:     "mcp",
		})
		if err != nil {
			t.Fatalf("create global pin %d: %v", i, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin global %d: %v", i, err)
		}
	}

	out, err := ProjectResourceAt(context.Background(), st, "vproj", now)
	if err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("output exceeds cap: %d > %d", len(out), searchResponseMaxBytes)
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		if !strings.Contains(out, id) {
			t.Fatalf("expected guaranteed global pin %s in resource output:\n%s", id, out)
		}
	}
	for i := 0; i < 15; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		if !strings.Contains(out, id) {
			t.Fatalf("expected guaranteed project pin %s in resource output:\n%s", id, out)
		}
	}
}

func TestProjectContextResourceKeepsGuaranteedGlobalPinsWhenPinsExceedByteBudget(t *testing.T) {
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
	for i := 0; i < memory.PinnedProjectCap; i++ {
		id := fmt.Sprintf("proj-pin-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category:   "fact",
			Content:    fmt.Sprintf("project pin %02d %s", i, strings.Repeat("p", 780)),
			Importance: 0.9,
			Source:     "mcp",
		}); err != nil {
			t.Fatalf("create project pin %d: %v", i, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin project %d: %v", i, err)
		}
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), memory.GlobalProjectID, id, memory.Memory{
			Category:   "fact",
			Content:    fmt.Sprintf("global pin %02d %s", i, strings.Repeat("g", 220)),
			Importance: 1.0,
			Source:     "mcp",
		}); err != nil {
			t.Fatalf("create global pin %d: %v", i, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin global %d: %v", i, err)
		}
	}

	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ctx := context.Background()
	res, err := srv.projectContextResourceMemories(ctx, "vproj", projectContextMemoriesCap, 11000, nil, "")
	if err != nil {
		t.Fatalf("projectContextResourceMemories: %v", err)
	}
	if res.Trace == nil {
		t.Fatal("expected trace")
	}
	shown := map[string]bool{}
	for _, it := range res.Items {
		shown[it.ID] = true
	}
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("glob-pin-%02d", i)
		if !shown[id] {
			t.Fatalf("expected guaranteed global pin %s to survive the byte fit; items=%+v pinnedCut=%v", id, res.Items, res.Trace.PinnedCut)
		}
	}
	if len(res.Items) >= memory.PinnedProjectCap+3 {
		t.Fatalf("fixture did not force a byte cut: %d items", len(res.Items))
	}
}
