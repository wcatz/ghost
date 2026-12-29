package main

import (
	"os"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/resolve"
	"github.com/wcatz/ghost/internal/supersede"
)

func TestLifecycleReportsWithholdTokenShapedMemoryID(t *testing.T) {
	const token = "ghp_a1B2c3D4e5F6a1B2c3D4e5F6a1B2c3D4e5F6"
	const ordinary = "A1B2C3D4E5F60718293A4B5C6D7E8F90"

	assertWithheld := func(t *testing.T, surface, out string) {
		t.Helper()
		placeholder, withheld := memory.TokenGuardPlaceholder("id", token)
		if !withheld {
			t.Fatal("fixture is not token-shaped to the guard")
		}
		if strings.Contains(out, token) || strings.Contains(out, token[:8]) {
			t.Errorf("%s printed the token-shaped memory id (or its prefix):\n%s", surface, out)
		}
		if !strings.Contains(out, placeholder) {
			t.Errorf("%s did not print the guard placeholder for the id:\n%s", surface, out)
		}
	}

	t.Run("shortID", func(t *testing.T) {
		assertWithheld(t, "shortID", shortID(token))
		if got := shortID(ordinary); got != ordinary[:8] {
			t.Errorf("shortID(ordinary) = %q, want %q", got, ordinary[:8])
		}
	})

	t.Run("memoryLines", func(t *testing.T) {
		out := memoryLines([]memory.Memory{{ID: token, Category: "gotcha", Content: "the deploy script is stale"}})
		assertWithheld(t, "memoryLines", out)
	})

	t.Run("resolveMarkReport", func(t *testing.T) {
		res := resolve.MarkResult{
			Resolved: 1, Marked: 1,
			Memories: []resolve.MarkedMemory{{ID: token, Category: "gotcha", Content: "the deploy script is stale", Marked: true}},
		}
		out := resolveMarkReport("proj", res, true)
		assertWithheld(t, "resolveMarkReport", out)
		for _, want := range []string{"withheld from this report by the token guard", "supply it directly to --only or --only-file"} {
			if !strings.Contains(out, want) {
				t.Errorf("resolveMarkReport missing truthful token explanation %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "No surface can name") || strings.Contains(out, "cannot be carried by --only") {
			t.Errorf("resolveMarkReport still claims a token-shaped id cannot be carried:\n%s", out)
		}
	})

	t.Run("supersedeWithdrawReport", func(t *testing.T) {
		res := supersede.WithdrawResult{
			Resolved: 1,
			Links: []supersede.WithdrawnLink{{
				SourceID: token, TargetID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
				Relation: "supersedes", LinkSource: "llm", Strength: 0.90,
			}},
		}
		out := supersedeWithdrawReport("proj", res, false)
		assertWithheld(t, "supersedeWithdrawReport", out)
	})

	t.Run("supersedeReassessReport", func(t *testing.T) {
		res := supersede.ReassessResult{
			Loaded: 1,
			Cyclic: []supersede.CyclicPair{{
				First:   supersede.CyclicEdge{SourceID: token, TargetID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"},
				Second:  supersede.CyclicEdge{SourceID: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", TargetID: token},
				Outcome: supersede.CycleUnoriented,
			}},
		}
		out := supersedeReassessReport("proj", res, false, nil, 0, 0)
		assertWithheld(t, "supersedeReassessReport", out)
	})

	t.Run("reassessHeldLines row id", func(t *testing.T) {
		out := reassessHeldLines([]resolve.HeldMemory{{
			Memory: memory.Memory{ID: token, Category: "gotcha", Content: "the deploy script is stale"},
			Holds:  []resolve.Hold{{Kind: resolve.HoldSupersedes, Holder: "e5e5e5e5f6f6a6a6b7b7c7c7d7d7e5e5"}},
		}})
		assertWithheld(t, "reassessHeldLines row id", out)
	})

	t.Run("reassessHeldLines holder", func(t *testing.T) {
		out := reassessHeldLines([]resolve.HeldMemory{{
			Memory: memory.Memory{ID: ordinary, Category: "gotcha", Content: "the deploy script is stale"},
			Holds:  []resolve.Hold{{Kind: resolve.HoldSupersedes, Holder: token}},
		}})
		assertWithheld(t, "reassessHeldLines holder", out)
	})

	t.Run("reassessMissLines", func(t *testing.T) {
		out := reassessMissLines(resolve.ReassessResult{Misses: []resolve.ScopeMiss{{
			Spec: token, Reason: "no already-resolved memory in this project has that id or prefix",
		}}})
		assertWithheld(t, "reassessMissLines", out)
	})

	t.Run("follow-up does not write token id to the id file", func(t *testing.T) {
		t.Setenv("GHOST_SCRATCH_DIR", t.TempDir())
		path, err := writeReassessTargets("proj", []string{token, ordinary}, "ghost supersede --withdraw --apply")
		if err != nil {
			t.Fatalf("writeReassessTargets: %v", err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if strings.Contains(string(raw), token) || strings.Contains(string(raw), token[:8]) {
			t.Errorf("the follow-up id file carries the token-shaped id:\n%s", raw)
		}
		out := supersedeReassessFollowup("proj", []string{token, ordinary}, path)
		assertWithheld(t, "supersedeReassessFollowup", out)
		if !strings.Contains(out, "withheld from this report by the token guard") {
			t.Errorf("supersedeReassessFollowup missing truthful token explanation:\n%s", out)
		}
		if strings.Contains(out, "No surface can name") || strings.Contains(out, "no form can carry") {
			t.Errorf("supersedeReassessFollowup still claims a token-shaped id cannot be carried:\n%s", out)
		}
	})
}
