package mcpserver

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

func TestCapResponsePartsKeepsSoleRowNoticeInsideBudget(t *testing.T) {
	const budget = 1000
	framing := "## Memories\n\n"
	row := strings.Repeat("r", 900)
	parts := []responsePart{
		{text: framing},
		{text: row, cuttable: true},
	}
	out, cut, _ := capResponsePartsTracked(parts, budget, "Advise.", 1, 0)
	if len(out) > budget {
		t.Fatalf("answer is %d bytes, over the %d-byte budget: %q", len(out), budget, out)
	}
	if !strings.Contains(out, row) {
		t.Fatalf("sole row was dropped: %q", out)
	}
	if cut != 0 {
		t.Fatalf("render cut=%d, want 0 (only the assembler cut rows)", cut)
	}
	if !strings.Contains(out, "1 row was cut") {
		t.Fatalf("assembler cut was not disclosed: %q", out)
	}
}

func TestProjectContextSoleRowNoticeStaysWithinResponseCap(t *testing.T) {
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
		Category: "fact", Content: strings.Repeat("x", 15600), Importance: 1.0, Source: "mcp",
	}); err != nil {
		t.Fatalf("create big: %v", err)
	}
	if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", "small-00002", memory.Memory{
		Category: "fact", Content: strings.Repeat("y", 500), Importance: 0.5, Source: "mcp",
	}); err != nil {
		t.Fatalf("create small: %v", err)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("answer is %d bytes, over the %d-byte cap", len(out), searchResponseMaxBytes)
	}
	if !strings.Contains(out, "big-00001") {
		t.Fatalf("sole retained row was dropped:\n%s", tail(out, 300))
	}
	if !strings.Contains(out, "1 row was cut") {
		t.Fatalf("assembler cut was not disclosed:\n%s", tail(out, 300))
	}
}

func TestCapResponsePartsBoundaryRoomDoesNotEmitPartialNotice(t *testing.T) {
	const budget = 1000
	framing := "## Memories\n\n"
	row := strings.Repeat("r", 986)
	parts := []responsePart{
		{text: framing},
		{text: row, cuttable: true},
	}
	out, _, _ := capResponsePartsTracked(parts, budget, "Advise.", 1, 0)
	if !strings.Contains(out, row) {
		t.Fatalf("boundary answer dropped the sole row: %q", out)
	}
	if !strings.Contains(out, "cut") || !strings.Contains(out, "shown in full") {
		t.Fatalf("cut disclosure is missing or a meaningless fragment: %q", out)
	}
}

func TestCapResponsePartsFittingSoleRowWithAssemblerCutKeepsRowAndNotice(t *testing.T) {
	framing := strings.Repeat("F", 985)
	row := strings.Repeat("r", 10)
	parts := []responsePart{
		{text: framing},
		{text: row, cuttable: true},
	}
	out, cut, _, notice := capResponsePartsTrackedWithNotice(parts, 1000, "Advise.", 1, 0, 0)
	if !strings.Contains(out, row) {
		t.Fatalf("sole row was cut: cut=%d out=%q", cut, out)
	}
	if notice == "" || !strings.Contains(out, "cut") {
		t.Fatalf("cut disclosure is empty: notice=%q out=%q", notice, out)
	}
}

func TestCapResponsePartsNoCuttableStaysInsideBudget(t *testing.T) {
	parts := []responsePart{{text: strings.Repeat("F", 985)}}
	out, cut, _, notice := capResponsePartsTrackedWithNotice(parts, 1000, "Advise.", 1, 0, 0)
	if len(out) > 1000 {
		t.Fatalf("answer is %d bytes, over the 1000-byte budget", len(out))
	}
	if cut != 0 && notice == "" {
		t.Fatalf("cut=%d returned with an empty notice", cut)
	}
}

func TestCapResponsePartsDropSoleWithoutRoomStillDisclosesCut(t *testing.T) {
	parts := []responsePart{
		{text: "####\n"},
		{text: strings.Repeat("s", 400), cuttable: true, dropSole: true},
	}
	out, cut, _, notice := capResponsePartsTrackedWithNotice(parts, 100, strings.Repeat("A", 120), 0, 0, 0)
	if cut != 1 {
		t.Fatalf("cut=%d want 1", cut)
	}
	if notice == "" || !strings.Contains(out, "cut") {
		t.Fatalf("dropSole cut returned with no notice: notice=%q out=%q", notice, out)
	}
}

func TestCapResponsePartsKeepsFittingSoleRowWithoutExtraCuts(t *testing.T) {
	const budget = 1000
	framing := "## Memories\n\n"
	rowA := strings.Repeat("a", 983)
	rowB := strings.Repeat("b", 10)
	parts := []responsePart{
		{text: framing},
		{text: rowA, cuttable: true},
		{text: rowB, cuttable: true},
	}
	out, cut := capResponseParts(parts, budget, "Advise.")
	if cut != 1 {
		t.Fatalf("cut=%d want 1", cut)
	}
	if !strings.Contains(out, rowA) {
		t.Fatalf("fitting sole row was removed to make room for a notice: %q", out)
	}
}

func TestCapResponsePartsFramingExcessAddsNoNotice(t *testing.T) {
	parts := []responsePart{
		{text: strings.Repeat("F", 100)},
		{text: "row", cuttable: true},
	}
	out, cut, _ := capResponsePartsTracked(parts, 100, "Advise.", 1, 0)
	if out != joinResponseParts(parts) || cut != 0 {
		t.Fatalf("framing-excess answer changed: cut=%d out=%q", cut, out)
	}
}

func TestCapResponsePartsCompactNoticeKeepsCutNote(t *testing.T) {
	const cutNote = "(the learned context summary is one of the cut rows)\n"
	parts := []responsePart{
		{text: "####\n"},
		{text: strings.Repeat("s", 400), cuttable: true, dropSole: true, cutNote: cutNote},
	}
	out, cut := capResponseParts(parts, 85, "Use ghost_memories_list to browse the rest.")
	if cut != 1 {
		t.Fatalf("cut=%d want 1: %q", cut, out)
	}
	if !strings.Contains(out, cutNote) {
		t.Fatalf("compact notice dropped cutNote: %q", out)
	}
}

func TestCapResponsePartsCompactKeptNoticeKeepsRowAdvice(t *testing.T) {
	const advice = "Use ghost_memories_list to browse the rest."
	parts := []responsePart{
		{text: "####\n"},
		{text: strings.Repeat("a", 300), cuttable: true},
		{text: strings.Repeat("b", 350), cuttable: true},
	}
	out, cut := capResponseParts(parts, 400, advice)
	if cut != 1 {
		t.Fatalf("cut=%d want 1: %q", cut, out)
	}
	if !strings.Contains(out, advice) {
		t.Fatalf("compact kept-row notice dropped row advice: %q", out)
	}
}
