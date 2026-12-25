package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestTheProjectResourceDoesNotSpendItsProjectCapOnGlobalRows(t *testing.T) {
	st, db := newPinStore(t)
	rows := make([]pinCtxRow, 0, 50)
	for i := 0; i < 40; i++ {
		rows = append(rows, pinCtxRow{
			id: fmt.Sprintf("own-%02d", i), project: "vproj",
			content: fmt.Sprintf("project memory numbered %02d", i), importance: 0.5,
		})
	}
	for i := 0; i < 10; i++ {
		rows = append(rows, pinCtxRow{
			id: fmt.Sprintf("glob-%02d", i), project: memory.GlobalProjectID,
			content: fmt.Sprintf("global rule numbered %02d", i), importance: 0.9, pinned: true,
		})
	}
	seedPinContext(t, db, 0, rows...)

	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	ctx := context.Background()

	res, err := srv.projectContextMemories(ctx, "vproj", projectContextMemoriesCap)
	if err != nil {
		t.Fatalf("projectContextMemories: %v", err)
	}
	own, globals := projectContextSplit(res.Items)
	if len(own) != projectContextMemoriesCap {
		t.Errorf("projectContextMemories returned %d project rows and %d global rows of %d total, want %d project rows: "+
			"global rows belong to the separate Global read and must not spend the project cap",
			len(own), len(globals), len(res.Items), projectContextMemoriesCap)
	}

	text, err := srv.buildProjectContext(ctx, "vproj", "", searchResponseMaxBytes)
	if err != nil {
		t.Fatalf("buildProjectContext: %v", err)
	}
	memories, global, ok := strings.Cut(text, globalSectionHeading)
	if !ok {
		t.Fatalf("buildProjectContext rendered no %q section:\n%s", globalSectionHeading, text)
	}
	shownOwn := 0
	for i := 0; i < 40; i++ {
		if strings.Contains(memories, fmt.Sprintf("project memory numbered %02d", i)) {
			shownOwn++
		}
	}
	if shownOwn != projectContextMemoriesCap {
		t.Errorf("the resource rendered %d project rows under %q, want %d:\n%s",
			shownOwn, memorySectionHeading, projectContextMemoriesCap, text)
	}
	shownGlobals := 0
	for i := 0; i < 10; i++ {
		if strings.Contains(global, fmt.Sprintf("global rule numbered %02d", i)) {
			shownGlobals++
		}
	}
	if shownGlobals != 10 {
		t.Errorf("the resource rendered %d of its 10 global rows under %q, want all 10:\n%s",
			shownGlobals, globalSectionHeading, text)
	}
}
