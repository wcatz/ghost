package resolve

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

type staleStore struct {
	memories []memory.Memory
}

func (s *staleStore) StaleReportCandidates(_ context.Context, projectID string) ([]memory.Memory, error) {
	var out []memory.Memory
	for _, m := range s.memories {
		if m.ProjectID == projectID || projectID == "" {
			out = append(out, m)
		}
	}
	return out, nil
}

func staleMem(id, project, category, content, createdAt string, opts ...func(*memory.Memory)) memory.Memory {
	m := memory.Memory{
		ID:         id,
		ProjectID:  project,
		Category:   category,
		Content:    content,
		Importance: 0.5,
		Source:     "mcp",
		CreatedAt:  createdAt,
		UpdatedAt:  createdAt,
		Retention:  memory.RetentionProject,
	}
	for _, o := range opts {
		o(&m)
	}
	return m
}

func pinned() func(*memory.Memory) { return func(m *memory.Memory) { m.Pinned = true } }
func persistent() func(*memory.Memory) {
	return func(m *memory.Memory) { m.Retention = memory.RetentionPersistent }
}
func resolved(at string) func(*memory.Memory) {
	return func(m *memory.Memory) { m.ResolvedAt = &at }
}

func validUntil(at string) func(*memory.Memory) {
	return func(m *memory.Memory) { m.ValidUntil = &at }
}

func TestStaleReport_HeuristicBuckets(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := "2026-01-01 00:00:00"
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-rel-1", "p", "fact", "v2.1.0 released on 2026-01-15", old),
		staleMem("id-pr-1", "p", "fact", "PR #42 opened and merged 2026-01-10", old),
		staleMem("id-asof-1", "p", "fact", "As of 2026-01-01 the fleet is on build 99", old),
		staleMem("id-push-1", "p", "fact", "committed locally, not pushed", old),
		staleMem("id-await-1", "p", "fact", "awaiting review from the team", old),
		staleMem("id-prog-1", "p", "fact", "migration is in progress", old),
		staleMem("id-none-1", "p", "fact", "the database uses WAL mode", old),
		// Ordinary words that begin like a month name are not dates.
		staleMem("id-none-2", "p", "fact", "merged rows keep 3 separate links", old),
		staleMem("id-none-3", "p", "fact", "deploy needs maybe 2 retries", old),
		staleMem("id-none-4", "p", "fact", "the release script tagged 4 marked entries", old),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 14*24*time.Hour, now)
	if err != nil {
		t.Fatalf("RunStaleReport: %v", err)
	}
	if len(res.Candidates) != 6 {
		t.Fatalf("got %d candidates, want 6: %+v", len(res.Candidates), res.Candidates)
	}
	buckets := map[string]int{}
	for _, c := range res.Candidates {
		buckets[c.Heuristic]++
	}
	for _, want := range []string{
		HeuristicReleaseActivity,
		HeuristicAsOfDate,
		HeuristicNotPushed,
		HeuristicAwaiting,
		HeuristicInProgress,
	} {
		if buckets[want] == 0 {
			t.Errorf("missing bucket %q; got %v", want, buckets)
		}
	}
}

func TestStaleReport_Exclusions(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := "2026-01-01 00:00:00"
	at := "2026-02-01 00:00:00"
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-ok", "p", "fact", "v1 released on 2026-01-01", old),
		staleMem("id-pin", "p", "fact", "v1 released on 2026-01-01", old, pinned()),
		staleMem("id-pers", "p", "fact", "v1 released on 2026-01-01", old, persistent()),
		staleMem("id-pref", "p", "preference", "v1 released on 2026-01-01", old),
		staleMem("id-conv", "p", "convention", "v1 released on 2026-01-01", old),
		staleMem("id-res", "p", "fact", "v1 released on 2026-01-01", old, resolved(at)),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 14*24*time.Hour, now)
	if err != nil {
		t.Fatalf("RunStaleReport: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Memory.ID != "id-ok" {
		t.Fatalf("got %+v, want only id-ok", res.Candidates)
	}
}

func TestStaleReport_Cutoff(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-old", "p", "fact", "merged 2026-01-01", "2026-01-01 00:00:00"),
		staleMem("id-new", "p", "fact", "merged 2026-04-20", "2026-04-20 00:00:00"),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 14*24*time.Hour, now)
	if err != nil {
		t.Fatalf("RunStaleReport: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Memory.ID != "id-old" {
		t.Fatalf("got %+v, want only id-old", res.Candidates)
	}
}

