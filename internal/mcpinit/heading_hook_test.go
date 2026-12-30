package mcpinit

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

// withheldProject stores a project whose id and name are both token-shaped, so
// the session directory is the only handle the block can print. It returns the
// open store and that directory, resolved, with any extra components appended.
func withheldProject(t *testing.T, components ...string) (db *sql.DB, token, dir string) {
	t.Helper()
	token = "ghp_" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	dir = filepath.Join(append([]string{base, "tokproj"}, components...)...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Skipf("cannot make the project directory: %v", err)
	}
	dataHome := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	db, err = memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	insertProject(t, db, token, dir, token)
	return db, token, dir
}

// TestSessionStartHookPrintsTheSessionDirectory: the start-up, context, as-of and
// compaction renders must hand the session directory to the block.
func TestSessionStartHookPrintsTheSessionDirectory(t *testing.T) {
	t.Run("startup", func(t *testing.T) {
		_, token, dir := withheldProject(t, "My Project")
		var out strings.Builder
		runSessionStart(mustJSON(sessionStartInput{SessionID: "s1", CWD: dir, Source: "startup"}), hostevent.SourceClaudeCode, &out)
		if strings.Contains(out.String(), token) {
			t.Errorf("the hook printed the token-shaped value:\n%s", out.String())
		}
		if got, want := printedProjectArg(t, out.String()), `"`+dir+`"`; got != want {
			t.Errorf("the printed project_id is %q, want %q", got, want)
		}
	})
	t.Run("context", func(t *testing.T) {
		_, token, dir := withheldProject(t, "My Project")
		block := renderSessionContext(dir, nil, hostevent.SourceClaudeCode)
		if strings.Contains(block, token) {
			t.Errorf("the render printed the token-shaped value:\n%s", block)
		}
		if got, want := printedProjectArg(t, block), `"`+dir+`"`; got != want {
			t.Errorf("the printed project_id is %q, want %q", got, want)
		}
	})
	t.Run("as of", func(t *testing.T) {
		_, token, dir := withheldProject(t, "My Project")
		now := time.Now().UTC()
		block := renderSessionContext(dir, &now, hostevent.SourceClaudeCode)
		if strings.Contains(block, token) {
			t.Errorf("the render printed the token-shaped value:\n%s", block)
		}
		if got, want := printedProjectArg(t, block), `"`+dir+`"`; got != want {
			t.Errorf("the printed project_id is %q, want %q", got, want)
		}
	})
	t.Run("compact", func(t *testing.T) {
		db, token, dir := withheldProject(t, "My Project")
		if err := testStore(db).SaveHandoff(context.Background(), memory.SessionHandoff{
			ProjectID: token, SessionID: "s1", Content: "**Handoff from the session before compaction:**\n- Current task: «finish»\n",
		}); err != nil {
			t.Fatalf("SaveHandoff: %v", err)
		}
		var out strings.Builder
		runCompactSessionStart(sessionStartInput{SessionID: "s1", CWD: dir, Source: "compact"}, hostevent.SourceClaudeCode, &out)
		if strings.Contains(out.String(), token) {
			t.Errorf("the hook printed the token-shaped value:\n%s", out.String())
		}
		if got, want := printedProjectArg(t, out.String()), `"`+dir+`"`; got != want {
			t.Errorf("the printed project_id is %q, want %q", got, want)
		}
	})
}

// TestSessionBlockByteCapMeasuresThePrintedDirectory: the fit has to size the
// same project_id line the block prints, or a long directory path is added on
// top of a block already filled to the cap.
func TestSessionBlockByteCapMeasuresThePrintedDirectory(t *testing.T) {
	// The directory handle has to print, so it stays under the 600-byte clamp,
	// but it still spends hundreds of bytes of the block's framing.
	long := make([]string, 2)
	for i := range long {
		long[i] = strings.Repeat("d", 200)
	}
	db, token, dir := withheldProject(t, long...)
	for i := 0; i < 40; i++ {
		content := fmt.Sprintf("row %d %s", i, strings.Repeat(fmt.Sprintf("w%d ", i), 200))
		for _, project := range []string{token, memory.GlobalProjectID} {
			if project == memory.GlobalProjectID {
				if err := testStore(db).EnsureProject(context.Background(), project, project, project); err != nil {
					t.Fatalf("EnsureProject: %v", err)
				}
			}
			if _, err := testStore(db).Create(context.Background(), project, memory.Memory{Category: "fact", Content: content, Source: "manual"}); err != nil {
				t.Fatalf("Create: %v", err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO ghost_state (project_id, learned_context) VALUES (?, ?)
		ON CONFLICT(project_id) DO UPDATE SET learned_context = excluded.learned_context`,
		token, strings.Repeat("l", sessionLearnedBytes)); err != nil {
		t.Fatalf("insert learned context: %v", err)
	}
	var path string
	if err := db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatalf("database path: %v", err)
	}

	block := SessionBlockAt(path, dir, mustHookConfig(t), time.Now().UTC())
	if got := printedProjectHandle(t, block); got != dir {
		t.Fatalf("the printed project_id is %q, want %q", got, dir)
	}
	if len(block) > sessionStartByteCap {
		t.Fatalf("block of %d bytes exceeds the %d-byte cap", len(block), sessionStartByteCap)
	}
	if !strings.Contains(block, "cut to keep this block") {
		t.Fatalf("the fixture does not fill the block to the byte cap (%d bytes):\n%s", len(block), block)
	}
}
