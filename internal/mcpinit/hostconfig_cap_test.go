package mcpinit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadHostConfigFileCeiling(t *testing.T) {
	const body = `{"foo":"bar"}`
	path := filepath.Join(t.TempDir(), "settings.json")
	write := func(size int) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body+strings.Repeat(" ", size-len(body))), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(maxHostConfigFileBytes)
	got, err := readHostConfigFile(path)
	if err != nil {
		t.Fatalf("file at the ceiling refused: %v", err)
	}
	if len(got) != maxHostConfigFileBytes {
		t.Fatalf("read %d bytes, want %d", len(got), maxHostConfigFileBytes)
	}

	write(maxHostConfigFileBytes + 1)
	if _, err := readHostConfigFile(path); err == nil || !strings.Contains(err.Error(), "size ceiling") {
		t.Fatalf("file one byte past the ceiling: err = %v, want a size ceiling refusal", err)
	}
}
