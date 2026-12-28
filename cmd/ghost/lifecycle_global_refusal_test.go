package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/mcpinit"
	"github.com/wcatz/ghost/internal/memory"
)

// TestRunLifecycleRefusesGlobal: _global has no unattended fold, and the stop
// hook refuses it after resolution, so `ghost lifecycle` must refuse it too —
// by its literal id and by an operand that resolves to it (#2379). A refused
// run exits non-zero, starts no phase, leaves _global's rows as they were and
// writes no start stamp, pid file or failure marker.
func TestRunLifecycleRefusesGlobal(t *testing.T) {
	for _, operand := range []string{memory.GlobalProjectID, "global"} {
		t.Run(operand, func(t *testing.T) {
			dataHome := isolatedLifecycleEnv(t)
			dataDir := filepath.Join(dataHome, "ghost")
			if err := os.MkdirAll(dataDir, 0o700); err != nil {
				t.Fatalf("mkdir data dir: %v", err)
			}
			dbPath := filepath.Join(dataDir, "ghost.db")
			db, err := memory.OpenDB(dbPath)
			if err != nil {
				t.Fatalf("OpenDB: %v", err)
			}
			if err := memory.NewStore(db, nil).EnsureProject(context.Background(), memory.GlobalProjectID, memory.GlobalProjectID, "global"); err != nil {
				t.Fatalf("EnsureProject _global: %v", err)
			}
			// Consolidatable rows: with them, an accepted run that finds no
			// harness records the no-backend reflect failure for _global.
			for _, content := range []string{"prefer tabs in Go files", "prefer tabs in Go source files"} {
				if _, err := db.Exec(
					`INSERT INTO memories (project_id, category, content, source, importance, created_at, updated_at)
					 VALUES (?, 'preference', ?, 'reflection', 0.6, datetime('now', '-1 hour'), datetime('now', '-1 hour'))`,
					memory.GlobalProjectID, content); err != nil {
					t.Fatalf("insert: %v", err)
				}
			}
			snapshot := func() string {
				t.Helper()
				rdb, err := memory.OpenDB(dbPath)
				if err != nil {
					t.Fatalf("OpenDB: %v", err)
				}
				defer rdb.Close() //nolint:errcheck
				rows, err := rdb.Query(`SELECT id, content, updated_at FROM memories WHERE project_id = ? ORDER BY id`, memory.GlobalProjectID)
				if err != nil {
					t.Fatalf("query: %v", err)
				}
				defer rows.Close() //nolint:errcheck
				var b strings.Builder
				for rows.Next() {
					var id, content, updated string
					if err := rows.Scan(&id, &content, &updated); err != nil {
						t.Fatalf("scan: %v", err)
					}
					b.WriteString(id + "|" + content + "|" + updated + "\n")
				}
				if err := rows.Err(); err != nil {
					t.Fatalf("rows: %v", err)
				}
				return b.String()
			}
			if err := db.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			before := snapshot()
			if strings.Count(before, "\n") != 2 {
				t.Fatalf("seeded rows not read back: %q", before)
			}

			spawned := false
			orig := lifecycleExecutable
			lifecycleExecutable = func() (string, error) {
				spawned = true
				return filepath.Join(t.TempDir(), "no-such-ghost"), nil
			}
			t.Cleanup(func() { lifecycleExecutable = orig })

			origArgs := os.Args
			os.Args = []string{origArgs[0], "lifecycle", "--project", operand}
			t.Cleanup(func() { os.Args = origArgs })

			if code := runLifecycle(); code == 0 {
				t.Errorf("runLifecycle(--project %s) exit status = 0, want non-zero", operand)
			}
			if spawned {
				t.Errorf("runLifecycle(--project %s) went on to locate the binary for its phases", operand)
			}
			if after := snapshot(); after != before {
				t.Errorf("_global rows changed:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			for _, name := range []string{
				"lifecycle-" + memory.GlobalProjectID + ".last",
				"lifecycle-" + memory.GlobalProjectID + ".pid",
				mcpinit.LifecycleFailureMarkerFile(memory.GlobalProjectID),
			} {
				if _, err := os.Stat(filepath.Join(dataDir, name)); !os.IsNotExist(err) {
					t.Errorf("%s present after a refused run (stat err = %v)", name, err)
				}
			}
			entries, err := os.ReadDir(dataDir)
			if err != nil {
				t.Fatalf("read data dir: %v", err)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), "lifecycle") {
					t.Errorf("lifecycle file %s present after a refused run", e.Name())
				}
			}
		})
	}
}
