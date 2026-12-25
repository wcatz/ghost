package mcpinit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/hostevent"
	"github.com/wcatz/ghost/internal/memory"
)

const compactSaveLineEnd = "never a key or token value."

// largeCompactStore is a store with every block section filled, a project name
// of nameBytes and a handoff larger than its share. It returns the database,
// every memory id and the stored handoff.
func largeCompactStore(t *testing.T, nameBytes int) (*sql.DB, string, []string, string) {
	t.Helper()
	dbPath := compactTestDB(t)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE projects SET name = ? WHERE id = 'p1'`, strings.Repeat("p", nameBytes))
	exec(`INSERT INTO ghost_state (project_id, learned_context) VALUES ('p1', ?)
		ON CONFLICT(project_id) DO UPDATE SET learned_context = excluded.learned_context`, strings.Repeat("l", 1000))
	for i := 0; i < 5; i++ {
		exec(`INSERT INTO tasks (project_id, title) VALUES ('p1', ?)`, fmt.Sprintf("task %d %s", i, strings.Repeat("t", 100)))
	}
	for i := 0; i < 3; i++ {
		exec(`INSERT INTO decisions (project_id, title, decision, rationale) VALUES ('p1', ?, ?, 'r')`,
			fmt.Sprintf("decision %d", i), strings.Repeat("d", 200))
	}
	for i := 0; i < 9; i++ {
		content := fmt.Sprintf("memory %d %s", i, strings.Repeat("x", 500))
		if _, err := testStore(db).Create(context.Background(), "p1", memory.Memory{Category: "fact", Content: content, Source: "manual"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query(`SELECT id FROM memories`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	var handoff strings.Builder
	handoff.WriteString("**Handoff from the session before compaction:**\n")
	for handoff.Len() < 3000 {
		handoff.WriteString("- Current task: «task " + strings.Repeat("h", 100) + "»\n")
	}
	saveTestHandoff(t, dbPath, "s2", handoff.String())
	return db, dbPath, ids, handoff.String()
}

func runCompact(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s2", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	return out.String()
}

// checkBoundedCompact asserts what every compact output must keep: the host
// limit, the whole handoff share, closed data blocks, a whole last line, and
// delivery and retrieval records that name only printed rows.
func checkBoundedCompact(t *testing.T, db *sql.DB, got, handoff string, ids []string) {
	t.Helper()
	if len(got) > SessionHostLimit {
		t.Errorf("output of %d bytes exceeds the %d-byte host limit", len(got), SessionHostLimit)
	}
	if want := boundedHandoff(handoff, handoffByteCap); !strings.HasPrefix(got, want) {
		t.Errorf("the handoff lost part of its %d-byte share", len(want))
	}
	if o, c := strings.Count(got, "«"), strings.Count(got, "»"); o != c {
		t.Errorf("unbalanced data delimiters: %d open, %d closed", o, c)
	}
	if !strings.HasSuffix(got, compactSaveLineEnd) {
		t.Errorf("output does not end on its closing line: %q", got[max(0, len(got)-80):])
	}

	marker, err := os.ReadFile(momentMarkerPath("s2"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if strings.Contains(string(marker), id) && !strings.Contains(got, id) {
			t.Errorf("memory %s is recorded as delivered but is not in the output", id)
		}
	}

	var raw string
	if err := db.QueryRow(`SELECT verdicts FROM retrieval_record WHERE session_id = 's2' ORDER BY rowid DESC LIMIT 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var verdicts []memory.RowVerdict
	if err := json.Unmarshal([]byte(raw), &verdicts); err != nil {
		t.Fatal(err)
	}
	for _, v := range verdicts {
		if v.Kept && !strings.Contains(got, v.ID) {
			t.Errorf("memory %s is recorded as rendered but is not in the output", v.ID)
		}
	}
}

// Name lengths run from the reported 1800 bytes through the sizes where the
// block alone lands just under and over the host limit.
func TestCompactSessionStartStaysBoundedAcrossProjectNameSizes(t *testing.T) {
	for _, n := range []int{1800, 2600, 3300, 3500, 3900, 3950, 3985, 4000, 4010, 6000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			db, _, ids, handoff := largeCompactStore(t, n)
			got := runCompact(t)
			checkBoundedCompact(t, db, got, handoff, ids)
			for _, want := range []string{"\nUse project_id: p1 for all ghost_* tool calls.\n", "**Summary:**", "**Open Tasks:**", "**Recent Decisions:**", "**Memories ("} {
				if !strings.Contains(got, want) {
					t.Errorf("output is missing %q", want)
				}
			}
			printed := 0
			for _, id := range ids {
				if strings.Contains(got, id) {
					printed++
				}
			}
			if printed == 0 {
				t.Error("no memory row survived beside the handoff")
			}
		})
	}
}

// Sections that cannot fit beside the handoff are dropped whole, with a notice.
func TestCompactSessionStartOmitsWholeSectionsThatCannotFit(t *testing.T) {
	db, _, ids, handoff := largeCompactStore(t, 2)
	if _, err := db.Exec(`UPDATE tasks SET id = id || ?`, strings.Repeat("i", 2000)); err != nil {
		t.Fatal(err)
	}
	got := runCompact(t)
	checkBoundedCompact(t, db, got, handoff, ids)
	if strings.Contains(got, "**Open Tasks:**") {
		t.Error("the oversized task section was kept")
	}
	if !strings.Contains(got, "Open Tasks omitted to keep this block under the host's output limit") {
		t.Errorf("nothing says the tasks were omitted:\n%s", got)
	}
}

