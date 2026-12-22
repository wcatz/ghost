package mcpinit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadMarkerAtPathCeiling(t *testing.T) {
	const body = `{"project":"p","error":"boom","at":"2026-01-01T00:00:00Z","version":1}`
	path := filepath.Join(t.TempDir(), "marker.json")
	write := func(size int) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body+strings.Repeat(" ", size-len(body))), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(maxLifecycleMarkerFileBytes)
	m := readMarkerAtPath(path)
	if m == nil || m.Error != "boom" {
		t.Fatalf("marker at the ceiling: got %+v, want it read", m)
	}

	write(maxLifecycleMarkerFileBytes + 1)
	if m := readMarkerAtPath(path); m != nil {
		t.Fatal("readMarkerAtPath accepted a marker one byte past the ceiling")
	}
}
