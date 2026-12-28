package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

func createAgedRow(t *testing.T, s *memory.Store, dbPath, project, content, agent, created string) string {
	t.Helper()
	ctx := context.Background()
	id, err := s.Create(ctx, project, memory.Memory{
		Category: "fact", Content: content, Source: "mcp", Importance: 0.5,
		Tags: []string{}, Agent: agent,
	})
	if err != nil {
		t.Fatalf("Create %q: %v", content, err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := db.Exec(`UPDATE memories SET created_at = ?, updated_at = ? WHERE id = ?`, created, created, id); err != nil {
		t.Fatalf("backdate %s: %v", id, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}
	return id
}

func reflectOpsReply(ops ...string) string {
	quoted := make([]string, len(ops))
	for i, op := range ops {
		quoted[i] = fmt.Sprintf("%q", op)
	}
	return fmt.Sprintf(`{"learned_context":"","ops":[%s]}`, joinComma(quoted))
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ","
		}
		out += p
	}
	return out
}

func applyReflectResult(t *testing.T, s *memory.Store, project string, result reflection.ReflectionResult) {
	t.Helper()
	projectMems, globalMems := splitByScope(result.Memories)
	if _, err := applyReflection(context.Background(), s, project, projectMems, globalMems, "", false, replacedIDsFor(&result), nil); err != nil {
		t.Fatalf("applyReflection: %v", err)
	}
}

func rowWithContent(t *testing.T, s *memory.Store, project, content string) []memory.Memory {
	t.Helper()
	all, err := s.GetAll(context.Background(), project, -1)
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	var out []memory.Memory
	for _, m := range all {
		if m.Content == content {
			out = append(out, m)
		}
	}
	return out
}

// TestReflectRewriteWithKeptRowTextDoesNotReuseThatRow pins the operation-order
// independence of a rewrite whose new text equals a kept row's text: the kept
// row keeps its identity, provenance and age in either order, and the rewrite
// grows its own successor row inheriting its consumed source's claims.
func TestReflectRewriteWithKeptRowTextDoesNotReuseThatRow(t *testing.T) {
	const (
		project   = "p1"
		memcached = "the queue backend is memcached lists"
		redis     = "the queue backend is redis lists"
	)
	for _, tc := range []struct {
		name         string
		rewriteFirst bool
	}{
		{name: "rewrite before keep", rewriteFirst: true},
		{name: "keep before rewrite", rewriteFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dbPath := reflectReuseStore(t)
			aID := createAgedRow(t, s, dbPath, project, memcached, "claude-code", "2026-01-01 00:00:00")
			bID := createAgedRow(t, s, dbPath, project, redis, "codex", "2026-01-02 00:00:00")

			input := reflectInputFor(t, s, project)
			rewrite := fmt.Sprintf("rewrite %s -> %s", aID, redis)
			keep := fmt.Sprintf("keep %s", bID)
			ops := []string{rewrite, keep}
			if !tc.rewriteFirst {
				ops = []string{keep, rewrite}
			}
			result := consolidateForTest(t, input, func() string { return reflectOpsReply(ops...) })
			applyReflectResult(t, s, project, result)

			all, err := s.GetAll(context.Background(), project, -1)
			if err != nil {
				t.Fatalf("GetAll: %v", err)
			}
			if len(all) != 2 {
				t.Fatalf("project holds %d rows, want 2 (kept row and one rewrite successor): %+v", len(all), all)
			}
			kept := getOne(t, s, bID)
			if kept.Content != redis || kept.Source != "mcp" || kept.Agent != "codex" {
				t.Errorf("kept row = {content %q, source %q, agent %q}, want its own text, mcp and codex",
					kept.Content, kept.Source, kept.Agent)
			}
			if kept.CreatedAt != "2026-01-02 00:00:00" || kept.UpdatedAt != "2026-01-02 00:00:00" {
				t.Errorf("kept row stamps = {created %q, updated %q}, want both 2026-01-02 00:00:00",
					kept.CreatedAt, kept.UpdatedAt)
			}
			var successor *memory.Memory
			for i := range all {
				if all[i].ID != bID {
					successor = &all[i]
				}
			}
			if successor == nil {
				t.Fatalf("the rewrite produced no successor row: %+v", all)
			}
			if successor.Content != redis || successor.Source != "reflection" || successor.Agent != "claude-code" {
				t.Errorf("rewrite successor = {content %q, source %q, agent %q}, want redis, reflection and claude-code",
					successor.Content, successor.Source, successor.Agent)
			}
		})
	}
}

