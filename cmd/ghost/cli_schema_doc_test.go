package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestCLISchemaDocExamplesMatchSchemaVersion keeps the schema numbers in
// docs/cli.md tied to the schema version the build actually expects. The page
// quotes a backup manifest and verification output showing the current version,
// plus older-store examples where the store is one version behind and the next
// open migrates it. These drifted when the schema version moved without the
// page, so the test derives the expected numbers from memory.SchemaVersion()
// rather than repeating literals that can go stale.
func TestCLISchemaDocExamplesMatchSchemaVersion(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "cli.md"))
	if err != nil {
		t.Fatalf("read docs/cli.md: %v", err)
	}
	text := string(doc)
	current := memory.SchemaVersion()

	// The backup manifest's schema_version sits beside manifest_version. Anchoring
	// on the manifest shape avoids matching the portable artifact header, whose
	// schema_version is an independent format version.
	manifestPattern := regexp.MustCompile(`(?m)"manifest_version":\s*1,\s*\n\s*"schema_version":\s*(\d+)`)
	checkMatches(t, "backup manifest schema_version", text, manifestPattern, current)

	// Every "reads vN" example states what the current build reads.
	readsPattern := regexp.MustCompile(`reads v(\d+)`)
	checkMatches(t, "current schema version (reads vN)", text, readsPattern, current)

	// Older-store examples pair the version the store is at with the version the
	// build reads. The "is at" number must be the immediately preceding schema
	// version, so a store one step behind is still shown as restorable.
	olderPattern := regexp.MustCompile(`is at schema v(\d+) and this Ghost reads`)
	checkMatches(t, "older-store schema version (is at schema vN)", text, olderPattern, current-1)
}

func checkMatches(t *testing.T, label, text string, pattern *regexp.Regexp, want int) {
	t.Helper()
	matches := pattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		t.Errorf("docs/cli.md has no %s example matching %s", label, pattern)
		return
	}
	for _, match := range matches {
		got, err := strconv.Atoi(match[1])
		if err != nil {
			t.Errorf("docs/cli.md %s example %q has non-numeric version: %v", label, match[0], err)
			continue
		}
		if got != want {
			t.Errorf("docs/cli.md %s example %q has version %d, want %d", label, match[0], got, want)
		}
	}
}
