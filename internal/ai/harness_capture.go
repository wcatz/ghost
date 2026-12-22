package ai

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os/exec"
)

// maxHarnessOutputBytes is the general ceiling on what Ghost holds of a harness
// child's stdout or stderr. Stdout past it refuses the run; stderr keeps its
// last bytes, and probes discard it. Two stdout captures need more and derive their own ceiling from
// it: opencodeStdoutLimit and sessionListLimitBytes. A var so tests can lower
// it, which means tests that do must not run in parallel.
var maxHarnessOutputBytes = 4 << 20

// sessionListBytesPerSession is the room one `opencode session list` entry is
// given. An entry carries a title and a directory path, both free-length.
const sessionListBytesPerSession = 4 << 10

var errHarnessOutputCeiling = errors.New("harness output exceeds the capture ceiling")

// opencodeStdoutLimit leaves room for one event line at the line ceiling plus
// the events around it, so parseOpenCodeOutput's ceiling stays reachable.
func opencodeStdoutLimit() int { return maxOpencodeOutputLine + maxHarnessOutputBytes }

func sessionListLimitBytes(sessions int) int {
	if sessions > math.MaxInt/sessionListBytesPerSession {
		return math.MaxInt
	}
	return max(maxHarnessOutputBytes, sessions*sessionListBytesPerSession)
}

// cappedBuffer holds a child's stdout up to limit bytes. The write that crosses
// it errors, which closes the pipe, and sets exceeded. The child's exit status
// then hides that error, so exceeded is what decides the refusal.
type cappedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if !b.exceeded && len(p) <= room {
		return b.buf.Write(p)
	}
	n := 0
	if !b.exceeded {
		n, _ = b.buf.Write(p[:room])
		b.exceeded = true
	}
	return n, errHarnessOutputCeiling
}

// verdict is the run's error given what the buffer saw: an overrun is a refusal
// whatever the exit status said.
func (b *cappedBuffer) verdict(err error) error {
	if !b.exceeded {
		return err
	}
	if err == nil || errors.Is(err, errHarnessOutputCeiling) {
		return fmt.Errorf("%w of %d bytes", errHarnessOutputCeiling, b.limit)
	}
	return fmt.Errorf("%w of %d bytes: %w", errHarnessOutputCeiling, b.limit, err)
}

// tailBuffer keeps the last maxHarnessOutputBytes of a child's stderr and never
// fails a write: diagnostics are read from the end, and a noisy harness with a
// good answer must not fail.
type tailBuffer struct {
	buf       []byte
	truncated bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n, limit := len(p), maxHarnessOutputBytes
	if len(p) > limit {
		p = p[len(p)-limit:]
		b.truncated = true
	}
	if drop := len(b.buf) + len(p) - limit; drop > 0 {
		b.buf = b.buf[:copy(b.buf, b.buf[drop:])]
		b.truncated = true
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

func (b *tailBuffer) String() string { return string(b.buf) }

// harnessCapture is one child's captured output.
type harnessCapture struct {
	stdout cappedBuffer
	stderr tailBuffer
}

// run attaches both captures to cmd and runs it through start.
func (c *harnessCapture) run(cmd *exec.Cmd, limit int, start func(*exec.Cmd) error) error {
	c.stdout.limit = limit
	cmd.Stdout = &c.stdout
	cmd.Stderr = &c.stderr
	return c.stdout.verdict(start(cmd))
}

// failure labels a failed run. A refusal carries none of the captured bytes.
func (c *harnessCapture) failure(label string, err error) error {
	if errors.Is(err, errHarnessOutputCeiling) {
		return fmt.Errorf("%s: %w", label, err)
	}
	return fmt.Errorf("%s: %w: %s", label, err, harnessFailureOutput(c.stdout.buf.String(), c.stderr.String()))
}
