package mcpinit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

// TestProjectlessSessionBlockGivesWayOnOversizedCrossProjectTasks: a block for
// a directory that resolves to no project keeps its cross-project task list
// within the session-start byte cap. When the task lines are what push the
// block over, the fit gives the section up, the dropped section stays dropped
// in the returned block, and the omission notice names the tool that reads the
// tasks instead.
func TestProjectlessSessionBlockGivesWayOnOversizedCrossProjectTasks(t *testing.T) {
	dir := t.TempDir()
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ghostDir := filepath.Join(dataHome, "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dbPath := filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	longName := strings.Repeat("p", 800)
	insertProject(t, db, "long", filepath.Join(dir, "stored"), longName)
	for i := 0; i < crossProjectTasksCap; i++ {
		insertTask(t, db, fmt.Sprintf("TASK%04d", i), "long", "pending", 0,
			fmt.Sprintf("cross-project task %02d with a title", i), "2026-01-01 00:00:00")
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	unmatched := filepath.Join(dir, "unmatched")
	blocks := map[string]string{
		"SessionBlockAt": SessionBlockAt(dbPath, unmatched, mustHookConfig(t), time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)),
		"ghost context":  RenderSessionContext(unmatched),
	}
	for name, block := range blocks {
		if block == "" {
			t.Errorf("%s: projectless block was empty; the omission notice must still render", name)
			continue
		}
		if len(block) > sessionStartByteCap {
			t.Errorf("%s: unmatched session block is %d bytes, over the %d-byte cap", name, len(block), sessionStartByteCap)
		}
		if strings.Contains(block, "### Open Tasks (All Projects)") {
			t.Errorf("%s: dropped Open Tasks section is still printed:\n%s", name, block)
		}
		if got := strings.Count(block, "\n- ["); got != 0 {
			t.Errorf("%s: block lists %d task lines, want 0", name, got)
		}
		if !strings.Contains(block, "Open Tasks omitted to keep this block under the host's output limit; use ghost_task_list to read them") {
			t.Errorf("%s: block does not explain that Open Tasks was omitted:\n%s", name, block)
		}
	}
}
