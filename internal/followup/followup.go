// Package followup renders repair commands for resolve and supersede operations.
package followup

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/wcatz/ghost/internal/memory"
)

var bareShellWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._+-]*$`)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ReassessCommand renders the project-wide supersede repair command.
func ReassessCommand(projectName string, consensus int) string {
	return fmt.Sprintf("ghost supersede %s --reassess --consensus %d --apply",
		projectArg(projectName), consensus)
}

// WithdrawCommand renders a command to withdraw one named edge.
// nameable is false when the ids cannot be passed as --withdraw operands.
func WithdrawCommand(projectName, sourceID, targetID string) (cmd string, nameable bool) {
	if !withdrawOperandNameable(sourceID) || !withdrawOperandNameable(targetID) {
		return "", false
	}
	return fmt.Sprintf("ghost supersede %s --withdraw %s %s --apply",
		projectArg(projectName), shellQuote(sourceID), shellQuote(targetID)), true
}

func withdrawOperandNameable(id string) bool {
	if id == "" || strings.HasPrefix(id, "-") {
		return false
	}
	if _, withheld := memory.TokenGuardPlaceholder("id", id); withheld {
		return false
	}
	return true
}

func projectArg(projectName string) string {
	if _, withheld := memory.WithheldLabel("project", projectName); withheld {
		return "--project " + shellQuote("<project-withheld>")
	}
	if bareShellWord.MatchString(projectName) {
		return projectName
	}
	return "--project " + shellQuote(projectName)
}

// ResolveCommand renders a scoped resolve repair command for the given ids.
// It returns ids that require --only-file and ids that cannot be named on the command line.
func ResolveCommand(projectName string, ids []string) (cmd string, viaFile, unnameable []string) {
	project := projectArg(projectName)

	quoted := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, withheld := memory.TokenGuardPlaceholder("id", id); withheld {
			unnameable = append(unnameable, id)
			continue
		}
		switch {
		case strings.ContainsAny(id, "\n\r"):
			unnameable = append(unnameable, id)
		case strings.Contains(id, ","):
			viaFile = append(viaFile, id)
		default:
			quoted = append(quoted, shellQuote(id))
		}
	}
	if len(quoted) == 0 {
		return "", viaFile, unnameable
	}
	return fmt.Sprintf("ghost resolve %s --reassess --only %s --apply", project, strings.Join(quoted, ",")), viaFile, unnameable
}

// UnnameableCounts splits the uncarried ids into those holding a newline (which
// no selector form can carry) and token-shaped ids (which are withheld from the
// printed report by the token guard).
func UnnameableCounts(ids []string) (newline, token int) {
	for _, id := range ids {
		if _, withheld := memory.TokenGuardPlaceholder("id", id); withheld {
			token++
			continue
		}
		if strings.ContainsAny(id, "\n\r") {
			newline++
		}
	}
	return newline, token
}

// UnnameableExplanation states why each uncarried id was left out of a printed
// repair, keeping the no-form-can-carry claim to newline ids and saying a
// token-shaped id is only withheld from this report.
func UnnameableExplanation(ids []string) string {
	newline, token := UnnameableCounts(ids)
	var parts []string
	if newline > 0 {
		parts = append(parts, fmt.Sprintf("%d id(s) can be named by NO surface — the id holds a newline, which both --only (it splits on commas) and --only-file (one id per line) cannot carry. These memories stay resolved until the row is rewritten: delete and re-save the memory, or re-import it under an id with no newline", newline))
	}
	if token > 0 {
		parts = append(parts, fmt.Sprintf("%d id(s) are token-shaped and withheld from this report by the token guard; if you already know the full id, supply it directly to --only or --only-file to run the repair", token))
	}
	return strings.Join(parts, "; ")
}

// RenderUncarriedIDs renders the uncarried id buckets as indented lines.
func RenderUncarriedIDs(viaFile, unnameable []string) (viaFileText, unnameableText string) {
	return uncarriedIDLines(viaFile), uncarriedIDLines(unnameable)
}

func uncarriedIDLines(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	var b strings.Builder
	for _, id := range ids {
		fmt.Fprintf(&b, "    %s\n", memory.GuardedToken("id", id))
	}
	return b.String()
}