func TestStaleReport_IDsFeedMark(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, markLogger())
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p", "/tmp/p", "p"); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"released on 2026-01-01", "committed locally, not pushed"} {
		id, err := store.Create(ctx, "p", memory.Memory{Category: "fact", Content: content, Importance: 0.5, Source: "mcp"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE memories SET created_at = '2026-01-01 00:00:00' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
	res, err := RunStaleReport(ctx, store, "p", 14*24*time.Hour, time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("RunStaleReport: %v", err)
	}
	marked, err := Mark(ctx, store, MarkRequest{ProjectID: "p", Refs: strings.Fields(res.IDLines())}, markLogger())
	if err != nil {
		t.Fatalf("Mark: %v", err)
	}
	if marked.Resolved != 2 {
		t.Fatalf("Mark resolved %d refs, want 2", marked.Resolved)
	}
}

func TestStaleReport_IDLinesSkipsUnwritableIDs(t *testing.T) {
	var res StaleReport
	for _, id := range []string{"AAAA1111", "x\nforged", "has space", "#comment", "", "BBBB2222"} {
		res.Candidates = append(res.Candidates, StaleCandidate{Memory: memory.Memory{ID: id}})
	}
	if got, want := res.IDLines(), "AAAA1111\nBBBB2222\n"; got != want {
		t.Fatalf("IDLines = %q, want %q", got, want)
	}
	if got := res.Unwritable(); got != 4 {
		t.Fatalf("Unwritable = %d, want 4", got)
	}
}

// A token-shaped id fits on one line but stays out of the file.
func TestStaleReport_IDLinesSkipsTokenShapedID(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"
	if WritableID(token) {
		t.Fatal("WritableID accepted a token-shaped id")
	}
	var res StaleReport
	for _, id := range []string{"AAAA1111", token} {
		res.Candidates = append(res.Candidates, StaleCandidate{Memory: memory.Memory{ID: id}})
	}
	if got, want := res.IDLines(), "AAAA1111\n"; got != want {
		t.Fatalf("IDLines = %q, want %q", got, want)
	}
	if got := res.Unwritable(); got != 1 {
		t.Fatalf("Unwritable = %d, want 1", got)
	}
}

func TestParseOlderThan(t *testing.T) {
	d, err := ParseOlderThan("14d")
	if err != nil || d != 14*24*time.Hour {
		t.Fatalf("got %v %v", d, err)
	}
	d, err = ParseOlderThan("48h")
	if err != nil || d != 48*time.Hour {
		t.Fatalf("got %v %v", d, err)
	}
	if _, err := ParseOlderThan("-1d"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := ParseOlderThan(""); err == nil {
		t.Fatal("expected error")
	}
	// The largest whole number of days a time.Duration holds, and the first
	// values past it: one overflows negative, one wraps back to positive.
	if d, err := ParseOlderThan("106751d"); err != nil || d != 106751*24*time.Hour {
		t.Fatalf("106751d: got %v %v", d, err)
	}
	for _, in := range []string{"106752d", "200000d", "300000d"} {
		if d, err := ParseOlderThan(in); err == nil {
			t.Errorf("ParseOlderThan(%q) = %v, want an error", in, d)
		}
	}
}

func TestStaleReport_ExcludesRowsWithValidUntil(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := "2026-01-01 00:00:00"
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-ok", "p", "fact", "v1 released on 2026-01-01", old),
		staleMem("id-expired", "p", "fact", "v1 released on 2026-01-01", old, validUntil("2020-01-01 00:00:00")),
		staleMem("id-scheduled", "p", "fact", "v1 released on 2026-01-01", old, validUntil("2027-01-01 00:00:00")),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 14*24*time.Hour, now)
	if err != nil {
		t.Fatalf("RunStaleReport: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Memory.ID != "id-ok" {
		t.Fatalf("got %+v, want only id-ok", res.Candidates)
	}
}

func TestStaleReport_SupersessionHint(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := "2026-01-01 00:00:00"
	newer := "2026-03-01 00:00:00"
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-old", "p", "fact", "widget service released v1.2.0 on 2026-01-01", old),
		staleMem("id-newer", "p", "fact", "widget service released v1.3.0 on 2026-03-01", newer),
		staleMem("id-unrel", "p", "fact", "database migration released v9.0.0 on 2026-03-01", newer),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 14*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	var got *StaleCandidate
	for i := range res.Candidates {
		if res.Candidates[i].Memory.ID == "id-old" {
			got = &res.Candidates[i]
		}
	}
	if got == nil {
		t.Fatalf("missing id-old: %+v", res.Candidates)
	}
	if got.NewerID != "id-newer" || got.NewerVersion != "v1.3.0" {
		t.Fatalf("hint = %q %q, want id-newer v1.3.0", got.NewerID, got.NewerVersion)
	}
}

func TestStaleReport_SupersessionHintNotLater(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	old := "2026-01-01 00:00:00"
	newer := "2026-03-01 00:00:00"
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-old", "p", "fact", "widget service released v1.3.0 on 2026-01-01", old),
		staleMem("id-newer", "p", "fact", "widget service released v1.2.0 on 2026-03-01", newer),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 14*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range res.Candidates {
		if c.Memory.ID == "id-old" && c.NewerID != "" {
			t.Fatalf("unexpected hint: %+v", c)
		}
	}
}

func TestStoreStaleReportCandidates_ProjectScoped(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, markLogger())
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "a", "/tmp/a", "test-a"); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureProject(ctx, "b", "/tmp/b", "test-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, "a", memory.Memory{Category: "fact", Content: "in a", Importance: 0.5, Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, "b", memory.Memory{Category: "fact", Content: "in b", Importance: 0.5, Source: "mcp"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.StaleReportCandidates(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ProjectID != "a" {
		t.Fatalf("got %+v", got)
	}
}