// TestReflectRewriteWithKeptDropSuccessorDoesNotReuseThatRow pins a kept row
// whose emission also carries a dropped successor: its own id still claims the
// row in both operation orders, while the rewrite source mints the new row.
func TestReflectRewriteWithKeptDropSuccessorDoesNotReuseThatRow(t *testing.T) {
	const (
		project   = "p1"
		memcached = "the queue backend is memcached lists"
		redis     = "the queue backend is redis lists"
		valkey    = "the queue backend is valkey lists"
	)
	for _, tc := range []struct {
		name         string
		rewriteFirst bool
	}{
		{name: "rewrite before keep", rewriteFirst: true},
		{name: "keep before rewrite", rewriteFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dbPath := reflectReuseStore(t)
			aID := createAgedRow(t, s, dbPath, project, memcached, "claude-code", "2026-01-01 00:00:00")
			bID := createAgedRow(t, s, dbPath, project, redis, "codex", "2026-01-02 00:00:00")
			cID := createAgedRow(t, s, dbPath, project, valkey, "opencode", "2026-01-03 00:00:00")

			input := reflectInputFor(t, s, project)
			rewrite := fmt.Sprintf("rewrite %s -> %s", aID, redis)
			keep := fmt.Sprintf("keep %s", bID)
			drop := fmt.Sprintf("drop %s reason: superseded by %s", cID, bID)
			ops := []string{rewrite, keep, drop}
			if !tc.rewriteFirst {
				ops = []string{keep, rewrite, drop}
			}
			result := consolidateForTest(t, input, func() string { return reflectOpsReply(ops...) })
			applyReflectResult(t, s, project, result)

			all, err := s.GetAll(context.Background(), project, -1)
			if err != nil {
				t.Fatalf("GetAll: %v", err)
			}
			if len(all) != 2 {
				t.Fatalf("project holds %d rows, want 2 (kept row and rewrite successor): %+v", len(all), all)
			}
			kept := getOne(t, s, bID)
			if kept.Content != redis || kept.Agent != "codex" {
				t.Errorf("kept row = {content %q, agent %q}, want redis and codex", kept.Content, kept.Agent)
			}
			if kept.Source != "reflection" {
				t.Errorf("kept row source = %q, want reflection: it absorbed the dropped successor", kept.Source)
			}
			if rowExistsCmd(t, s, cID) {
				t.Errorf("dropped successor %s survived", cID)
			}
			var successor *memory.Memory
			for i := range all {
				if all[i].ID != bID {
					successor = &all[i]
				}
			}
			if successor == nil {
				t.Fatalf("the rewrite produced no successor row: %+v", all)
			}
			if successor.Content != redis || successor.Source != "reflection" || successor.Agent != "claude-code" {
				t.Errorf("rewrite successor = {content %q, source %q, agent %q}, want redis, reflection and claude-code",
					successor.Content, successor.Source, successor.Agent)
			}
		})
	}
}

