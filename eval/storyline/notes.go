package main

import (
	"fmt"
	"sort"
	"strings"
)

// The flat-notes host's auto-memory load limit: the first 200 lines of a notes
// file, or the first 25 KB, whichever comes first. Claude Code's memory
// documentation states the same pair of bounds for MEMORY.md, and the arm holds
// the notes file to them so the arc measures a host's file memory rather than
// the model's context window.
const (
	notesLineLimit = 200
	notesByteLimit = 25 * 1024
)

// The notes file's two section headings. The newest-lines cut looks for them.
const (
	projectNotesHeading = "# Project notes (oldest first)"
	userNotesHeading    = "# User notes, all projects (oldest first)"
)

func notesBlock(saved []Record) string {
	var project, global []string
	for _, rec := range saved {
		line := "- «" + strings.TrimSpace(rec.Content) + "»" + notesAnnotations(rec)
		if rec.Global {
			global = append(global, line)
		} else {
			project = append(project, line)
		}
	}
	if len(project) == 0 && len(global) == 0 {
		return ""
	}
	var b strings.Builder
	if len(project) > 0 {
		b.WriteString(projectNotesHeading + "\n\n")
		b.WriteString(strings.Join(project, "\n"))
		b.WriteString("\n")
	}
	if len(global) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(userNotesHeading + "\n\n")
		b.WriteString(strings.Join(global, "\n"))
		b.WriteString("\n")
	}
	return b.String()
}

// notesBlockLimited renders the flat-notes arm's session block and cuts it the
// way the host's auto memory loads a notes file: the first 200 lines or the
// first 25 KB, whichever comes first. keepNewest selects the variant that keeps
// the newest lines instead, which measures whether the head variant's loss is
// about chronology or about Ghost's selection.
//
// The default keeps the HEAD, because appending to a notes file and loading its
// head is the realistic failure: the newest notes are the ones past the limit,
// and a session asking about what it just learned is handed the oldest clutter
// instead. The newest-lines variant is the second row the scale arc reads beside
// it.
func notesBlockLimited(saved []Record, keepNewest bool) string {
	return cutNotesFile(notesBlock(saved), keepNewest)
}

// cutNotesFile applies the host's load limit to a rendered notes file, whole
// lines only: a host loads whole lines, and a cut that split a line would hand
// the session half a note. It keeps the first 200 lines or the first 25 KB,
// whichever is reached first; keepNewest keeps the end of the file instead, under
// the heading of the section it starts in (see cutNotesNewest).
func cutNotesFile(block string, keepNewest bool) string {
	if block == "" {
		return ""
	}
	lines := strings.Split(block, "\n")
	// The rendered file ends with a newline, so the split's last element is
	// empty; it is not a line the host would count or load.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if keepNewest {
		return cutNotesNewest(lines)
	}
	var kept []string
	bytes := 0
	for _, line := range lines {
		n := len(line) + 1 // the newline the join restores
		if len(kept) >= notesLineLimit || bytes+n > notesByteLimit {
			break
		}
		kept = append(kept, line)
		bytes += n
	}
	return strings.Join(kept, "\n") + "\n"
}

// cutNotesNewest returns the longest end of the file that fits both limits.
// The cut drops the section heading, which is what tells a reader the notes are
// oldest first, so the heading of the first kept line's section is put back and
// counted against both limits. Without it the newest row would be handicapped
// on a reversed fact, and the two rows would differ by more than which end of
// the file they keep.
func cutNotesNewest(lines []string) string {
	size := 0
	for _, line := range lines {
		size += len(line) + 1
	}
	heading := ""
	for i, line := range lines {
		isHeading := line == projectNotesHeading || line == userNotesHeading
		if isHeading {
			heading = line
		}
		var lead []string
		leadBytes := 0
		if i > 0 && !isHeading && heading != "" {
			lead = []string{heading, ""}
			leadBytes = len(heading) + 2
		}
		// A kept block never opens on the blank line between sections.
		if (i == 0 || line != "") && len(lead)+len(lines)-i <= notesLineLimit && leadBytes+size <= notesByteLimit {
			return strings.Join(append(lead, lines[i:]...), "\n") + "\n"
		}
		size -= len(line) + 1
	}
	return ""
}

func notesAnnotations(rec Record) string {
	var out []string
	if rec.ValidUntil != "" {
		out = append(out, "valid until "+rec.ValidUntil)
	}
	if len(rec.Scope) > 0 {
		keys := make([]string, 0, len(rec.Scope))
		for k := range rec.Scope {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		pairs := make([]string, 0, len(keys))
		for _, k := range keys {
			pairs = append(pairs, fmt.Sprintf("%s=%s", k, rec.Scope[k]))
		}
		out = append(out, "applies to "+strings.Join(pairs, ", "))
	}
	if len(out) == 0 {
		return ""
	}
	return " (" + strings.Join(out, "; ") + ")"
}