func TestRunStaleReport_GlobalProject(t *testing.T) {
	db, err := memory.OpenDB(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, markLogger())
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, "/tmp/global", "global"); err != nil {
		t.Fatal(err)
	}
	id, err := store.Create(ctx, memory.GlobalProjectID, memory.Memory{Category: "fact", Content: "v1 released on 2020-01-01", Importance: 0.5, Source: "mcp", CreatedAt: "2020-01-01 00:00:00"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE memories SET created_at = '2020-01-01 00:00:00' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	res, err := RunStaleReport(ctx, store, memory.GlobalProjectID, 14*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("got %+v", res.Candidates)
	}
	projectID, _, err := store.ResolveProject(ctx, memory.GlobalProjectID)
	if err != nil || projectID != memory.GlobalProjectID {
		t.Fatalf("resolve global: %q %v", projectID, err)
	}
}

func TestStaleReport_SupersessionHintVersionShapes(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ name, older, newer, want string }{
		{"ip address", "gateway host awaiting reboot at 10.0.0.5", "gateway host moved to 192.168.1.9", ""},
		{"decimal", "gateway host awaiting reboot, load 1.5", "gateway host load now 2.5", ""},
		{"v two parts", "gateway host awaiting upgrade to v1.5", "gateway host upgraded to v2.5", "v2.5"},
		{"bare three parts", "gateway host awaiting upgrade to 1.2.3", "gateway host upgraded to 1.2.4", "1.2.4"},
		{"ip after version", "gateway host awaiting upgrade to 1.2.3", "gateway host upgraded to 1.2.4 at 10.0.0.5", "1.2.4"},
		{"year-first date", "gateway host awaiting upgrade to v1.2.0", "gateway host checked 2026.03.01", ""},
		{"year-last date", "gateway host awaiting upgrade to v1.2.0", "gateway host checked 15.01.2026", ""},
		{"date after newer version", "gateway host awaiting upgrade to 1.2.3", "gateway host upgraded to 1.2.4 on 2026.03.01", "1.2.4"},
		{"date after older version", "gateway host awaiting upgrade to 1.2.3 since 15.01.2026", "gateway host upgraded to 1.2.4", "1.2.4"},
		{"v year version", "gateway host awaiting upgrade to v2025.1.0", "gateway host upgraded to v2026.1.0", "v2026.1.0"},
		{"four-digit patch", "gateway host awaiting upgrade to 1.2.999", "gateway host upgraded to 1.2.1000", "1.2.1000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &staleStore{memories: []memory.Memory{
				staleMem("id-old", "p", "fact", tc.older, "2026-01-01 00:00:00"),
				staleMem("id-newer", "p", "fact", tc.newer, "2026-03-01 00:00:00"),
			}}
			res, err := RunStaleReport(context.Background(), store, "p", 90*24*time.Hour, now)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Candidates) != 1 {
				t.Fatalf("got %+v", res.Candidates)
			}
			if got := res.Candidates[0].NewerVersion; got != tc.want {
				t.Fatalf("NewerVersion = %q, want %q", got, tc.want)
			}
		})
	}
}