// TestReflectMergeAndIdenticalKeptRowKeepTheirOwnRows pins identity claiming
// against text-keyed reuse in both operation orders: the kept row keeps its own
// row and the merge reuses the older identical row it names.
func TestReflectMergeAndIdenticalKeptRowKeepTheirOwnRows(t *testing.T) {
	const (
		project = "p1"
		shared  = "the queue backend is redis lists"
		other   = "the queue backend is valkey lists"
	)
	for _, tc := range []struct {
		name       string
		mergeFirst bool
	}{
		{name: "merge before keep", mergeFirst: true},
		{name: "keep before merge", mergeFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dbPath := reflectReuseStore(t)
			aID := createAgedRow(t, s, dbPath, project, shared, "claude-code", "2026-01-01 00:00:00")
			bID := createAgedRow(t, s, dbPath, project, shared, "codex", "2026-01-02 00:00:00")
			cID := createAgedRow(t, s, dbPath, project, other, "opencode", "2026-01-03 00:00:00")

			input := reflectInputFor(t, s, project)
			merge := fmt.Sprintf("merge %s,%s -> %s", aID, cID, shared)
			keep := fmt.Sprintf("keep %s", bID)
			ops := []string{merge, keep}
			if !tc.mergeFirst {
				ops = []string{keep, merge}
			}
			result := consolidateForTest(t, input, func() string { return reflectOpsReply(ops...) })
			applyReflectResult(t, s, project, result)

			all, err := s.GetAll(context.Background(), project, -1)
			if err != nil {
				t.Fatalf("GetAll: %v", err)
			}
			if len(all) != 2 {
				t.Fatalf("project holds %d rows, want merge survivor and kept row: %+v", len(all), all)
			}
			kept := getOne(t, s, bID)
			if kept.Source != "mcp" || kept.UpdatedAt != "2026-01-02 00:00:00" || kept.Agent != "codex" {
				t.Errorf("kept row = {source %q, updated %q, agent %q}, want mcp, 2026-01-02 00:00:00 and codex",
					kept.Source, kept.UpdatedAt, kept.Agent)
			}
			merged := getOne(t, s, aID)
			if merged.Source != "reflection" || merged.Content != shared {
				t.Errorf("merge survivor = {source %q, content %q}, want reflection and %q", merged.Source, merged.Content, shared)
			}
			if rowExistsCmd(t, s, cID) {
				t.Errorf("merge source %s survived", cID)
			}
		})
	}
}

// TestReflectPassedThroughDuplicateDoesNotTakeSuccessorsRow pins that an
// unnamed duplicate claims its own row, leaving the named drop successor's row
// to absorb the dropped row, whichever of the two duplicate rows is older.
func TestReflectPassedThroughDuplicateDoesNotTakeSuccessorsRow(t *testing.T) {
	const (
		project = "p1"
		shared  = "the queue backend is redis lists"
		other   = "the queue backend is valkey lists"
	)
	for _, tc := range []struct {
		name     string
		bCreated string
		dCreated string
	}{
		{name: "kept row older", bCreated: "2026-01-01 00:00:00", dCreated: "2026-01-02 00:00:00"},
		{name: "duplicate older", bCreated: "2026-01-02 00:00:00", dCreated: "2026-01-01 00:00:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dbPath := reflectReuseStore(t)
			bID := createAgedRow(t, s, dbPath, project, shared, "codex", tc.bCreated)
			dID := createAgedRow(t, s, dbPath, project, shared, "opencode", tc.dCreated)
			cID := createAgedRow(t, s, dbPath, project, other, "claude-code", "2026-01-03 00:00:00")

			input := reflectInputFor(t, s, project)
			result := consolidateForTest(t, input, func() string {
				return reflectOpsReply(
					fmt.Sprintf("keep %s", bID),
					fmt.Sprintf("drop %s reason: superseded by %s", cID, bID),
				)
			})
			applyReflectResult(t, s, project, result)

			all, err := s.GetAll(context.Background(), project, -1)
			if err != nil {
				t.Fatalf("GetAll: %v", err)
			}
			if len(all) != 2 {
				t.Fatalf("project holds %d rows, want successor and passed-through duplicate: %+v", len(all), all)
			}
			successor := getOne(t, s, bID)
			if successor.Source != "reflection" || successor.Agent != "codex" {
				t.Errorf("named successor = {source %q, agent %q}, want reflection and codex",
					successor.Source, successor.Agent)
			}
			passed := getOne(t, s, dID)
			if passed.Source != "mcp" || passed.UpdatedAt != tc.dCreated || passed.Agent != "opencode" {
				t.Errorf("passed-through duplicate = {source %q, updated %q, agent %q}, want mcp, %s and opencode",
					passed.Source, passed.UpdatedAt, passed.Agent, tc.dCreated)
			}
			if rowExistsCmd(t, s, cID) {
				t.Errorf("dropped row %s survived", cID)
			}
		})
	}
}

