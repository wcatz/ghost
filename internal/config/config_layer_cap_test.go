package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadConfigLayerCeiling(t *testing.T) {
	const body = "foo: bar\n"
	path := filepath.Join(t.TempDir(), "config.yaml")
	write := func(size int) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body+strings.Repeat(" ", size-len(body))), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(maxConfigLayerBytes)
	got, err := readConfigLayer(path)
	if err != nil {
		t.Fatalf("file at the ceiling refused: %v", err)
	}
	if len(got) != maxConfigLayerBytes {
		t.Fatalf("read %d bytes, want %d", len(got), maxConfigLayerBytes)
	}

	write(maxConfigLayerBytes + 1)
	if _, err := readConfigLayer(path); err == nil || !strings.Contains(err.Error(), "size ceiling") {
		t.Fatalf("file one byte past the ceiling: err = %v, want a size ceiling refusal", err)
	}
}
