package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestReflectRestoreWithholdsTokenShapedProjectOperand asserts that
// `ghost reflect --restore` renders a token-shaped project operand through the
// guard rather than printing it verbatim, matching the rest of the reflect
// output.
func TestReflectRestoreWithholdsTokenShapedProjectOperand(t *testing.T) {
	dataHome := isolatedLifecycleEnv(t)
	dataDir := filepath.Join(dataHome, "ghost")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	db, err := memory.OpenDB(filepath.Join(dataDir, "ghost.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	project := reflectCredential()
	if _, err := db.Exec(`INSERT INTO projects (id, path, name) VALUES (?, ?, ?)`, project, "/nonexistent/"+project, "logproject"); err != nil {
		t.Fatalf("plant project: %v", err)
	}
	const memoryID = "mrestore"
	if _, err := db.Exec(`INSERT INTO memories (id, project_id, category, content, source, importance, retention)
		VALUES (?, ?, 'fact', 'a later edit the restore reverts', 'mcp', 0.5, 'project')`, memoryID, project); err != nil {
		t.Fatalf("plant memory: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO memory_snapshots (snapshot_id, project_id, category, content, importance, source, memory_id, retention, retention_captured)
		VALUES (?, ?, 'fact', 'a captured fact', 0.5, 'mcp', ?, 'project', 1)`, project+"-snap", project, memoryID); err != nil {
		t.Fatalf("plant snapshot: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seed store: %v", err)
	}

	origArgs := os.Args
	os.Args = []string{origArgs[0], "reflect", project, "--restore"}
	defer func() { os.Args = origArgs }()

	var out, errOut strings.Builder
	captureOutput(t, &out, &errOut, runReflect)
	combined := out.String() + errOut.String()
	if !strings.Contains(combined, "Restored 1 memories from snapshot") {
		t.Fatalf("the restore did not run: stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if strings.Contains(combined, project) {
		t.Errorf("restore printed the token-shaped project operand verbatim:\n%s", combined)
	}
	if !strings.Contains(combined, "<project withheld: it holds a GitHub personal access token>") {
		t.Errorf("restore missing withheld rendering:\n%s", combined)
	}
}
