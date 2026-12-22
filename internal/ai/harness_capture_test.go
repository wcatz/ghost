package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// eightMiB writes 8 MiB of zero bytes, far past any pipe buffer, so the child
// is still writing when the capture refuses and exits non-zero or on SIGPIPE.
const eightMiB = `dd if=/dev/zero bs=1048576 count=8 2>/dev/null`

// eightMiBStderr writes the same to stderr. Redirection order matters.
const eightMiBStderr = `dd if=/dev/zero bs=1048576 count=8 >&2 2>/dev/null`

const claudeHelp = `case "$1" in --help) printf '%s\n' '--safe-mode' '--restricted' '--strict-mcp-config' '--tools' '--disallowedTools' '--disable-slash-commands' '--setting-sources'; exit 0;; esac
`

func writeFakeHarness(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatalf("write fake harness: %v", err)
	}
}

func fakeHarness(t *testing.T, name, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake harness is a shell script")
	}
	t.Setenv("GHOST_SCRATCH_DIR", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	bin := filepath.Join(t.TempDir(), name)
	writeFakeHarness(t, bin, script)
	return bin
}

// withCaps lowers both ceilings. maxHarnessOutputBytes stays above the fake
// probe answers, so only the model call can overrun it.
func withCaps(t *testing.T, n int) {
	t.Helper()
	oldOutput, oldLine := maxHarnessOutputBytes, maxOpencodeOutputLine
	maxHarnessOutputBytes, maxOpencodeOutputLine = n, n
	t.Cleanup(func() { maxHarnessOutputBytes, maxOpencodeOutputLine = oldOutput, oldLine })
}

type harnessBackend struct {
	name  string
	probe string
	reply string // shell that prints a valid answer "ok"
	call  func(bin string) (string, error)
}

var harnessBackends = []harnessBackend{
	{"claude", claudeHelp, `echo ok`, func(bin string) (string, error) {
		return NewCLIClientWithBinary(bin).Classify(context.Background(), "sys", "user")
	}},
	{"codex", `case "$1" in features) echo 'shell_tool stable true'; exit 0;; esac
`, `echo ok`, func(bin string) (string, error) {
		out, _, err := NewCodexClientWithBinary(bin).Reflect(context.Background(), "x")
		return out, err
	}},
	{"goose", "", `echo ok`, func(bin string) (string, error) {
		out, _, err := NewGooseClientWithBinary(bin).Reflect(context.Background(), "x")
		return out, err
	}},
	{"opencode", `case "$1" in --version) echo "opencode 1.0.0"; exit 0;; esac
`, `echo '{"type":"text","part":{"type":"text","text":"ok"}}'`, func(bin string) (string, error) {
		out, _, err := NewOpenCodeClientWithBinary(bin).Reflect(context.Background(), "x")
		return out, err
	}},
}

func assertRefusal(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, errHarnessOutputCeiling) {
		t.Fatalf("expected size refusal, got %.300q", fmt.Sprint(err))
	}
	msg := err.Error()
	if strings.Contains(msg, "probe") {
		t.Fatalf("refusal came from the probe, not the call: %.300q", msg)
	}
	if strings.Contains(msg, "\x00") || len(msg) > 400 {
		t.Fatalf("refusal echoes captured bytes (%d bytes): %.300q", len(msg), msg)
	}
}

func TestHarnessClients_RefuseOversizedStdout(t *testing.T) {
	for _, b := range harnessBackends {
		for name, emit := range map[string]string{
			// Fits the pipe buffer, so the child exits 0.
			"small overrun": `dd if=/dev/zero bs=16384 count=1 2>/dev/null`,
			"large overrun": eightMiB,
		} {
			t.Run(b.name+"/"+name, func(t *testing.T) {
				bin := fakeHarness(t, b.name, b.probe+emit)
				withCaps(t, 4096)
				_, err := b.call(bin)
				assertRefusal(t, err)
			})
		}
	}
}

// The issue's reproduction, against the shipped ceiling.
func TestHarnessClients_RefuseEightMiBAtDefaultCap(t *testing.T) {
	for _, b := range harnessBackends {
		if b.name == "opencode" {
			continue // its stdout ceiling is above 64 MiB
		}
		t.Run(b.name, func(t *testing.T) {
			_, err := b.call(fakeHarness(t, b.name, b.probe+eightMiB))
			assertRefusal(t, err)
		})
	}
}

func TestHarnessClients_NoisyStderrDoesNotFailTheCall(t *testing.T) {
	for _, b := range harnessBackends {
		t.Run(b.name, func(t *testing.T) {
			bin := fakeHarness(t, b.name, b.probe+eightMiBStderr+"\n"+b.reply)
			out, err := b.call(bin)
			if err != nil || strings.TrimSpace(out) != "ok" {
				t.Fatalf("got %q, %.300q", out, fmt.Sprint(err))
			}
		})
	}
}

func TestHarnessClients_FailureReportsStderrTail(t *testing.T) {
	for _, b := range harnessBackends {
		t.Run(b.name, func(t *testing.T) {
			bin := fakeHarness(t, b.name, b.probe+eightMiBStderr+"\necho final-diagnostic >&2\nexit 3")
			_, err := b.call(bin)
			if err == nil || !strings.Contains(err.Error(), "final-diagnostic") {
				t.Fatalf("expected the stderr tail, got %.300q", fmt.Sprint(err))
			}
			if errors.Is(err, errHarnessOutputCeiling) {
				t.Fatal("stderr overrun reported as a refusal")
			}
		})
	}
}

