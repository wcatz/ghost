//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func selectorFIFO(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sel.fifo")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	return path
}

// A FIFO reports size 0, so only a bounded read stops it: the writer must be
// cut off near the ceiling rather than drained.
func TestReadRefSelectorsStopsReadingAFIFOAtTheCeiling(t *testing.T) {
	path := selectorFIFO(t)
	const offered = 64 << 20
	wrote := make(chan int, 1)
	go func() {
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			wrote <- -1
			return
		}
		defer func() { _ = w.Close() }()
		chunk := make([]byte, 64<<10)
		for i := range chunk {
			chunk[i] = '\n'
		}
		total := 0
		for total < offered {
			n, err := w.Write(chunk)
			total += n
			if err != nil {
				if !errors.Is(err, syscall.EPIPE) {
					total = -1
				}
				break
			}
		}
		wrote <- total
	}()
	if _, err := readRefSelectors("--only-file", path); err == nil {
		t.Fatal("readRefSelectors accepted an oversized FIFO")
	}
	select {
	case total := <-wrote:
		if total < 0 || total > 4<<20 {
			t.Fatalf("writer delivered %d bytes, want it cut off near the %d byte ceiling", total, maxRefSelectorFileBytes)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("writer still blocked")
	}
}

// The open must wait for a writer: a non-blocking open of a writerless FIFO
// reads as an empty file.
func TestReadRefSelectorsWaitsForALateFIFOWriter(t *testing.T) {
	path := selectorFIFO(t)
	done := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		done <- os.WriteFile(path, []byte("abc12345\n"), 0o600)
	}()
	got, err := readRefSelectors("--only-file", path)
	if err != nil {
		t.Fatalf("readRefSelectors: %v", err)
	}
	if len(got) != 1 || got[0] != "abc12345" {
		t.Fatalf("got %v, want [abc12345]", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The shape of `--only-file <(cmd)` and of `--only-file /dev/stdin`.
func TestReadRefSelectorsReadsAnInheritedPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	done := make(chan error, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, werr := w.WriteString("abc12345\n")
		done <- errors.Join(werr, w.Close())
	}()
	got, err := readRefSelectors("--only-file", fmt.Sprintf("/dev/fd/%d", r.Fd()))
	if err != nil {
		t.Fatalf("readRefSelectors: %v", err)
	}
	if len(got) != 1 || got[0] != "abc12345" {
		t.Fatalf("got %v, want [abc12345]", got)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