// Timestamps and ordinal days are dates too.
func TestMatchHeuristic_DateShapes(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"released at 2026-01-15T10:00:00Z", HeuristicReleaseActivity},
		{"released at 2026-01-15T10:00:00.123+02:00", HeuristicReleaseActivity},
		{"released at 2026-01-15t10:00", HeuristicReleaseActivity},
		{"as of 2026-01-15T10:00Z the fleet is on build 9", HeuristicAsOfDate},
		{"v2.0 released Jan 15th", HeuristicReleaseActivity},
		{"v2.0 released March 1st, 2026", HeuristicReleaseActivity},
		{"as of 2nd February the fleet is on build 9", HeuristicAsOfDate},
		{"as of 3rd Mar 2026 the fleet is on build 9", HeuristicAsOfDate},
		{"released Jan 15thousand", ""},
		{"released 2026-01-15Tango", ""},
	} {
		if h, _ := MatchHeuristic(tc.text); h != tc.want {
			t.Errorf("MatchHeuristic(%q) = %q, want %q", tc.text, h, tc.want)
		}
	}
}

// A note over 200 bytes matches the release bucket only when a verb is within
// 160 bytes of a date, on either side of it.
func TestMatchHeuristic_LongNoteWindow(t *testing.T) {
	pad := func(n int) string { return " " + strings.Repeat("x ", n/2) }
	for _, tc := range []struct {
		name, text string
		want       bool
	}{
		{"verb then date, far apart", "widget shipped" + pad(220) + "2026-01-15", false},
		{"date then verb, far apart", "2026-01-15" + pad(220) + "widget shipped", false},
		{"verb then date, near", "widget shipped" + pad(40) + "2026-01-15" + pad(220), true},
		{"date then verb, near", "2026-01-15" + pad(40) + "widget shipped" + pad(220), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if len(tc.text) <= 200 {
				t.Fatalf("text is %d bytes, want over 200", len(tc.text))
			}
			h, ok := MatchHeuristic(tc.text)
			if ok != tc.want || (ok && h != HeuristicReleaseActivity) {
				t.Fatalf("MatchHeuristic = %q %v, want match %v", h, ok, tc.want)
			}
		})
	}
}

// The hint is the first row in store order that is newer, unresolved, on the
// same subject and later in version; every candidate gets its own.
func TestStaleReport_SupersessionHintPicksFirstQualifying(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	store := &staleStore{memories: []memory.Memory{
		staleMem("id-a", "p", "fact", "widget service awaiting upgrade to v1.1.0", "2026-01-01 00:00:00"),
		staleMem("id-b", "p", "fact", "widget service awaiting upgrade to v1.3.0", "2026-01-02 00:00:00"),
		staleMem("id-older", "p", "fact", "widget service now v9.0.0", "2025-12-01 00:00:00"),
		staleMem("id-done", "p", "fact", "widget service now v8.0.0", "2026-03-01 00:00:00", resolved("2026-03-02 00:00:00")),
		staleMem("id-other", "p", "fact", "database schema now v7.0.0", "2026-03-01 00:00:00"),
		staleMem("id-first", "p", "fact", "widget service now v1.2.0", "2026-03-01 00:00:00"),
		staleMem("id-second", "p", "fact", "widget service now v1.4.0", "2026-03-01 00:00:00"),
	}}
	res, err := RunStaleReport(context.Background(), store, "p", 90*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range res.Candidates {
		got[c.Memory.ID] = c.NewerID + " " + c.NewerVersion
	}
	want := map[string]string{"id-a": "id-b v1.3.0", "id-b": "id-second v1.4.0"}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("hint for %s = %q, want %q (all: %v)", id, got[id], w, got)
		}
	}
}

// Third-person and plural forms of the release verbs match like the other forms.
func TestMatchHeuristic_ReleaseVerbInflections(t *testing.T) {
	for _, verb := range []string{
		"releases", "ships", "rolls out", "rollouts", "deploys", "deployments",
		"merges", "opens a PR for", "opens PR for", "lands", "tags",
	} {
		text := "service " + verb + " v1.2.3 on 2026-01-15"
		if h, _ := MatchHeuristic(text); h != HeuristicReleaseActivity {
			t.Errorf("MatchHeuristic(%q) = %q, want %q", text, h, HeuristicReleaseActivity)
		}
	}
}

// "tags" is usually the noun (memory tags, struct tags), so it counts as a
// release verb only when a version follows it.
func TestMatchHeuristic_TagsNounIsNotReleaseActivity(t *testing.T) {
	for _, text := range []string{
		"Memory tags are replaced by update since 2026-01-15",
		"ghost_memory_update with tags [] clears tags (decided 2026-01-15)",
		"import keeps tags verbatim; schema changed 2026-01-15",
	} {
		if h, ok := MatchHeuristic(text); ok {
			t.Errorf("MatchHeuristic(%q) = %q, want no match", text, h)
		}
	}
	text := "CI tags v12.0.0 on 2026-01-15"
	if h, _ := MatchHeuristic(text); h != HeuristicReleaseActivity {
		t.Errorf("MatchHeuristic(%q) = %q, want %q", text, h, HeuristicReleaseActivity)
	}
}
