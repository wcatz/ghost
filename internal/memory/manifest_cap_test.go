package memory

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func validManifestBody() string {
	return `{"manifest_version":1,"sha256":"` + strings.Repeat("0", 64) + `"}`
}

func writeManifestOfSize(t *testing.T, path string, size int) {
	t.Helper()
	body := validManifestBody()
	if err := os.WriteFile(path, []byte(body+strings.Repeat(" ", size-len(body))), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadBackupManifestCeiling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.manifest.json")

	writeManifestOfSize(t, path, maxBackupManifestBytes)
	m, err := ReadBackupManifest(path)
	if err != nil {
		t.Fatalf("manifest at the ceiling refused: %v", err)
	}
	if m.ManifestVersion != ManifestVersion {
		t.Fatalf("manifest version = %d, want %d", m.ManifestVersion, ManifestVersion)
	}

	writeManifestOfSize(t, path, maxBackupManifestBytes+1)
	if _, err := ReadBackupManifest(path); err == nil || !strings.Contains(err.Error(), "size ceiling") {
		t.Fatalf("manifest one byte past the ceiling: err = %v, want a size ceiling refusal", err)
	}
}

// A sparse file makes a read-everything-then-refuse implementation visible in
// the allocation count.
func TestReadBackupManifestDoesNotAllocateAnOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.manifest.json")
	writeManifestOfSize(t, path, len(validManifestBody()))
	if err := os.Truncate(path, 256<<20); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := ReadBackupManifest(path)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("ReadBackupManifest accepted an oversized file")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 16<<20 {
		t.Fatalf("allocated %d bytes refusing an oversized manifest", got)
	}
}

func TestReadBackupManifestReportsNotExist(t *testing.T) {
	_, err := ReadBackupManifest(filepath.Join(t.TempDir(), "absent.manifest.json"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}

// swapManifestOpen makes the open land on other, standing in for a file swapped
// into the path between a check of the path and the read of it.
func swapManifestOpen(t *testing.T, other string) {
	t.Helper()
	orig := openBackupManifest
	t.Cleanup(func() { openBackupManifest = orig })
	openBackupManifest = func(string) (*os.File, error) {
		return os.OpenFile(other, manifestReadOpenFlags, 0)
	}
}

// The file that is checked and capped must be the one that is read.
func TestReadBackupManifestCapsTheFileItOpened(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.manifest.json")
	other := filepath.Join(dir, "other")
	writeManifestOfSize(t, path, len(validManifestBody()))
	writeManifestOfSize(t, other, maxBackupManifestBytes+1)
	swapManifestOpen(t, other)
	if _, err := ReadBackupManifest(path); err == nil || !strings.Contains(err.Error(), "size ceiling") {
		t.Fatalf("err = %v, want a size ceiling refusal of the opened file", err)
	}
}

func TestReadBackupManifestChecksTheKindOfTheFileItOpened(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "m.manifest.json")
	writeManifestOfSize(t, path, len(validManifestBody()))
	swapManifestOpen(t, dir)
	if _, err := ReadBackupManifest(path); err == nil || !strings.Contains(err.Error(), "is not a regular file") {
		t.Fatalf("err = %v, want a not-a-regular-file refusal of the opened file", err)
	}
}
