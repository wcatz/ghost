package mcpinit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestSessionStartKeepsAPinnedNearDuplicateAheadOfLowerRankedPins: with more
// pinned rows than the project cap, a duplicate edge between two pins must not
// demote the lower-ranked pin behind the rest, or the cap cuts it and shows
// lower-ranked pins in its place.
func TestSessionStartKeepsAPinnedNearDuplicateAheadOfLowerRankedPins(t *testing.T) {
	rows := []pinSessionRow{
		{id: "pinA", content: "the highest ranked pinned rule", category: "fact", importance: 1.0, pinned: true},
		{id: "pinB", content: "the pinned rule that restates pinA", category: "fact", importance: 0.99, pinned: true},
	}
	for i := 0; i < 20; i++ {
		rows = append(rows, pinSessionRow{
			id: fmt.Sprintf("c%02d", i), content: fmt.Sprintf("lower ranked pinned rule %02d", i),
			category: "fact", importance: 0.50 - float64(i)*0.01, pinned: true,
		})
	}
	projectPath := pinSession(t, 0, rows...)
	dbPath := filepath.Join(os.Getenv("XDG_DATA_HOME"), "ghost", "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	st := memory.NewStore(db, nil)
	if err := st.CreateLink(context.Background(), "pinB", "pinA", "duplicate", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	_ = db.Close()

	block := SessionBlockAt(dbPath, projectPath, mustHookConfig(t), time.Now().UTC())
	for _, want := range []string{"pinA", "pinB", "c12"} {
		if !strings.Contains(block, want) {
			t.Errorf("session start is missing higher-ranked pin %s:\n%s", want, block)
		}
	}
	for _, cut := range []string{"c13", "c19"} {
		if strings.Contains(block, cut) {
			t.Errorf("session start shows lower-ranked pin %s while a higher-ranked pin was cut:\n%s", cut, block)
		}
	}
}
