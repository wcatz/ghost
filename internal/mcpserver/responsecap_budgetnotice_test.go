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

func TestProjectContextCutNoticeCountsAssemblerAndPostCapCuts(t *testing.T) {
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
	const totalRows = 60
	for i := 0; i < totalRows; i++ {
		_, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", fmt.Sprintf("row-%02d", i), memory.Memory{
			Category: "fact", Content: fmt.Sprintf("row %02d %s", i, strings.Repeat("m", 1500)), Importance: 0.5, Source: "mcp",
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if err := st.UpdateLearnedContext(context.Background(), "vproj", strings.Repeat("L", 375), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	parts, asm, _, err := srv.projectContextParts(context.Background(), "vproj", totalRows, "")
	if err != nil {
		t.Fatalf("projectContextParts: %v", err)
	}
	asmCut, _ := assemblerBudgetCuts(asm.Trace)
	if asmCut == 0 {
		t.Fatalf("expected assembler byte-fit cuts, got 0 (items=%d partsLen=%d)", len(asm.Items), responsePartsLen(parts))
	}
	if got := responsePartsLen(parts); got > srv.searchResponseCap() {
		t.Fatalf("assembled parts should already fit cap: %d > %d", got, srv.searchResponseCap())
	}
	out, err := ProjectContextAt(context.Background(), st, "vproj", totalRows, now)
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
	if missing <= 1 {
		t.Fatalf("fixture did not cut enough rows: shown=%d missing=%d", shown, missing)
	}
	want := fmt.Sprintf("(%d rows were cut", missing)
	if !strings.Contains(out, want) {
		t.Fatalf("missing count notice: want %q (shown=%d missing=%d)\n%s", want, shown, missing, out)
	}
}