// TestReflectAccountKeepClaimsItsRowAndAgreesWithApply drives an ops response
// through the real tier, asks AccountInputs for Kept/Passed/Deleted, and checks
// the bucket against the rows the apply actually leaves: a kept duplicate whose
// own row is newer than a rewritten identical row must claim its own id.
func TestReflectAccountKeepClaimsItsRowAndAgreesWithApply(t *testing.T) {
	const (
		project = "p1"
		oldText = "the queue backend is redis lists"
		newText = "the queue backend is redis lists only"
	)
	for _, tc := range []struct {
		name         string
		rewriteFirst bool
	}{
		{name: "rewrite before keep", rewriteFirst: true},
		{name: "keep before rewrite", rewriteFirst: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dbPath := reflectReuseStore(t)
			pID := createAgedRow(t, s, dbPath, project, oldText, "claude-code", "2026-01-01 00:00:00")
			bID := createAgedRow(t, s, dbPath, project, oldText, "codex", "2026-01-02 00:00:00")

			input := reflectInputFor(t, s, project)
			rewrite := fmt.Sprintf("rewrite %s -> %s", pID, newText)
			keep := fmt.Sprintf("keep %s", bID)
			ops := []string{rewrite, keep}
			if !tc.rewriteFirst {
				ops = []string{keep, rewrite}
			}
			result, guarded := reflectRoundForTest(t, input, func() string { return reflectOpsReply(ops...) }, false)
			acc := reflection.AccountInputs(input, result, guarded)
			if strings.Join(acc.Kept, ",") != bID {
				t.Errorf("Kept = %v, want [%s]", acc.Kept, bID)
			}
			if len(acc.Passed) != 0 || len(acc.Deleted) != 0 {
				t.Errorf("Passed = %v, Deleted = %+v, want none", acc.Passed, acc.Deleted)
			}
			if len(acc.Rewrites) != 1 || acc.Rewrites[0].ID != pID {
				t.Errorf("Rewrites = %+v, want [%s]", acc.Rewrites, pID)
			}

			projectMems, globalMems := splitByScope(result.Memories)
			if _, err := applyReflection(context.Background(), s, project, projectMems, globalMems, "", false, replacedIDsFor(&result), nil); err != nil {
				t.Fatalf("applyReflection: %v", err)
			}
			kept := getOne(t, s, bID)
			if kept.Source != "mcp" || kept.Agent != "codex" {
				t.Errorf("kept row = {source %q, agent %q}, want mcp and codex", kept.Source, kept.Agent)
			}
			if rowExistsCmd(t, s, pID) {
				t.Errorf("rewrite source %s survived", pID)
			}
			if got := rowWithContent(t, s, project, newText); len(got) != 1 || got[0].Agent != "claude-code" {
				t.Errorf("rewrite successors = %+v, want one row with the source's agent", got)
			}
		})
	}
}

func getOne(t *testing.T, s *memory.Store, id string) memory.Memory {
	t.Helper()
	rows, err := s.GetByIDs(context.Background(), []string{id})
	if err != nil || len(rows) != 1 {
		t.Fatalf("GetByIDs(%s): %v (%d rows)", id, err, len(rows))
	}
	return rows[0]
}

func rowExistsCmd(t *testing.T, s *memory.Store, id string) bool {
	t.Helper()
	rows, err := s.GetByIDs(context.Background(), []string{id})
	if err != nil {
		t.Fatalf("GetByIDs(%s): %v", id, err)
	}
	return len(rows) == 1
}
