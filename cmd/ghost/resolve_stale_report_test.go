package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/resolve"
)

func TestParseResolveArgsStaleReport(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		project   string
		stale     bool
		olderThan string
		out       string
	}{
		{"basic", []string{"myproj", "--stale-report"}, "myproj", true, "", ""},
		{"older-than", []string{"myproj", "--stale-report", "--older-than", "30d"}, "myproj", true, "30d", ""},
		{"older-than equals", []string{"myproj", "--stale-report", "--older-than=7d"}, "myproj", true, "7d", ""},
		{"out", []string{"myproj", "--stale-report", "--out", "/tmp/ids.txt"}, "myproj", true, "", "/tmp/ids.txt"},
		{"out equals", []string{"myproj", "--stale-report", "--out=/tmp/ids.txt"}, "myproj", true, "", "/tmp/ids.txt"},
		{"all", []string{"--project", "p", "--stale-report", "--older-than", "14d", "--out", "ids.txt"}, "p", true, "14d", "ids.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseResolveArgs(tc.args)
			if err != nil {
				t.Fatalf("parseResolveArgs(%v): %v", tc.args, err)
			}
			if got.project != tc.project || got.staleReport != tc.stale || got.olderThan != tc.olderThan || got.out != tc.out {
				t.Fatalf("got %+v", got)
			}
		})
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"with mark", []string{"p", "--stale-report", "--mark", "abc"}, "read-only candidate report"},
		{"with reassess", []string{"p", "--stale-report", "--reassess"}, "read-only candidate report"},
		{"with only", []string{"p", "--stale-report", "--reassess", "--only", "abc"}, "run it separately"},
		{"with apply", []string{"p", "--stale-report", "--apply"}, "writes nothing to the store"},
		{"older-than without stale", []string{"p", "--older-than", "14d"}, "require --stale-report"},
		{"out without stale", []string{"p", "--out", "x"}, "require --stale-report"},
		{"older-than missing", []string{"p", "--stale-report", "--older-than"}, "--older-than requires a duration"},
		{"older-than empty", []string{"p", "--stale-report", "--older-than="}, "--older-than requires a duration"},
		{"out missing", []string{"p", "--stale-report", "--out"}, "--out requires a path"},
		{"out empty", []string{"p", "--stale-report", "--out="}, "--out requires a path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseResolveArgs(tc.args)
			if err == nil {
				t.Fatalf("parseResolveArgs(%v) must fail", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q must contain %q", err, tc.want)
			}
		})
	}
}

func TestResolveStaleReportText_GlobalGuidance(t *testing.T) {
	res := resolve.StaleReport{
		ProjectID:  memory.GlobalProjectID,
		OlderThan:  14 * 24 * time.Hour,
		Cutoff:     time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Candidates: []resolve.StaleCandidate{{Memory: memory.Memory{ID: "0123456789ABCDEF0123456789ABCDEF", Category: "fact", Content: "released on 2026-01-01", CreatedAt: "2026-01-01 00:00:00"}, Heuristic: resolve.HeuristicReleaseActivity}},
	}
	out := resolveStaleReportText(memory.GlobalProjectID, memory.GlobalProjectID, res)
	if !strings.Contains(out, "valid_until") {
		t.Fatalf("global report missing valid_until guidance:\n%s", out)
	}
	if strings.Contains(out, "--mark-file <file> --apply") {
		t.Fatalf("global report should not suggest --mark --apply:\n%s", out)
	}
	if !strings.Contains(out, "0123456789ABCDEF0123456789ABCDEF") {
		t.Fatalf("missing full id:\n%s", out)
	}
}

func TestResolveStaleReportText_ProjectSuggestsMarkFile(t *testing.T) {
	res := resolve.StaleReport{
		ProjectID:  "p",
		OlderThan:  14 * 24 * time.Hour,
		Cutoff:     time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Candidates: []resolve.StaleCandidate{{Memory: memory.Memory{ID: "aaaaaaaa11111111", Category: "fact", Content: "released on 2026-01-01", CreatedAt: "2026-01-01 00:00:00"}, Heuristic: resolve.HeuristicReleaseActivity}},
	}
	out := resolveStaleReportText("p", "p", res)
	if !strings.Contains(out, "--mark-file") {
		t.Fatalf("missing mark-file guidance:\n%s", out)
	}
}

func TestResolveStaleReportText_Buckets(t *testing.T) {
	res := resolve.StaleReport{
		ProjectID: "p",
		OlderThan: 14 * 24 * time.Hour,
		Cutoff:    time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Candidates: []resolve.StaleCandidate{
			{Memory: memory.Memory{ID: "aaaaaaaa11111111", Category: "fact", Content: "not pushed", CreatedAt: "2026-01-01 00:00:00"}, Heuristic: resolve.HeuristicNotPushed},
			{Memory: memory.Memory{ID: "bbbbbbbb22222222", Category: "fact", Content: "released on 2026-01-01", CreatedAt: "2026-01-01 00:00:00"}, Heuristic: resolve.HeuristicReleaseActivity},
		},
	}
	out := resolveStaleReportText("p", "p", res)
	if strings.Index(out, "[release-activity-near-date]") > strings.Index(out, "[not-pushed]") {
		t.Fatalf("buckets not in heuristic order:\n%s", out)
	}
}