func TestRunHarnessCommandOutput_RefusesOversizedStdout(t *testing.T) {
	bin := fakeHarness(t, "probe", eightMiB)
	out, err := runHarnessCommandOutput(exec.Command(bin))
	assertRefusal(t, err)
	if len(out) != 0 {
		t.Fatalf("refused output still returned: %d bytes", len(out))
	}
}

// A probe's stderr is discarded, so a background child still holding it must not
// turn a clean exit into a WaitDelay failure.
func TestRunHarnessCommandOutput_IgnoresAHeldStderr(t *testing.T) {
	bin := fakeHarness(t, "probe", "sleep 5 >/dev/null &\necho 1.0.0")
	cmd := exec.CommandContext(context.Background(), bin)
	boundHarnessProcess(cmd)
	out, err := runHarnessCommandOutput(cmd)
	if err != nil || string(out) != "1.0.0\n" {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestTailBuffer_KeepsTheLastBytes(t *testing.T) {
	withCaps(t, 8)
	var b tailBuffer
	for _, s := range []string{"abc", "defghij", "klmnopqrstuvwxyz", "0123"} {
		n, err := b.Write([]byte(s))
		if n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
		if cap(b.buf) > 64 {
			t.Fatalf("buffer grew to %d", cap(b.buf))
		}
	}
	if got := b.String(); got != "wxyz0123" {
		t.Fatalf("got %q", got)
	}
}

func TestOpenCodeClient_AcceptsAReplyOverTheGeneralCeiling(t *testing.T) {
	reply := filepath.Join(t.TempDir(), "reply.json")
	text := strings.Repeat("a", 5<<20)
	if err := os.WriteFile(reply, []byte(`{"type":"text","part":{"type":"text","text":"`+text+`"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fakeHarness(t, "opencode", `case "$1" in --version) echo "opencode 1.0.0"; exit 0;; esac
cat '`+reply+`'`)
	out, _, err := NewOpenCodeClientWithBinary(bin).Reflect(context.Background(), "x")
	if err != nil || len(out) != len(text) {
		t.Fatalf("got %d bytes, %.300q", len(out), fmt.Sprint(err))
	}
}

func TestOpenCodeCleanup_AcceptsAFullSessionList(t *testing.T) {
	var list strings.Builder
	list.WriteByte('[')
	for i := range defaultSessionListLimit {
		if i > 0 {
			list.WriteByte(',')
		}
		fmt.Fprintf(&list, `{"id":"ses_%026d","title":"a session with an ordinary title %d","updated":1750000000000,"created":1750000000000,"projectId":"%040d","directory":"/home/user/src/some/project/checkout"}`, i, i, i)
	}
	list.WriteByte(']')
	if list.Len() <= maxHarnessOutputBytes {
		t.Fatalf("fixture too small to exercise the ceiling: %d", list.Len())
	}
	path := filepath.Join(t.TempDir(), "list.json")
	if err := os.WriteFile(path, []byte(list.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := fakeHarness(t, "opencode", `cat '`+path+`'`)
	res, err := CleanupOpenCodeSessions(context.Background(), bin, OpenCodeCleanupOptions{}, io.Discard)
	if err != nil || res.Listed != defaultSessionListLimit {
		t.Fatalf("listed %d, %v", res.Listed, err)
	}
}

func TestOpenCodeCleanup_ListRefusalNamesLimit(t *testing.T) {
	bin := fakeHarness(t, "opencode", eightMiB)
	withCaps(t, 4096)
	_, err := CleanupOpenCodeSessions(context.Background(), bin, OpenCodeCleanupOptions{Limit: 1}, io.Discard)
	assertRefusal(t, err)
	if !strings.Contains(err.Error(), "--limit") {
		t.Fatalf("refusal does not name --limit: %v", err)
	}
}

func TestOpenCodeCleanup_RefusesOversizedDeleteOutput(t *testing.T) {
	bin := fakeHarness(t, "opencode", eightMiB)
	runner := openCodeCleanupRunner{binary: bin, tempRoot: t.TempDir()}
	_, err := runner.run(context.Background(), []string{"session", "delete", "x"})
	assertRefusal(t, err)
}

// Cleanup reports only the start of stderr, so a truncated capture must be cut
// from its end first or the last diagnostic is lost.
func TestOpenCodeCleanup_FailureReportsStderrTail(t *testing.T) {
	bin := fakeHarness(t, "opencode", eightMiBStderr+"\necho final-diagnostic >&2\nexit 3")
	withCaps(t, 4096)
	runner := openCodeCleanupRunner{binary: bin, tempRoot: t.TempDir()}
	_, err := runner.run(context.Background(), []string{"session", "delete", "x"})
	if err == nil || !strings.Contains(err.Error(), "final-diagnostic") {
		t.Fatalf("expected the stderr tail, got %.300q", fmt.Sprint(err))
	}
	if errors.Is(err, errHarnessOutputCeiling) {
		t.Fatal("stderr overrun reported as a refusal")
	}
}
