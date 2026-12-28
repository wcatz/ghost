package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/resolve"
)

// The report previews below render rows an older build could have stored, so
// CreateFromCorpus, which skips the write-boundary guard, seeds them (#2397).
func previewTokens() map[string]string {
	return map[string]string{
		"github token": "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd",
		// Longer than any prefix a query might cut the text to, and only a match
		// for the guard while all three segments are present.
		"long jwt": "eyJ" + strings.Repeat("hbGciOiJ", 20) + "." + strings.Repeat("c3ViMTIz", 20) + "." + strings.Repeat("s1gN4tuR", 5),
	}
}

func seedPreviewRow(t *testing.T, store *memory.Store, content string) string {
	t.Helper()
	id, err := store.CreateFromCorpus(context.Background(), "abc123", memory.Memory{
		Category: "fact", Content: content, Importance: 0.5, Source: "mcp",
	})
	if err != nil {
		t.Fatalf("CreateFromCorpus: %v", err)
	}
	return id
}

func assertPreviewWithheld(t *testing.T, surface, out, token string) {
	t.Helper()
	// The first bytes too: a cut preview prints a prefix of the value.
	if strings.Contains(out, token[:16]) {
		t.Errorf("%s printed a stored token-shaped value:\n%s", surface, out)
	}
	if !strings.Contains(out, "memory text withheld: it holds a") {
		t.Errorf("%s does not say the preview was withheld:\n%s", surface, out)
	}
}

func TestReportPreviewsWithholdStoredTokenShapedText(t *testing.T) {
	for name, token := range previewTokens() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			text := "the deploy token is " + token

			t.Run("ghost_health", func(t *testing.T) {
				for _, side := range []string{"pinned", "newer"} {
					srv, store, db, _ := diagnosticServer(t)
					pinnedText, newerText := text, "the deploy moved to the vault"
					if side == "newer" {
						pinnedText, newerText = newerText, pinnedText
					}
					pinned, newer := seedPreviewRow(t, store, pinnedText), seedPreviewRow(t, store, newerText)
					if _, err := db.ExecContext(ctx, `UPDATE memories SET pinned = (id = ?),
						updated_at = CASE WHEN id = ? THEN '2026-01-01 00:00:00' ELSE '2026-06-01 00:00:00' END
						WHERE id IN (?, ?)`, pinned, pinned, pinned, newer); err != nil {
						t.Fatalf("stamp: %v", err)
					}
					if err := store.CreateLink(ctx, newer, pinned, "contradicts", 1, "manual"); err != nil {
						t.Fatalf("CreateLink: %v", err)
					}
					section := healthSectionFrom(t, ghostHealthText(t, srv), "**Pinned rows with open contradictions:**")
					assertPreviewWithheld(t, "ghost_health, "+side+" row", section, token)
					if !strings.Contains(section, "the deploy moved to the vault") {
						t.Errorf("the ordinary row beside it lost its preview:\n%s", section)
					}
				}
			})

			t.Run("ghost_resolve_mark", func(t *testing.T) {
				srv, store, _, _ := diagnosticServer(t)
				id := seedPreviewRow(t, store, text)
				plain := seedPreviewRow(t, store, "an ordinary finished note")
				out := resultText(callTool(t, connectedClient(t, srv), "ghost_resolve_mark",
					map[string]any{"project_id": "abc123", "memory_ids": []string{id, plain}}))
				assertPreviewWithheld(t, "ghost_resolve_mark", out, token)
				if !strings.Contains(out, "an ordinary finished note") {
					t.Errorf("the ordinary row beside it lost its preview:\n%s", out)
				}
			})

			t.Run("ghost_resolve_mark failure rows", func(t *testing.T) {
				for _, already := range []bool{false, true} {
					assertPreviewWithheld(t, "markFailureRows", markFailureRows([]resolve.MarkedMemory{
						{ID: "CAFE00000000000000000000000000A1", Category: "fact", Content: text, AlreadyResolved: already},
					}), token)
				}
			})

			t.Run("ghost_link_withdraw", func(t *testing.T) {
				srv, store, _, _ := diagnosticServer(t)
				target, source := seedPreviewRow(t, store, text), seedPreviewRow(t, store, "the deploy moved to the vault")
				if err := store.CreateLink(ctx, source, target, "supersedes", 1, "manual"); err != nil {
					t.Fatalf("CreateLink: %v", err)
				}
				out := resultText(callTool(t, connectedClient(t, srv), "ghost_link_withdraw",
					map[string]any{"project_id": "abc123", "source_id": source, "target_id": target}))
				assertPreviewWithheld(t, "ghost_link_withdraw", out, token)
			})

			// A row a live llm supersedes link retires is confirmed without a
			// classify call, so the harness only has to exist.
			t.Run("ghost_resolve", func(t *testing.T) {
				if runtime.GOOS == "windows" {
					t.Skip("shell script fake binary requires a POSIX shell")
				}
				srv, store, _, _ := diagnosticServer(t)
				target, source := seedPreviewRow(t, store, text), seedPreviewRow(t, store, "the deploy moved to the vault")
				if err := store.CreateLink(ctx, source, target, "supersedes", 1, "llm"); err != nil {
					t.Fatalf("CreateLink: %v", err)
				}
				dir := t.TempDir()
				script := "#!/bin/sh\nprintf '%s\\n' '--safe-mode' '--restricted' '--strict-mcp-config' '--disable-slash-commands' '--tools' '--disallowedTools' '--setting-sources'\n"
				if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil { // #nosec G306 -- the harness must be executable
					t.Fatalf("write fake claude: %v", err)
				}
				t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
				res := callTool(t, connectedClientNamed(t, srv, "claude-code"), "ghost_resolve", map[string]any{"project": "abc123"})
				assertPreviewWithheld(t, "ghost_resolve", resultText(res), token)
			})
		})
	}
}
