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

func TestProjectResourceInsertedPinnedLineMatchesRenderCapCuts(t *testing.T) {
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
	for i := 0; i < 9; i++ {
		id := fmt.Sprintf("p%02d", i)
		if _, err := st.CreateWithIDFromCorpus(context.Background(), "vproj", id, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("p%02d %s", i, strings.Repeat("x", 1705)), Importance: 0.9, Source: "mcp",
		}); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin: %v", err)
		}
	}
	if err := st.UpdateLearnedContext(context.Background(), "vproj", strings.Repeat("L", 550), ""); err != nil {
		t.Fatalf("UpdateLearnedContext: %v", err)
	}
	out, err := ProjectResourceAt(context.Background(), st, "vproj", now)
	if err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	if len(out) > searchResponseMaxBytes {
		t.Fatalf("over cap: %d", len(out))
	}
	shown := 0
	for i := 0; i < 9; i++ {
		if strings.Contains(out, fmt.Sprintf("p%02d", i)) {
			shown++
		}
	}
	missing := 9 - shown
	if missing == 0 {
		t.Fatalf("fixture did not cut rows:\n%s", out)
	}
	section := fmt.Sprintf("(%s cut to fit the block's limits", pinnedMemoryLabel(missing, ""))
	if !strings.Contains(out, section) {
		t.Fatalf("section pinned line missing/mismatched (want %q):\n%s", section, out)
	}
	notice := fmt.Sprintf("(%d of the cut rows were pinned", missing)
	if missing == 1 {
		notice = "(1 of the cut rows was pinned"
	}
	if !strings.Contains(out, notice) {
		t.Fatalf("cap notice missing/mismatched (want %q):\n%s", notice, out)
	}
}
