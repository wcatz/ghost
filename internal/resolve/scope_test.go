package resolve

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// ids are 32 lowercase hex characters, the shape memory.Store's id column
// produces, so a prefix here is the same kind of thing an operator would paste
// from a report.
const (
	scopedA = "aaaaaaaabbbbccccddddeeeeffff0000"
	scopedB = "11111111222233334444555566667777"
	scopedC = "99999999888877776666555544443333"
	scopedD = "deadbeefcafebabe0123456789abcdef"
)

func scopedPool() []memory.Memory {
	return []memory.Memory{
		{ID: scopedA, Content: "note a"},
		{ID: scopedB, Content: "note b"},
		{ID: scopedC, Content: "note c"},
	}
}

func scopedIDs(ms []memory.Memory) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.ID
	}
	return out
}

func eqIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestScopeSelectsOnlyNamedMemories: --only is how a repair is pointed at the
// rows a supersede withdrawal actually touched. It must judge those rows and
// leave every other already-resolved row alone — the whole point of the flag is
// that an unscoped pass un-hides memories that were resolved for good reasons.
func TestScopeSelectsOnlyNamedMemories(t *testing.T) {
	for _, tc := range []struct {
		name string
		only []string
		want []string
	}{
		{"exact id", []string{scopedB}, []string{scopedB}},
		{"eight char prefix", []string{scopedC[:8]}, []string{scopedC}},
		{"two selectors", []string{scopedB, scopedC[:8]}, []string{scopedB, scopedC}},
		{"uppercase hex names the same row", []string{strings.ToUpper(scopedA[:8])}, []string{scopedA}},
		// Pool order, not selector order: the report has to read the same way
		// every run, and the store's own order is what the unscoped pass uses.
		{"selectors out of pool order", []string{scopedC, scopedA[:9]}, []string{scopedA, scopedC}},
		{"a repeated selector judges one row once", []string{scopedB, scopedB}, []string{scopedB}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, misses, err := Scope{Only: tc.only}.Select(scopedPool())
			if err != nil {
				t.Fatalf("Select(%v): %v", tc.only, err)
			}
			if len(misses) != 0 {
				t.Errorf("misses = %v, want none", misses)
			}
			if ids := scopedIDs(got); !eqIDs(ids, tc.want) {
				t.Errorf("Select(%v) = %v, want %v", tc.only, ids, tc.want)
			}
		})
	}
}

// TestScopeMissIsReportedNotFatal: an id that is not resolved, or not in this
// project, is something the operator typed wrong or something resolve has
// already cleared — not a reason to refuse the run. The rest of the scope is
// still judged, and the miss comes back so the report can name it (#698).
func TestScopeMissIsReportedNotFatal(t *testing.T) {
	got, misses, err := Scope{Only: []string{scopedB, "ffffffffffffffffffffffffffffffff"}}.Select(scopedPool())
	if err != nil {
		t.Fatalf("a selector that matches nothing must not fail the run: %v", err)
	}
	if ids := scopedIDs(got); !eqIDs(ids, []string{scopedB}) {
		t.Errorf("Select() = %v, want the one row that exists", ids)
	}
	if len(misses) != 1 {
		t.Fatalf("misses = %v, want exactly the unmatched selector", misses)
	}
	if misses[0].Spec != "ffffffffffffffffffffffffffffffff" {
		t.Errorf("misses[0].Spec = %q, want the selector the operator typed", misses[0].Spec)
	}
	if !strings.Contains(misses[0].Reason, "no already-resolved memory") {
		t.Errorf("misses[0].Reason = %q, must say the row was not found rather than why not", misses[0].Reason)
	}
}

func TestScopeSelectorErrors(t *testing.T) {
	for _, spec := range []string{" ", "zzzzzzzz", "abc"} {
		if _, _, err := (Scope{Only: []string{spec}}).Select(nil); err == nil {
			t.Errorf("selector %q: want an error", spec)
		}
	}
}

func TestScopeSelectorRefusalsWithholdTokenShapedIDs(t *testing.T) {
	tokenID := "ghp_a1B2c3D4e5F6a1B2c3D4e5F6a1B2c3D4e5F6"
	if _, _, err := (Scope{Only: []string{tokenID}}).Select(scopedPool()); err == nil {
		t.Fatal("a token-shaped non-hex selector was accepted")
	} else {
		msg := err.Error()
		if strings.Contains(msg, tokenID) || strings.Contains(msg, tokenID[:8]) {
			t.Fatalf("non-hex refusal leaked a token-shaped selector: %s", msg)
		}
		if !strings.Contains(msg, memory.RefusalArg("id", tokenID)) {
			t.Fatalf("non-hex refusal missing guarded selector: %s", msg)
		}
	}
	other := "ghp_Z9y8X7w6V5u4T3s2R1q0P9o8N7m6L5k4J3i2"
	got := abbreviate([]string{tokenID, other})
	for _, tok := range []string{tokenID, other} {
		if strings.Contains(got, tok) || strings.Contains(got, tok[:8]) {
			t.Fatalf("abbreviate leaked a token-shaped stored id or prefix: %s", got)
		}
	}
	placeholder, withheld := memory.TokenGuardPlaceholder("id", tokenID)
	if !withheld {
		t.Fatal("fixture token is not recognized by the guard")
	}
	if !strings.Contains(got, placeholder) {
		t.Fatalf("abbreviate missing token guard placeholder: %s", got)
	}
}