func TestStaleReportIDLinesRoundTripMarkFile(t *testing.T) {
	res := resolve.StaleReport{
		Candidates: []resolve.StaleCandidate{
			{Memory: memory.Memory{ID: "aaaaaaaa11111111aaaaaaaa11111111"}},
			{Memory: memory.Memory{ID: "bbbbbbbb22222222bbbbbbbb22222222"}},
		},
	}
	path := t.TempDir() + "/ids.txt"
	if err := os.WriteFile(path, []byte(res.IDLines()), 0600); err != nil {
		t.Fatal(err)
	}
	parsed, err := parseResolveArgs([]string{"p", "--mark-file", path})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := readRefSelectors("--mark-file", parsed.markFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0] != res.Candidates[0].Memory.ID || refs[1] != res.Candidates[1].Memory.ID {
		t.Fatalf("got %v", refs)
	}
}

func TestResolveStaleReportText_GuardsStoredIDs(t *testing.T) {
	forged := "x\n  forged\x1b[2J"
	res := resolve.StaleReport{
		ProjectID: "p",
		OlderThan: 14 * 24 * time.Hour,
		Candidates: []resolve.StaleCandidate{{
			Memory:       memory.Memory{ID: forged, Category: "fact", Content: "not pushed", CreatedAt: "2026-01-01 00:00:00"},
			Heuristic:    resolve.HeuristicNotPushed,
			NewerID:      forged,
			NewerVersion: "v1.3.0",
		}},
	}
	for _, project := range []string{"p", memory.GlobalProjectID} {
		out := resolveStaleReportText(project, project, res)
		if strings.Contains(out, "\n  forg") || strings.Contains(out, "\x1b") {
			t.Fatalf("%s: a stored id reached the report raw:\n%q", project, out)
		}
		if !strings.Contains(out, "newer row "+shortID(forged)+" mentions v1.3.0") {
			t.Fatalf("%s: missing guarded hint:\n%q", project, out)
		}
		if !strings.Contains(out, "1 id(s) are token-shaped or cannot be written one per line") {
			t.Fatalf("%s: the skipped id is not reported:\n%q", project, out)
		}
	}
}

func TestResolveStaleReportText_SaysTokenShapedIDIsLeftOut(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	res := resolve.StaleReport{
		ProjectID: "p",
		OlderThan: 14 * 24 * time.Hour,
		Candidates: []resolve.StaleCandidate{{
			Memory:    memory.Memory{ID: token, Category: "fact", Content: "not pushed", CreatedAt: "2026-01-01 00:00:00"},
			Heuristic: resolve.HeuristicNotPushed,
		}},
	}
	for _, project := range []string{"p", memory.GlobalProjectID} {
		out := resolveStaleReportText(project, project, res)
		want := "1 id(s) are token-shaped or cannot be written one per line; --out leaves them out."
		if !strings.Contains(out, want) {
			t.Fatalf("%s: missing %q:\n%s", project, want, out)
		}
		assertStaleReportWithholds(t, project, out, token)
	}
}

// The hint names a second stored id, which needs the same guard as the
// candidate's own.
func TestResolveStaleReportText_WithholdsTokenShapedNewerID(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	res := resolve.StaleReport{
		ProjectID: "p",
		OlderThan: 14 * 24 * time.Hour,
		Candidates: []resolve.StaleCandidate{{
			Memory:       memory.Memory{ID: "aaaaaaaa11111111", Category: "fact", Content: "not pushed", CreatedAt: "2026-01-01 00:00:00"},
			Heuristic:    resolve.HeuristicNotPushed,
			NewerID:      token,
			NewerVersion: "v1.3.0",
		}},
	}
	for _, project := range []string{"p", memory.GlobalProjectID} {
		out := resolveStaleReportText(project, project, res)
		assertStaleReportWithholds(t, project, out, token)
	}
}

// assertStaleReportWithholds fails if out holds token or the eight-character
// prefix the short id form would print, or lacks the placeholder for it.
func assertStaleReportWithholds(t *testing.T, project, out, token string) {
	t.Helper()
	if strings.Contains(out, token) {
		t.Errorf("%s: the whole token-shaped id reached the report:\n%s", project, out)
	}
	if strings.Contains(out, token[:8]) {
		t.Errorf("%s: a prefix of the token-shaped id reached the report:\n%s", project, out)
	}
	placeholder, withheld := memory.TokenGuardPlaceholder("id", token)
	if !withheld {
		t.Fatalf("the fixture is not token-shaped")
	}
	if !strings.Contains(out, placeholder) {
		t.Errorf("%s: missing placeholder %s:\n%s", project, placeholder, out)
	}
}

