package mcpserver

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

const healthTokenFixture = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"

func TestGhostHealthWithholdsTokenShapedProjectValues(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, healthTokenFixture, "/tmp/tok-health", "tok-health-name"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO projects (id, path, name, repo_remote) VALUES (?, ?, ?, ?)`, "nameproj-health", "/tmp/nameproj-health", healthTokenFixture, ""); err != nil {
		t.Fatalf("plant token-name project: %v", err)
	}
	if _, err := store.Create(ctx, healthTokenFixture, memory.Memory{Category: "fact", Content: "health row", Importance: 0.5, Source: "mcp"}); err != nil {
		t.Fatalf("Create token id: %v", err)
	}
	if _, err := store.Create(ctx, "nameproj-health", memory.Memory{Category: "fact", Content: "health row", Importance: 0.5, Source: "mcp"}); err != nil {
		t.Fatalf("Create token name: %v", err)
	}
	session := connectedClient(t, srv)
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "ghost_health"})
	if err != nil {
		t.Fatalf("CallTool ghost_health: %v", err)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("ghost_health returned %T, want text", res.Content[0])
	}
	out := text.Text
	if strings.Contains(out, healthTokenFixture) {
		t.Errorf("ghost_health printed a token-shaped project value whole:\n%s", out)
	}
	if strings.Contains(out, "ghp_0123") {
		t.Errorf("ghost_health printed a truncated token-shaped project id:\n%s", out)
	}
	if !strings.Contains(out, "withheld") {
		t.Errorf("ghost_health did not withhold the token-shaped value:\n%s", out)
	}
	if !strings.Contains(out, "tok-health-name") || !strings.Contains(out, "test-project") {
		t.Errorf("ghost_health changed an ordinary project:\n%s", out)
	}
}

func TestGhostHealthNearDuplicatesWithholdTokenShapedProjectValues(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO projects (id, path, name, repo_remote) VALUES (?, ?, ?, ?)`,
		"nameproj-verify", filepath.Join(t.TempDir(), "nameproj"), healthTokenFixture, ""); err != nil {
		t.Fatalf("plant token-name project: %v", err)
	}
	if err := store.EnsureProject(ctx, healthTokenFixture, filepath.Join(t.TempDir(), "tok"), "tok-name-verify"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	for _, projectID := range []string{"nameproj-verify", healthTokenFixture} {
		for _, content := range []string{
			"alpha beta gamma delta epsilon",
			"alpha beta gamma delta zeta",
		} {
			if _, err := store.Create(ctx, projectID, memory.Memory{
				Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
			}); err != nil {
				t.Fatalf("Create in %q: %v", projectID, err)
			}
		}
	}
	out := ghostHealthText(t, srv)
	if !strings.Contains(out, "**Near duplicates:** 2 live near-duplicate pair(s) across 2 project(s)") {
		t.Fatalf("ghost_health missing near-duplicate projects:\n%s", out)
	}
	_, near, ok := strings.Cut(out, "**Near duplicates:**")
	if !ok {
		t.Fatalf("ghost_health missing Near duplicates section:\n%s", out)
	}
	if strings.Contains(out, healthTokenFixture) {
		t.Errorf("ghost_health near duplicates printed a token-shaped project value whole:\n%s", out)
	}
	if strings.Contains(out, "ghp_0123") {
		t.Errorf("ghost_health near duplicates printed a truncated token-shaped project value:\n%s", out)
	}
	if strings.Count(near, "withheld") != 2 {
		t.Errorf("ghost_health near duplicates did not withhold both token-shaped values:\n%s", out)
	}
	if !strings.Contains(near, "tok-name-verify") || !strings.Contains(near, "(nameproj-verify):") {
		t.Errorf("ghost_health near duplicates lost an ordinary project value or changed its id form:\n%s", out)
	}
}

