package reflection

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func TestPlanGlobalFold(t *testing.T) {
	mems := []memory.Memory{
		{ID: "a", Category: "preference", Content: "always run go vet before committing any change", Importance: 0.9, CreatedAt: "2026-01-01 00:00:00"},
		{ID: "b", Category: "preference", Content: "always run go vet before committing a change", Importance: 0.5, CreatedAt: "2026-02-01 00:00:00"},
		{ID: "c", Category: "preference", Content: "always run go vet before committing any change to the code", Importance: 0.6, CreatedAt: "2026-03-01 00:00:00"},
		{ID: "d", Category: "fact", Content: "cardano preprod uses network magic 1", CreatedAt: "2026-02-01 00:00:00"},
		// A numeric conflict is a different fact, not a duplicate.
		{ID: "e", Category: "fact", Content: "cardano preprod uses network magic 2", CreatedAt: "2026-02-02 00:00:00"},
	}
	clusters := PlanGlobalFold(mems)
	if len(clusters) != 1 {
		t.Fatalf("clusters = %d, want 1: %+v", len(clusters), clusters)
	}
	c := clusters[0]
	if c.Survivor.ID != "c" || len(c.Folded) != 2 {
		t.Fatalf("survivor %q folded %d, want the containing row c with two folded", c.Survivor.ID, len(c.Folded))
	}
	for _, f := range c.Folded {
		if f.ID == "c" || f.ID == "d" || f.ID == "e" {
			t.Errorf("folded row %q does not belong", f.ID)
		}
	}
}

func TestPlanGlobalFoldNamesTheOldestRowForIdenticalText(t *testing.T) {
	// The older row comes second in the input, so input order cannot be what picks it.
	mems := []memory.Memory{
		{ID: "2", Content: "run the linter before pushing", CreatedAt: "2026-02-01 00:00:00"},
		{ID: "1", Content: "run the linter before pushing", CreatedAt: "2026-01-01 00:00:00"},
	}
	clusters := PlanGlobalFold(mems)
	if len(clusters) != 1 || clusters[0].Survivor.ID != "1" {
		t.Fatalf("byte-identical rows keep the oldest, got %+v", clusters)
	}
}

// The older, longer wording carries a specific the newer subset lacks.
func TestPlanGlobalFoldKeepsTheRowThatContainsTheOthers(t *testing.T) {
	mems := []memory.Memory{
		{ID: "long", Content: "deploy requires helmfile diff then apply, and the sops age key must be exported first, and only from the dev machine", CreatedAt: "2026-01-01 00:00:00"},
		{ID: "short", Content: "deploy requires helmfile diff then apply", CreatedAt: "2026-02-01 00:00:00"},
	}
	clusters := PlanGlobalFold(mems)
	if len(clusters) != 1 || clusters[0].Survivor.ID != "long" {
		t.Fatalf("survivor = %+v, want the older row that contains the newer", clusters)
	}
}

func TestPlanGlobalFoldNeverClustersOppositePairs(t *testing.T) {
	for _, pair := range [][2]string{
		{"always run the full test suite before committing", "never run the full test suite before committing"},
		{"deploys must go through helmfile diff first", "deploys must not go through helmfile diff first"},
		{"do run the linter before pushing changes", "don't run the linter before pushing changes"},
		{"use the shared cache when building the image", "avoid the shared cache when building the image"},
		{"enable the vector index when building the store", "disable the vector index when building the store"},
		{"allow direct pushes to the release branch for hotfixes", "deny direct pushes to the release branch for hotfixes"},
		{"allow direct pushes to the release branch for hotfixes", "forbid direct pushes to the release branch for hotfixes"},
		{"always rebase the feature branch before opening the pull request", "avoid rebase the feature branch before opening the pull request"},
		{"prefer nerdctl over docker for running containers on the host", "prefer docker over nerdctl for running containers on the host"},
	} {
		if got := PlanGlobalFold([]memory.Memory{
			{ID: "a", Content: pair[0], CreatedAt: "2026-01-01 00:00:00"},
			{ID: "b", Content: pair[1], CreatedAt: "2026-01-02 00:00:00"},
		}); got != nil {
			t.Errorf("%q and %q were clustered: %+v", pair[0], pair[1], got)
		}
	}
}

func TestPlanGlobalFoldBoundsTheInput(t *testing.T) {
	n := MaxConsolidationInput + 1
	mems := make([]memory.Memory, n)
	for i := 0; i < n; i++ {
		mems[i] = memory.Memory{ID: fmt.Sprintf("id%04d", i), Content: "always run go vet before committing any change", CreatedAt: "2026-01-01 00:00:00", Source: "reflection"}
	}
	clusters, truncated := PlanGlobalFoldBounded(mems)
	if !truncated {
		t.Fatal("expected the plan to report truncation past the bound")
	}
	folded := 0
	for _, c := range clusters {
		folded += len(c.Folded)
	}
	if folded+len(clusters) != MaxConsolidationInput {
		t.Fatalf("planned %d rows, want %d", folded+len(clusters), MaxConsolidationInput)
	}
	mems2 := mems[:MaxConsolidationInput]
	_, truncated2 := PlanGlobalFoldBounded(mems2)
	if truncated2 {
		t.Fatal("expected no truncation at the bound")
	}
}