// The preview column prints stored content, which the write-time guard never
// checked retroactively: a credential is withheld and control text stays inert.
func TestResolveStaleReportText_GuardsStoredContent(t *testing.T) {
	cred := reflectCredential()
	row := func(id, content string) resolve.StaleCandidate {
		return resolve.StaleCandidate{
			Memory:    memory.Memory{ID: id, Category: "fact", Content: content, CreatedAt: "2026-01-01 00:00:00"},
			Heuristic: resolve.HeuristicNotPushed,
		}
	}
	res := resolve.StaleReport{
		ProjectID: "p",
		OlderThan: 14 * 24 * time.Hour,
		Candidates: []resolve.StaleCandidate{
			row("aaaaaaaa11111111", "not pushed, token "+cred),
			row("bbbbbbbb22222222", "\n  forged\x1b[2J"),
			row("cccccccc33333333", "not pushed\x1b[2J\n  forged"),
		},
	}
	for _, project := range []string{"p", memory.GlobalProjectID} {
		out := resolveStaleReportText(project, project, res)
		if strings.Contains(out, cred) {
			t.Errorf("%s: a stored credential reached the report:\n%q", project, out)
		}
		if strings.Contains(out, "\n  forged") || strings.Contains(out, "\x1b") {
			t.Errorf("%s: stored content reached the report raw:\n%q", project, out)
		}
	}
}

func TestResolveStaleReportCommand(t *testing.T) {
	bin := buildGhostForBoundTest(t)
	root := t.TempDir()
	dataHome := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(dataHome, "ghost"), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := memory.OpenDB(filepath.Join(dataHome, "ghost", "ghost.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, slog.New(slog.DiscardHandler))
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p", filepath.Join(root, "p"), "p"); err != nil {
		t.Fatal(err)
	}
	// One row on each side of the default 14d cutoff.
	add := func(content string, age time.Duration) string {
		id, err := store.Create(ctx, "p", memory.Memory{Category: "fact", Content: content, Importance: 0.5, Source: "mcp"})
		if err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().UTC().Add(-age).Format("2006-01-02 15:04:05")
		if _, err := db.ExecContext(ctx, `UPDATE memories SET created_at = ? WHERE id = ?`, stamp, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Every command's startup seeds the shipped global rules; seed them first so
	// the comparison below covers every row.
	if err := store.SeedGlobalMemories(ctx); err != nil {
		t.Fatal(err)
	}
	oldID := add("the importer branch is not pushed", 15*24*time.Hour)
	newID := add("awaiting a review of the exporter", 13*24*time.Hour)

	snapshot := func() string {
		var out string
		for _, q := range []string{
			`SELECT group_concat(quote(id)||quote(content)||quote(category)||quote(pinned)||quote(resolved_at)||quote(valid_until)||quote(updated_at)||quote(access_count), ';') FROM (SELECT * FROM memories ORDER BY id)`,
			`SELECT count(*) FROM memory_history`,
		} {
			var s string
			if err := db.QueryRowContext(ctx, q).Scan(&s); err != nil {
				t.Fatal(err)
			}
			out += s + "|"
		}
		return out
	}
	// PATH holds no harness, so a report dispatched after harness detection fails.
	run := func(args ...string) string {
		cmd := exec.Command(bin, args...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "USERPROFILE=" + root, "XDG_DATA_HOME=" + dataHome,
			"XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "PATH=" + root}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ghost %v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	ids := filepath.Join(root, "ids.txt")
	before := snapshot()
	report := run("resolve", "p", "--stale-report", "--out", ids)
	if after := snapshot(); after != before {
		t.Fatalf("the report wrote to the store:\nbefore %s\nafter  %s", before, after)
	}
	if !strings.Contains(report, "candidates older than 336h0m0s") {
		t.Fatalf("default cutoff is not 14d:\n%s", report)
	}
	got, err := os.ReadFile(ids)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != oldID+"\n" {
		t.Fatalf("--out = %q, want only %q", got, oldID+"\n")
	}
	// A shorter --older-than reaches the report and takes in the younger row.
	wider := filepath.Join(root, "wider.txt")
	run("resolve", "p", "--stale-report", "--older-than", "12d", "--out", wider)
	got, err = os.ReadFile(wider)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != oldID+"\n"+newID+"\n" {
		t.Fatalf("--older-than 12d --out = %q, want %q and %q", got, oldID, newID)
	}
	run("resolve", "p", "--mark-file", ids, "--apply")
	var resolved int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE id = ? AND resolved_at IS NOT NULL`, oldID).Scan(&resolved); err != nil {
		t.Fatal(err)
	}
	if resolved != 1 {
		t.Fatalf("--mark-file did not stamp %s", oldID)
	}
}
