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

// A pinned row cut by the response byte budget below both the limit and the
// pinned cap must not be reported as exceeding the cap, and a single cut reads
// as one memory.
func TestProjectContextPinnedByteCutDoesNotClaimCap(t *testing.T) {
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
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("vpin%02d", i)
		content := fmt.Sprintf("pinned row %d %s", i, strings.Repeat("x", 6800))
		if _, err := st.CreateWithIDFromCorpus(ctx, "vproj", id, memory.Memory{
			Category: "fact", Content: content, Importance: 0.9, Source: "mcp",
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		if _, err := db.Exec(`UPDATE memories SET pinned = 1 WHERE id = ?`, id); err != nil {
			t.Fatalf("pin %s: %v", id, err)
		}
	}
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	tool, err := ProjectContextAt(ctx, st, "vproj", 20, now)
	if err != nil {
		t.Fatalf("ProjectContextAt: %v", err)
	}
	res, err := ProjectResourceAt(ctx, st, "vproj", now)
	if err != nil {
		t.Fatalf("ProjectResourceAt: %v", err)
	}
	for name, out := range map[string]string{"tool": tool, "resource": res} {
		if strings.Contains(out, "the pinned rows alone exceed the cap") {
			t.Errorf("%s: pinned rows below the limit and cap were blamed on the cap:\n%s", name, out)
		}
		if strings.Contains(out, "1 pinned memories cut") {
			t.Errorf("%s: single cut is not grammatical:\n%s", name, out)
		}
		if !strings.Contains(out, "1 pinned memory cut") {
			t.Errorf("%s: missing single pinned cut notice:\n%s", name, out)
		}
		shown := 0
		for i := 0; i < 3; i++ {
			if strings.Contains(out, fmt.Sprintf("vpin%02d", i)) {
				shown++
			}
		}
		if shown != 2 {
			t.Errorf("%s: shown %d pinned rows, want 2:\n%s", name, shown, out)
		}
	}
}
