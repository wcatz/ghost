package mcpinit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/assemble"
	"github.com/wcatz/ghost/internal/memory"
)

// responseFitStage is the stage name a response-fit cut is filed under, spelled
// here because the assembler's stage constants are unexported. It is the one
// string `assemble.CountsFor` reads as a byte cut, so it has to be the one the
// pass itself records.
const responseFitStage = "response_fit"

// seedFitBandStoreWith builds the fixture for the band edge: a store whose
// session-start block has a FRAMING — everything but the memory rows — within a
// few hundred bytes of the host's 10,000-character limit, with rows in it that
// are over the 9,000-byte cap. The project name's length and whether every
// memory row is pinned are chosen by the caller; the name is the one framing
// field nothing bounds — it is printed twice, in the heading and in the
// project_id line — so it is what carries a block's framing to within a few
// hundred bytes of the host limit with rows still in it.
func seedFitBandStoreWith(t *testing.T, nameBytes int, pinned bool) (dbPath, projectPath string) {
	t.Helper()
	ghostDir := filepath.Join(t.TempDir(), "ghost")
	if err := os.MkdirAll(ghostDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dbPath = filepath.Join(ghostDir, "ghost.db")
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck

	projectPath = filepath.Join(t.TempDir(), "bandproj")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatalf("mkdir project path: %v", err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO projects (id, path, name) VALUES ('_global', '_global', 'global')`)
	// The path is recorded in the spelling the session will report, NOT resolved
	// through EvalSymlinks: resolution compares the caller-reported directory
	// against the recorded text before it resolves either of them, so a stored
	// spelling the caller never types — the long form of a Windows 8.3 short name
	// in a temp directory — reaches no candidate, and this project's name (below)
	// is far too long to be the basename fallback the other fixtures lean on.
	exec(`INSERT INTO projects (id, path, name) VALUES ('pband', ?, ?)`, projectPath, strings.Repeat("n", nameBytes))
	// Past its 1,000-byte bound: the read decides how much the block spends.
	exec(`INSERT INTO ghost_state (project_id, learned_context) VALUES ('pband', ?)`,
		strings.Repeat("Learned summary sentence. ", 178))

	ts := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05")
	insert := func(id, project, category string, content string, imp float64) {
		exec(`INSERT INTO memories (id, project_id, category, content, source, importance, pinned, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'manual', ?, ?, ?, ?)`, id, project, category, content, imp, pinned, ts, ts)
	}
	cats := []string{"architecture", "decision", "pattern", "convention", "gotcha", "dependency", "preference", "fact"}
	for i := 0; i < 15; i++ {
		insert(fmt.Sprintf("pmem%02d", i), "pband", cats[i%len(cats)],
			strings.Repeat(fmt.Sprintf("Project row %02d content. ", i), 40), 0.9-float64(i)*0.01)
	}
	for i := 0; i < 8; i++ {
		insert(fmt.Sprintf("gmem%02d", i), "_global", cats[i%len(cats)],
			strings.Repeat(fmt.Sprintf("Global row %02d content. ", i), 40), 0.8-float64(i)*0.01)
	}
	// Titles and descriptions past their own bounds (120 and 200 bytes), so the
	// block spends the bound and not the seed.
	for i := 0; i < 4; i++ {
		exec(`INSERT INTO tasks (id, project_id, title, description, status, priority) VALUES (?, 'pband', ?, ?, 'pending', 1)`,
			fmt.Sprintf("task%02d", i), strings.Repeat("Task title words ", 20), strings.Repeat("Task description. ", 20))
	}
	for i := 0; i < 2; i++ {
		exec(`INSERT INTO decisions (id, project_id, title, decision, rationale, status) VALUES (?, 'pband', ?, ?, 'why', 'active')`,
			fmt.Sprintf("dec%02d", i), strings.Repeat("Decision title words ", 12), strings.Repeat("Decision body. ", 20))
	}
	return dbPath, projectPath
}

// bandFramings renders the fixture through the passive fit with the project
// name left unclamped. Ordinary session start clamps a long name before the fit
// (TestNormalSessionStartClampsLongProjectName), so the band is reached here
// only by handing the fit a frame directly.
func bandFramings(t *testing.T, dbPath, projectPath string) (block string, noCut, allCut int) {
	t.Helper()
	cfg := mustHookConfig(t)
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	projectID, project, _, _, learned, tasks, decisions, interactionCount, _ :=
		loadSessionContextFrom(dbPath, projectPath, cfg, func() time.Time { return now }, "", nil, "")
	db, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("OpenReadDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	frame := &sessionFrame{
		project: project, cwd: projectPath, learned: learned,
		tasks: tasks, decisions: decisions, interactionCount: interactionCount,
	}
	memories, globals, tally := loadSessionPassive(context.Background(), sessionStore(db), cfg, projectID, now, nil, "", frame)
	block = formatSessionContext(projectID, project, nil, memories, frame.learned, frame.tasks, frame.decisions, interactionCount, globals, tally, projectPath)

	render := func(tr *assemble.Trace) int {
		return len(formatSessionContext(projectID, project, nil, nil, frame.learned, frame.tasks, frame.decisions, interactionCount, nil,
			sessionTally{
				project: assemble.CountsFor(tr, projectID, 0),
				globals: assemble.CountsFor(tr, memory.GlobalProjectID, 0),
			}, projectPath))
	}
	noCut = render(&assemble.Trace{})

	cut := &assemble.Trace{}
	for range memories {
		cut.Decisions = append(cut.Decisions, assemble.Decision{ProjectID: projectID, Stage: responseFitStage})
	}
	for range globals {
		cut.Decisions = append(cut.Decisions, assemble.Decision{ProjectID: memory.GlobalProjectID, Stage: responseFitStage})
	}
	allCut = render(cut)
	return block, noCut, allCut
}

// bandFramingMargin is how close to the host limit the band fixture's framing has
// to sit: the count line a cut adds, and the heading it earns, are longer than
// this, so a framing this close crosses the limit the moment a single row is cut
// — which is the whole of the band the fit pass has to decide about.
const bandFramingMargin = 300

func seedFitBandStoreNoShrinkableFraming(t *testing.T) (string, string) {
	t.Helper()
	// Same shape as the band fixture but with no learned/tasks/decisions, so the
	// give-way path cannot shrink framing. The longer name compensates so the
	// all-cut framing still lands in the #987 band.
	dbPath, projectPath := seedFitBandStoreWith(t, 4520, false)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close() //nolint:errcheck
	for _, q := range []string{
		`DELETE FROM ghost_state WHERE project_id = 'pband'`,
		`DELETE FROM tasks WHERE project_id = 'pband'`,
		`DELETE FROM decisions WHERE project_id = 'pband'`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	return dbPath, projectPath
}

// TestSessionStartFitPassDecidesTheCeilingOnce is the band edge of issue #987.
func TestSessionStartFitPassDecidesTheCeilingOnce(t *testing.T) {
	dbPath, projectPath := seedFitBandStoreNoShrinkableFraming(t)
	block, noCut, allCut := bandFramings(t, dbPath, projectPath)
	t.Logf("framing %d bytes uncut, %d with every row cut, block %d bytes", noCut, allCut, len(block))

	// The fixture, not the behaviour: a framing outside the band tests nothing.
	// The uncut framing has to be UNDER the limit (or the pass would never have
	// started cutting, and the bug could not reproduce) and within a few hundred
	// bytes of it, and the all-cut framing has to be OVER it (or cutting could
	// have helped and the rows should have gone). No shrinkable framing exists,
	// so give-way cannot change the ceiling decision.
	if noCut < SessionHostLimit-bandFramingMargin || noCut >= SessionHostLimit {
		t.Fatalf("fixture framing is %d bytes uncut, want within %d of the %d host limit: the band is the case under test",
			noCut, bandFramingMargin, SessionHostLimit)
	}
	if allCut < SessionHostLimit {
		t.Fatalf("fixture framing is %d bytes with every row cut, want at or over the %d host limit: cutting cannot "+
			"reach the cap, so this block must keep its rows", allCut, SessionHostLimit)
	}
	if len(block) <= sessionStartByteCap {
		t.Fatalf("fixture block is %d bytes, not over the %d cap — the cap has to bind for the band to be reached",
			len(block), sessionStartByteCap)
	}

	// Either the block fits the cap, or nothing was cut for it. A block over the
	// cap whose count line claims a size cut is the bug: the cut was recorded as
	// having kept the block under a limit it is over either way.
	if strings.Contains(block, "cut to keep this block under the host's output limit") {
		t.Errorf("the block is %d bytes with rows cut for size, and the framing alone is %d — cutting cannot "+
			"reach the %d cap, so those rows were cut for nothing:\n%s", len(block), noCut, sessionStartByteCap, block)
	}

	// The record half: a cut that did not keep the block under the limit is
	// written to the retrieval record as a row this session was not delivered,
	// which the audit then reads as a memory the agent never saw.
	cuts := recordedResponseFitCuts(t, dbPath)
	if cuts != 0 {
		t.Errorf("retrieval record holds %d response_fit cuts, want 0: the framing (%d) cannot reach the cap, "+
			"so no row was cut for size", cuts, noCut)
	}
}

// recordedResponseFitCuts counts the rows the session-start retrieval recorded
// as cut by the response-fit pass. It reads the record the hook wrote into the
// fixture's own store, so it is the audit's own view of the same run.
func recordedResponseFitCuts(t *testing.T, dbPath string) int {
	t.Helper()
	db, err := memory.OpenReadDB(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close() //nolint:errcheck
	var verdicts string
	if err := db.QueryRow(`SELECT verdicts FROM retrieval_record WHERE source = 'session_start' ORDER BY rowid DESC LIMIT 1`).Scan(&verdicts); err != nil {
		t.Fatalf("read record: %v", err)
	}
	var rows []struct {
		ID    string `json:"id"`
		Kept  bool   `json:"kept"`
		Stage string `json:"stage"`
	}
	if err := json.Unmarshal([]byte(verdicts), &rows); err != nil {
		t.Fatalf("decode verdicts %q: %v", verdicts, err)
	}
	cuts := 0
	for _, r := range rows {
		if !r.Kept && r.Stage == responseFitStage {
			cuts++
		}
	}
	return cuts
}

// TestSessionStartFitPassStaysUnderTheHostLimitWithPinnedRows sweeps the framing
// across the band with every row pinned. A pinned row the byte cap removes adds
// its own clause to the count line, so the ceiling has to be judged against a
// framing that carries it: otherwise rows are cut and the block still exceeds the
// host limit. The count line must also not blame a size cut on the row cap.
func TestSessionStartFitPassStaysUnderTheHostLimitWithPinnedRows(t *testing.T) {
	const sizeCut = "cut to keep this block under the host's output limit"
	pinnedCuts := 0
	for nameBytes := 2500; nameBytes <= 3200; nameBytes += 25 {
		dbPath, projectPath := seedFitBandStoreWith(t, nameBytes, true)
		block, _, _ := bandFramings(t, dbPath, projectPath)
		if !strings.Contains(block, sizeCut) {
			continue
		}
		if len(block) > SessionHostLimit {
			t.Errorf("name of %d bytes: the block is %d bytes with rows cut for size, over the %d host limit",
				nameBytes, len(block), SessionHostLimit)
		}
		if strings.Contains(block, "pinned memories cut") {
			pinnedCuts++
		}
		if strings.Contains(block, "the pinned rows alone exceed the cap") {
			t.Errorf("name of %d bytes: the count line says the pinned rows alone exceed the cap, but they were cut for size",
				nameBytes)
		}
	}
	if pinnedCuts == 0 {
		t.Fatal("no case in the sweep cut a pinned row for size, so the fixture tests nothing")
	}
}