// Each omitted section's notice names a surface that can actually return it.
func TestFramingCutNoticeNamesTheSectionSurface(t *testing.T) {
	cases := []struct{ section, want string }{
		{"Summary", "ghost_project_context"},
		{"Recent Decisions", "ghost_decisions_list"},
		{"Open Tasks", "ghost_task_list"},
	}
	for _, tc := range cases {
		notice := framingCut{omitted: []string{tc.section}}.notice()
		if !strings.Contains(notice, tc.want) {
			t.Errorf("notice for %s is %q, want it to name %s", tc.section, notice, tc.want)
		}
	}
}

// A short stored name withheld by the token guard still prints the project_id
// handle, so an over-long handle must be clamped like an oversized name.
func TestCompactSessionStartClampsALongHandleWhenTheStoredNameIsWithheld(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 32)
	if len(token) != 36 {
		t.Fatalf("fixture token is %d bytes, want 36", len(token))
	}
	for _, idLen := range []int{3000, 8000} {
		t.Run(fmt.Sprint(idLen), func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("EvalSymlinks: %v", err)
			}
			dataHome := t.TempDir()
			t.Setenv("XDG_DATA_HOME", dataHome)
			if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
				t.Fatalf("mkdir data dir: %v", err)
			}
			db, err := memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
			if err != nil {
				t.Fatalf("OpenDB: %v", err)
			}
			t.Cleanup(func() { _ = db.Close() })
			longID := strings.Repeat("i", idLen)
			insertProject(t, db, longID, dir, token)
			var handoff strings.Builder
			handoff.WriteString("**Handoff from the session before compaction:**\n")
			for handoff.Len() < 3000 {
				handoff.WriteString("- Current task: «work»\n")
			}
			if err := testStore(db).SaveHandoff(context.Background(), memory.SessionHandoff{
				ProjectID: longID, SessionID: "s1", Content: handoff.String(),
			}); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			runCompactSessionStart(sessionStartInput{SessionID: "s1", CWD: dir, Source: "compact"}, hostevent.SourceClaudeCode, &out)
			got := out.String()
			if len(got) > SessionHostLimit {
				t.Errorf("compact session-start output of %d bytes exceeds the %d-byte host limit", len(got), SessionHostLimit)
			}
			if strings.Contains(got, longID) {
				t.Errorf("compact session-start output printed the %d-byte project id", idLen)
			}
			if !strings.Contains(got, "\nUse project_id: "+dir+" for all ghost_* tool calls.\n") &&
				!strings.Contains(got, "\nUse project_id: \""+dir+"\" for all ghost_* tool calls.\n") {
				t.Errorf("compact session-start output does not use the clamped directory handle:\n%s", got)
			}
		})
	}
}

func TestClampedNameWithNoShortHandleSaysSo(t *testing.T) {
	long := strings.Repeat("p", 3000)
	got := formatSessionContext(long, long, nil, nil, "", nil, nil, 0, nil, sessionTally{cut: framingCut{clampName: true}}, "")
	if !strings.Contains(got, sessionProjectArgTooLong) {
		t.Errorf("no explanation for the missing project_id:\n%s", got)
	}
	if len(got) > 2000 {
		t.Errorf("clamped framing is %d bytes", len(got))
	}
}

// TestCompactSessionStartIssue2296Fixture is the issue's fixture: 10 memories,
// a 2600-byte project name, 1000 bytes of learned context and a 3000-byte
// handoff. The compact session-start output must stay within the host's
// 10,000-byte output limit.
func TestCompactSessionStartIssue2296Fixture(t *testing.T) {
	dbPath := compactTestDB(t)
	db, err := memory.OpenDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Project name padded to 2600 bytes.
	name := strings.Repeat("p", 2600)
	if _, err := db.Exec(`UPDATE projects SET name = ? WHERE id = 'p1'`, name); err != nil {
		t.Fatal(err)
	}
	// Learned context of 1000 bytes.
	if _, err := db.Exec(`UPDATE ghost_state SET learned_context = ? WHERE project_id = 'p1'`, strings.Repeat("l", 1000)); err != nil {
		t.Fatal(err)
	}
	// compactTestDB adds one memory; add nine more so the fixture has 10.
	ctx := context.Background()
	for i := 0; i < 9; i++ {
		content := fmt.Sprintf("memory %d %s", i, strings.Repeat("x", 500))
		if _, err := testStore(db).Create(ctx, "p1", memory.Memory{Category: "fact", Content: content, Source: "manual"}); err != nil {
			t.Fatal(err)
		}
	}

	// Save a 3000-byte handoff.
	var handoff strings.Builder
	handoff.WriteString("**Handoff from the session before compaction:**\n")
	for i := 0; len(handoff.String()) < 3000; i++ {
		handoff.WriteString("- Current task: «task " + strings.Repeat("x", 100) + "»\n")
	}
	saveTestHandoff(t, dbPath, "s2", handoff.String())

	var out strings.Builder
	runCompactSessionStart(sessionStartInput{SessionID: "s2", CWD: "p1", Source: "compact"}, hostevent.SourceClaudeCode, &out)
	got := out.String()
	t.Logf("Output length: %d bytes", len(got))
	if len(got) > SessionHostLimit {
		t.Errorf("compact session-start output of %d bytes exceeds the %d-byte host limit", len(got), SessionHostLimit)
	}
}