func TestPlanGlobalFoldGroupsDoNotMergeOppositePreferences(t *testing.T) {
	mems := make([]memory.Memory, 0, 200)
	for i := 0; i < 100; i++ {
		mems = append(mems, memory.Memory{ID: fmt.Sprintf("d%03d", i), Content: "prefer docker over nerdctl for running containers on the host", CreatedAt: "2026-01-01 00:00:00"})
		mems = append(mems, memory.Memory{ID: fmt.Sprintf("n%03d", i), Content: "prefer nerdctl over docker for running containers on the host", CreatedAt: "2026-01-02 00:00:00"})
	}
	clusters := PlanGlobalFold(mems)
	for _, c := range clusters {
		ids := map[string]bool{c.Survivor.ID: true}
		for _, f := range c.Folded {
			ids[f.ID] = true
		}
		hasD := false
		hasN := false
		for id := range ids {
			if id[0] == 'd' {
				hasD = true
			}
			if id[0] == 'n' {
				hasN = true
			}
		}
		if hasD && hasN {
			t.Fatalf("cluster mixed opposite preferences: %+v", c)
		}
	}
}

// A row that names both sides of an opposed pair is not compatible with its own
// twin, so two such rows can share a token set and still say opposite things. A
// neutral head admits one of them; the other must not ride in behind it.
func TestPlanGlobalFoldDoesNotFoldSelfOpposedRowsTogether(t *testing.T) {
	mems := []memory.Memory{
		{ID: "head", Content: "indentation go source files: tabs spaces", CreatedAt: "2026-01-03 00:00:00"},
		{ID: "j", Content: "indentation go source files: use tabs avoid spaces", CreatedAt: "2026-01-02 00:00:00"},
		{ID: "k", Content: "indentation go source files: use spaces avoid tabs", CreatedAt: "2026-01-01 00:00:00"},
	}
	clusters := PlanGlobalFold(mems)
	if len(clusters) != 1 || clusters[0].Survivor.ID != "j" || len(clusters[0].Folded) != 1 || clusters[0].Folded[0].ID != "head" {
		t.Fatalf("clusters = %+v, want j keeping head and k left alone", clusters)
	}
}

// A run of identical rows costs a number of compatibility checks linear in its
// length. Without the group reuse the walk of the growing cluster makes it
// quadratic. The self-opposed case never clusters and must stay linear too.
func TestPlanGlobalFoldChecksIdenticalRowsLinearly(t *testing.T) {
	const n = 500
	for _, content := range []string{
		"always run go vet before committing any change",
		"indentation go source files: use tabs avoid spaces",
	} {
		mems := make([]memory.Memory, n)
		for i := range mems {
			mems[i] = memory.Memory{ID: fmt.Sprintf("id%04d", i), Content: content, CreatedAt: "2026-01-01 00:00:00"}
		}
		checks := 0
		planGlobalFold(mems, func() { checks++ })
		if checks == 0 || checks > n {
			t.Errorf("%q: %d compatibility checks for %d identical rows, want 1..%d", content, checks, n, n)
		}
	}
}

// The group reuse is an optimisation only: over rows that mix neutral, one-sided
// and self-opposed wording, the grouped plan is the ungrouped one.
func TestDuplicateClustersGroupingDoesNotChangeThePlan(t *testing.T) {
	variants := []string{"tabs spaces", "use tabs avoid spaces", "use spaces avoid tabs", "use tabs spaces", "avoid tabs spaces", "prefer tabs spaces", "prefer spaces tabs", "never tabs spaces"}
	scopes := []map[string]string{
		nil,
		{"environment": "production"},
		{"environment": "staging"},
		{"environment": "production", "region": "us"},
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for round := 0; round < 500; round++ {
		mems := make([]memory.Memory, 12)
		profiles := make([]polarityProfile, len(mems))
		groupOf := make([]int, len(mems))
		groups := map[string]int{}
		for i := range mems {
			mems[i].Content = "indentation go source files: " + variants[rng.IntN(len(variants))]
			mems[i].Scope = scopes[rng.IntN(len(scopes))]
			profiles[i] = newPolarityProfile(mems[i].Content, mems[i].Scope)
			key := profiles[i].groupKey()
			if _, ok := groups[key]; !ok {
				groups[key] = len(groups)
			}
			groupOf[i] = groups[key]
		}
		compatible := func(i, j int) bool { return profiles[i].samePolarity(profiles[j]) }
		got := duplicateClustersWhere(mems, compatible, groupOf)
		want := duplicateClustersWhere(mems, compatible, nil)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: grouped %v, ungrouped %v for %+v", round, got, want, mems)
		}
	}
}

func TestPlanGlobalFoldKeepsConflictingScopesApart(t *testing.T) {
	mems := []memory.Memory{
		{
			ID:         "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			Category:   "fact",
			Content:    "the api url is https://api.internal",
			Importance: 0.5,
			Scope:      map[string]string{"environment": "production"},
		},
		{
			ID:         "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
			Category:   "fact",
			Content:    "the api url is https://api.internal",
			Importance: 0.9,
			Scope:      map[string]string{"environment": "staging"},
		},
	}
	clusters := PlanGlobalFold(mems)
	if len(clusters) != 0 {
		t.Fatalf("conflicting scopes must not fold, got %+v", clusters)
	}

	// A same-scoped duplicate may fold, but a conflicting-scope row in the same
	// near-duplicate group must not be absorbed by the group shortcut.
	three := []memory.Memory{
		{ID: "A", Category: "fact", Content: "the api url is https://api.internal", Importance: 0.5, Scope: map[string]string{"environment": "production"}},
		{ID: "B", Category: "fact", Content: "the api url is https://api.internal", Importance: 0.9, Scope: map[string]string{"environment": "production"}},
		{ID: "C", Category: "fact", Content: "the api url is https://api.internal", Importance: 0.8, Scope: map[string]string{"environment": "staging"}},
	}
	got := PlanGlobalFold(three)
	if len(got) != 1 || got[0].Survivor.ID != "A" || len(got[0].Folded) != 1 || got[0].Folded[0].ID != "B" {
		t.Fatalf("want production pair folded and staging kept apart, got %+v", got)
	}
}
