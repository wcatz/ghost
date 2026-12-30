package memory

import (
	"regexp"
	"testing"
)

// TestVetoKeepPatternList pins every entry in the named pattern lists to a
// minimal fixture that carries nothing else, in both directions: a pattern that
// stops matching (a typo, a dropped `(?i)`, a lost word boundary) or disappears
// fails here instead of silently weakening the veto, and an unlisted pattern
// fails too, so the list stays the audited set.
func TestVetoKeepPatternList(t *testing.T) {
	byName := map[string]*regexp.Regexp{}
	for _, p := range append(append(append([]vetoPattern{}, keepVetoImperatives...), keepVetoOpenMarkers...), keepVetoFixLanded...) {
		byName[p.pattern] = p.re
	}
	// pattern -> the shortest note that carries it and nothing else.
	want := map[string]string{
		"never":           "never run restore on one spindle",
		"do not":          "do not restart mithril-sync by hand",
		"don't":           "don\u2019t restart mithril-sync by hand",
		"must":            "the env var must be unset",
		"always":          "always archive the backup set first",
		"required":        "a rebase is required before the push",
		"not yet":         "the delete-blob path is not yet fixed",
		"outstanding":     "outstanding: nobody checked the restore path",
		"still pending":   "the reward-import fix is still pending review",
		"still open":      "the safety lesson is still open",
		"still stale":     "still stale: the runbook image tag",
		"unresolved":      "the env-var precedence question is unresolved",
		"todo":            "todo: document the one-spindle restore",
		"fixed in commit": "fixed in commit abc1234: the totals map is initialised before the loop",
	}

	if len(byName) != len(want) {
		t.Errorf("veto list has %d pattern(s), want %d — an entry was added, removed or renamed without a fixture",
			len(byName), len(want))
	}
	for name, fixture := range want {
		t.Run(name, func(t *testing.T) {
			re, ok := byName[name]
			if !ok {
				t.Fatalf("pattern %q is missing from the veto list", name)
			}
			if !re.MatchString(fixture) {
				t.Errorf("pattern %q (%s) does not match its own fixture %q", name, re, fixture)
			}
			// A pattern the list claims must also fire through the exported
			// gate, which is what both the resolve and reassess passes call.
			if _, vetoed := VetoKeep(fixture); !vetoed {
				t.Errorf("VetoKeep(%q) = false, want a veto from pattern %q", fixture, name)
			}
		})
	}
}