func TestGhostHealthNearDuplicateReadErrorWithholdsTokenShapedProjectName(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `INSERT INTO projects (id, path, name, repo_remote) VALUES (?, ?, ?, ?)`,
		"nameproj-readerr", filepath.Join(t.TempDir(), "nameproj-readerr"), healthTokenFixture, ""); err != nil {
		t.Fatalf("plant token-name project: %v", err)
	}
	if _, err := store.Create(ctx, "nameproj-readerr", memory.Memory{
		Category: "fact", Content: "health row", Importance: 0.5, Source: "mcp",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE memories SET importance='zz' WHERE project_id=?`, "nameproj-readerr"); err != nil {
		t.Fatalf("corrupt importance: %v", err)
	}
	out := ghostHealthText(t, srv)
	line := nearDuplicateReadErrorLine(t, out)
	if strings.Contains(out, healthTokenFixture) {
		t.Errorf("ghost_health near-duplicate read error printed a token-shaped project name whole:\n%s", out)
	}
	if !strings.Contains(line, memory.RefusalArg("project", healthTokenFixture)) {
		t.Errorf("ghost_health near-duplicate read error did not withhold the token-shaped project name:\n%s", line)
	}
	if !strings.Contains(line, "(nameproj-readerr)") {
		t.Errorf("ghost_health near-duplicate read error lost the ordinary project id:\n%s", line)
	}
}

func TestGhostHealthNearDuplicateReadErrorWithholdsTokenShapedProjectID(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, healthTokenFixture, filepath.Join(t.TempDir(), "tok-readerr"), "tok-name-readerr"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	if _, err := store.Create(ctx, healthTokenFixture, memory.Memory{
		Category: "fact", Content: "health row", Importance: 0.5, Source: "mcp",
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE memories SET importance='zz' WHERE project_id=?`, healthTokenFixture); err != nil {
		t.Fatalf("corrupt importance: %v", err)
	}
	line := nearDuplicateReadErrorLine(t, ghostHealthText(t, srv))
	if strings.Contains(line, healthTokenFixture) || strings.Contains(line, "ghp_0123") {
		t.Errorf("ghost_health near-duplicate read error printed a token-shaped project id:\n%s", line)
	}
	if !strings.Contains(line, memory.RefusalArg("project", healthTokenFixture)) {
		t.Errorf("ghost_health near-duplicate read error did not withhold the token-shaped project id:\n%s", line)
	}
	if !strings.Contains(line, "tok-name-readerr") {
		t.Errorf("ghost_health near-duplicate read error lost the ordinary project name:\n%s", line)
	}
}

// nearDuplicateReadErrorLine returns only the near-duplicate read-error line, so
// an assertion cannot be satisfied by another section of the health output.
func nearDuplicateReadErrorLine(t *testing.T, out string) string {
	t.Helper()
	const prefix = "**Near duplicates:** could not be read for project"
	_, rest, ok := strings.Cut(out, prefix)
	if !ok {
		t.Fatalf("ghost_health missing near-duplicate read-error line:\n%s", out)
	}
	line, _, _ := strings.Cut(rest, "\n")
	return prefix + line
}

