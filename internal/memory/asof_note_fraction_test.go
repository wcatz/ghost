package memory

import (
	"strings"
	"testing"
	"time"
)

// TestAsOfNotesKeepFractionalInstant: the shared as_of sentences name the
// requested instant. Formatting with time.RFC3339 drops a fractional second, so
// the answer names an instant other than the one asked about.
func TestAsOfNotesKeepFractionalInstant(t *testing.T) {
	at := time.Date(2026, 1, 15, 12, 0, 0, 200_000_000, time.UTC)
	const want = "2026-01-15T12:00:00.2Z"
	notes := []struct {
		name string
		text string
	}{
		{"source note", AsOfSourceNote(at)},
		{"validity note", AsOfValidityNote(at, 0)},
		{"borrowed window note", AsOfBorrowedWindowNote(at)},
	}
	for _, note := range notes {
		if !strings.Contains(note.text, want) {
			t.Errorf("%s does not name the fractional instant %s: %s", note.name, want, note.text)
		}
	}
}
