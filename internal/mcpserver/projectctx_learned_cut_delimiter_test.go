package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

func TestProjectContextKeepsDelimiterNoteWhenLargeLearnedSummaryIsCut(t *testing.T) {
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
	for i, imp := range []float32{0.9, 0.8, 0.7} {
		id := fmt.Sprintf("row-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("row%02d %s", i, strings.Repeat("m", 5120)),
			Importance: imp, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	if err := st.UpdateLearnedContext(context.Background(), "vproj", strings.Repeat("L", 5000), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("over cap: %d", len(out))
	}
	shown := 0
	for i := 0; i < 3; i++ {
		if strings.Contains(out, fmt.Sprintf("«row%02d ", i)) {
			shown++
		}
	}
	if shown == 0 {
		t.Fatalf("fixture did not render any memory rows:\n%s", out)
	}
	if !strings.Contains(out, projectLearnedCutNote) {
		t.Fatalf("fixture did not cut the learned summary:\n%s", out)
	}
	if !strings.Contains(out, dataDelimiterNote) {
		t.Fatalf("rendered memory rows without the delimiter note:\n%s", out)
	}
	if n := strings.Count(out, dataDelimiterNote); n != 1 {
		t.Fatalf("delimiter note appears %d times, want 1:\n%s", n, out)
	}
}

func TestProjectContextKeepsDelimiterNoteOnLearnedSummaryAlone(t *testing.T) {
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
	const learned = "learned summary with no memory rows"
	if err := st.UpdateLearnedContext(context.Background(), "vproj", learned, ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", 20, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	if !strings.Contains(out, learned) {
		t.Fatalf("learned summary was not rendered:\n%s", out)
	}
	if n := strings.Count(out, dataDelimiterNote); n != 1 {
		t.Fatalf("delimiter note appears %d times, want 1:\n%s", n, out)
	}
}

func TestProjectContextMeasureCountsDelimiterNoteWithLargeLearnedSummary(t *testing.T) {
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
	// Each rendered row is 7,990 bytes. The two rows plus the heading and the
	// delimiter note exceed the 16,000-byte budget by 133 bytes, so only the
	// measure that counts the note cuts row-01 during assembly.
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("row-%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category: "fact", Content: strings.Repeat(string(rune('a'+i)), 7950),
			Importance: 0.9 - float32(i)*0.1, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	srv := newMeasuredServer(st, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	_, memories, _, err := srv.projectContextParts(context.Background(), "vproj", 20, strings.Repeat("L", 5000))
	if err != nil {
		t.Fatalf("projectContextParts: %v", err)
	}
	if len(memories.Items) != 1 || memories.Items[0].ID != "row-00" {
		t.Fatalf("assembler kept %d rows, want only row-00: the byte measure must count the delimiter note", len(memories.Items))
	}
	cut := false
	for _, d := range memories.Trace.Decisions {
		if d.ID == "row-01" && d.Stage == assemble.StageResponseFit && d.Reason == assemble.ReasonBudgetDropped {
			cut = true
		}
	}
	if !cut {
		t.Fatalf("row-01 was not recorded as cut at response fit: %+v", memories.Trace.Decisions)
	}
}