func TestGhostHealthPinnedOverflowWithholdsTokenShapedProjectID(t *testing.T) {
	srv, store, _, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, healthTokenFixture, filepath.Join(t.TempDir(), "tok-overflow"), "tokname"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	for i := 0; i < memory.PinnedProjectCap+1; i++ {
		id, err := store.Create(ctx, healthTokenFixture, memory.Memory{
			Category: "fact", Content: fmt.Sprintf("pinned row %02d", i), Importance: 0.5, Source: "manual",
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := store.TogglePinInProject(ctx, healthTokenFixture, id, true); err != nil {
			t.Fatalf("TogglePin: %v", err)
		}
	}
	out := ghostHealthText(t, srv)
	section := healthSectionFrom(t, out, "**Pinned rows that exceed the session-start bucket:**")
	if strings.Contains(section, healthTokenFixture) {
		t.Errorf("pinned overflow printed a token-shaped project id whole:\n%s", section)
	}
	if strings.Contains(section, "ghp_0123") {
		t.Errorf("pinned overflow printed a truncated token-shaped project id:\n%s", section)
	}
	if !strings.Contains(section, memory.RefusalArg("project", healthTokenFixture)) {
		t.Errorf("pinned overflow did not withhold the token-shaped project id:\n%s", section)
	}
	if !strings.Contains(section, fmt.Sprintf("cap %d", memory.PinnedProjectCap)) {
		t.Errorf("pinned overflow lost the cap line:\n%s", section)
	}
}

func TestGhostHealthPinnedContradictionWithholdsTokenShapedProjectID(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, healthTokenFixture, filepath.Join(t.TempDir(), "tok-contradiction"), "tokname"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	pinned, err := store.Create(ctx, healthTokenFixture, memory.Memory{
		Category: "fact", Content: "pinned old claim", Source: "manual", Importance: 0.7,
	})
	if err != nil {
		t.Fatalf("Create pinned: %v", err)
	}
	newer, err := store.Create(ctx, healthTokenFixture, memory.Memory{
		Category: "fact", Content: "newer contradicting claim", Source: "manual", Importance: 0.7,
	})
	if err != nil {
		t.Fatalf("Create newer: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE memories SET pinned = 1, updated_at = '2026-01-01 00:00:00' WHERE id = ?`, pinned); err != nil {
		t.Fatalf("pin: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE memories SET updated_at = '2026-06-01 00:00:00' WHERE id = ?`, newer); err != nil {
		t.Fatalf("stamp: %v", err)
	}
	if err := store.CreateLink(ctx, newer, pinned, "contradicts", 1, "manual"); err != nil {
		t.Fatalf("CreateLink: %v", err)
	}
	out := ghostHealthText(t, srv)
	section := healthSectionFrom(t, out, "**Pinned rows with open contradictions:**")
	if strings.Contains(section, healthTokenFixture) {
		t.Errorf("pinned contradiction printed a token-shaped project id whole:\n%s", section)
	}
	if strings.Contains(section, "ghp_0123") {
		t.Errorf("pinned contradiction printed a truncated token-shaped project id:\n%s", section)
	}
	if !strings.Contains(section, memory.RefusalArg("project", healthTokenFixture)) {
		t.Errorf("pinned contradiction did not withhold the token-shaped project id:\n%s", section)
	}
	if !strings.Contains(section, "pinned old claim") || !strings.Contains(section, "newer contradicting claim") {
		t.Errorf("pinned contradiction lost a row:\n%s", section)
	}
}

// Renaming a column the overflow row query selects, and the project listing does
// not, fails that query alone, so the store's wrapped error reaches the line.
func TestGhostHealthPinnedOverflowReadErrorWithholdsTokenShapedProjectID(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, healthTokenFixture, filepath.Join(t.TempDir(), "tok-overflow-err"), "tokname"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	id, err := store.Create(ctx, healthTokenFixture, memory.Memory{
		Category: "fact", Content: "pinned row", Importance: 0.5, Source: "manual",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := store.TogglePinInProject(ctx, healthTokenFixture, id, true); err != nil {
		t.Fatalf("TogglePin: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE memories RENAME COLUMN source_ref TO source_ref_gone`); err != nil {
		t.Fatalf("rename column: %v", err)
	}
	out := ghostHealthText(t, srv)
	line := healthSectionFrom(t, out, "**Pinned rows that exceed the session-start bucket:** could not be read:")
	line, _, _ = strings.Cut(line, "\n")
	if strings.Contains(line, healthTokenFixture) || strings.Contains(line, "ghp_0123") {
		t.Errorf("pinned overflow read error printed a token-shaped project id:\n%s", line)
	}
	if !strings.Contains(line, memory.RefusalArg("project_id", healthTokenFixture)) {
		t.Errorf("pinned overflow read error did not withhold the token-shaped project id:\n%s", line)
	}
	if !strings.Contains(line, "source_ref") {
		t.Errorf("pinned overflow read error lost the cause:\n%s", line)
	}
}

// healthSectionFrom returns the text of the named section, stopping at the next
// bold heading so an assertion cannot be satisfied by another block.
func healthSectionFrom(t *testing.T, out, heading string) string {
	t.Helper()
	_, rest, ok := strings.Cut(out, heading)
	if !ok {
		t.Fatalf("ghost_health missing %q:\n%s", heading, out)
	}
	if next := strings.Index(rest, "\n**"); next >= 0 {
		rest = rest[:next]
	}
	return heading + rest
}

func TestGhostHealthReflectOverBoundWithholdsTokenShapedProjectID(t *testing.T) {
	srv, store, db, _ := diagnosticServer(t)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, healthTokenFixture, "/tmp/tok-over-health", "tok2name"); err != nil {
		t.Fatalf("EnsureProject token id: %v", err)
	}
	seedConsolidatableRowsFast(t, db, healthTokenFixture, reflection.MaxConsolidationInput+1)
	_ = fmt.Sprint(ctx)
	session := connectedClient(t, srv)
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "ghost_health"})
	if err != nil {
		t.Fatalf("CallTool ghost_health: %v", err)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("ghost_health returned %T, want text", res.Content[0])
	}
	out := text.Text
	if !strings.Contains(out, "above the") {
		t.Fatalf("expected reflect over-bound section, got:\n%s", out)
	}
	if strings.Contains(out, healthTokenFixture) {
		t.Errorf("ghost_health reflect over-bound printed a token-shaped project id whole:\n%s", out)
	}
	if strings.Contains(out, "ghp_0123") {
		t.Errorf("ghost_health reflect over-bound printed a truncated token-shaped project id:\n%s", out)
	}
	if !strings.Contains(out, "withheld") {
		t.Errorf("ghost_health reflect over-bound did not withhold the token-shaped id:\n%s", out)
	}
	if !strings.Contains(out, "tok2name") {
		t.Errorf("ghost_health reflect over-bound lost an ordinary name:\n%s", out)
	}
}
