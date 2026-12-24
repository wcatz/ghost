package reflection

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestExecuteOpsResolvesIDsToStoredSpelling pins that every id a response
// carries in a different case leaves executeOps in the spelling the store
// holds: merge sources, rewrite and drop ids, supersession targets and keeps.
// The response is accepted case-insensitively, so the records it produces have
// to name the stored rows for the replace to find their claims.
func TestExecuteOpsResolvesIDsToStoredSpelling(t *testing.T) {
	const (
		storedUpperA = "D20E133860CC4AFE38B485AD5371BA59"
		storedUpperB = "4FB5503C3BD92A6A3CACF854EE097A47"
		storedLowerC = "abcdef0123456789abcdef0123456789"
		storedLowerD = "0123456789abcdef0123456789abcdef"
		storedUpperE = "A639E7A7654D2FF555008CE53674BE19"
	)
	input := ReflectionInput{
		ProjectName: "ghost",
		ExistingMemories: []memory.Memory{
			opMem(storedUpperA, "fact", "the staging bastion forwards registry traffic through port 8443", 0.5),
			opMem(storedUpperB, "fact", "the staging bastion validates certificates before forwarding", 0.5),
			opMem(storedLowerC, "fact", "the staging bastion keeps a near-copy decision companion", 0.5),
			opMem(storedLowerD, "fact", "a fact a rewrite retypes", 0.5),
			opMem(storedUpperE, "fact", "a fact a supersession drops", 0.5),
		},
	}
	const (
		mergedText  = "the staging bastion validates certificates and forwards registry traffic through port 8443"
		rewriteText = "a fact the rewrite restates"
	)
	reply := `{"learned_context":"ctx","ops":[` +
		`"merge ` + strings.ToLower(storedUpperA) + `,` + strings.ToLower(storedUpperB) + ` -> ` + mergedText + `",` +
		`"keep ` + strings.ToUpper(storedLowerC) + `",` +
		`"rewrite ` + strings.ToLower(storedLowerD) + ` -> ` + rewriteText + `",` +
		`"drop ` + strings.ToLower(storedUpperE) + ` reason: superseded by ` + strings.ToUpper(storedLowerC) + `"` +
		`]}`

	result := opRun(t, input, reply)

	if len(result.Kept) != 1 || result.Kept[0] != storedLowerC {
		t.Errorf("Kept = %v, want the stored spelling %q", result.Kept, storedLowerC)
	}
	if len(result.Merges) != 1 {
		t.Fatalf("Merges = %+v, want one merge", result.Merges)
	}
	if got := result.Merges[0].IDs; len(got) != 2 || got[0] != storedUpperA || got[1] != storedUpperB {
		t.Errorf("merge IDs = %v, want the stored spellings [%s %s]", got, storedUpperA, storedUpperB)
	}
	if len(result.Drops) != 1 {
		t.Fatalf("Drops = %+v, want one supersession", result.Drops)
	}
	if d := result.Drops[0]; d.ID != storedUpperE || d.Successor != storedLowerC {
		t.Errorf("drop = %+v, want id %s and successor %s in stored spelling", d, storedUpperE, storedLowerC)
	}
	byID := make(map[string]Replacement, len(result.Replacements))
	for _, r := range result.Replacements {
		byID[r.ID] = r
	}
	if r, ok := byID[storedLowerD]; !ok || r.Text != rewriteText {
		t.Errorf("rewrite replacement = %+v, want %s replaced by %q", r, storedLowerD, rewriteText)
	}
	keptContent := input.ExistingMemories[2].Content
	if r, ok := byID[storedUpperE]; !ok || r.Text != keptContent {
		t.Errorf("supersession replacement = %+v, want %s replaced by the kept successor's text %q", r, storedUpperE, keptContent)
	}
	kept, ok := findMemory(result, keptContent)
	if !ok || kept.RestatesID != storedLowerC {
		t.Errorf("kept memory = %+v, want RestatesID %s", kept, storedLowerC)
	}
}
