package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadRefSelectorsCeiling(t *testing.T) {
	const line = "abc12345\n"
	path := filepath.Join(t.TempDir(), "sel.txt")
	write := func(size int) {
		t.Helper()
		if err := os.WriteFile(path, []byte(line+strings.Repeat(" ", size-len(line))), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(maxRefSelectorFileBytes)
	got, err := readRefSelectors("--only-file", path)
	if err != nil {
		t.Fatalf("file at the ceiling refused: %v", err)
	}
	if len(got) != 1 || got[0] != "abc12345" {
		t.Fatalf("got %v, want [abc12345]", got)
	}

	write(maxRefSelectorFileBytes + 1)
	if _, err := readRefSelectors("--only-file", path); err == nil || !strings.Contains(err.Error(), "size ceiling") {
		t.Fatalf("file one byte past the ceiling: err = %v, want a size ceiling refusal", err)
	}
}
