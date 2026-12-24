package assemble

import (
	"context"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/wcatz/ghost/internal/memory"
)

func categoryCapPassiveRequest() Request {
	req := passiveRequest()
	req.Budget.Slices = []Slice{{
		Bucket:             "proj",
		MaxItems:           10,
		OverFetch:          10,
		CategoryCaps:       map[string]int{"fact": 1},
		BehaviorCategories: []string{"gotcha", "convention", "preference"},
	}}
	return req
}

func TestRunCategoryCapBackfillsAfterCoveredDropsAndRecordsDecision(t *testing.T) {
	rows := []memory.Candidate{
		candidate("f1", "proj", "fact", "database configuration pooling", 0.9),
		candidate("f2", "proj", "fact", "database configuration retry", 0.8),
		candidate("f3", "proj", "fact", "database configuration vacuum", 0.7),
	}
	req := categoryCapPassiveRequest()
	req.Covered = func(c memory.Candidate) bool { return c.ID == "f1" }
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

	if got := itemIDs(res.Items); !eq(got, []string{"f2"}) {
		t.Fatalf("items = %v, want [f2]: the covered top fact must leave room for the next uncovered fact", got)
	}
	var covered, capped bool
	for _, d := range res.Trace.Decisions {
		if d.ID == "f1" && !d.Kept && d.Stage == stagePredicates && d.Reason == ReasonHostInstructions {
			covered = true
		}
		if d.ID == "f3" && !d.Kept && d.Stage == stageBudget && d.Reason == reasonSliceBudget {
			capped = true
		}
	}
	if !covered {
		t.Errorf("covered row f1 has no host-instructions decision: %+v", res.Trace.Decisions)
	}
	if !capped {
		t.Errorf("capped row f3 has no budget decision: %+v", res.Trace.Decisions)
	}
}

func TestRunCategoryCapKeepsReplacementOfPinnedRow(t *testing.T) {
	otherpin := candidate("otherpin", "proj", "fact", "database configuration pooling", 0.95)
	otherpin.Pinned = true
	oldpin := candidate("oldpin", "proj", "fact", "database configuration retry", 0.4)
	oldpin.Pinned = true
	oldpin.SupersededBy = []string{"newrepl"}
	newrepl := candidate("newrepl", "proj", "fact", "database configuration vacuum", 0.6)
	newrepl.SupersederReserved = true
	extra := candidate("extra", "proj", "fact", "database configuration timeout", 0.2)

	res := run(t, &fakeRetriever{set: passiveSet(otherpin, oldpin, newrepl, extra)}, categoryCapPassiveRequest())
	kept := map[string]bool{}
	for _, it := range res.Items {
		kept[it.ID] = true
	}
	for _, id := range []string{"otherpin", "oldpin", "newrepl"} {
		if !kept[id] {
			t.Errorf("%s missing from the answer: %v — pinned rows and replacements of pinned rows that are not keep-forever are exempt from the category cap", id, itemIDs(res.Items))
		}
	}
	if kept["extra"] {
		t.Errorf("extra fact was carried past the category cap: %v", itemIDs(res.Items))
	}
	for _, it := range res.Items {
		if it.ID == "oldpin" && (len(it.SupersededBy) != 1 || it.SupersededBy[0] != "newrepl") {
			t.Errorf("oldpin SupersededBy = %v, want [newrepl] on the page", it.SupersededBy)
		}
	}
}

// A replacement that was itself replaced brings its own superseder, so no row
// the cap exemption adds is shown stale and unmarked.
func TestRunCategoryCapFollowsSupersedeChain(t *testing.T) {
	keep := candidate("keep", "proj", "fact", "database configuration pooling", 0.9)
	keep.Retention = memory.RetentionPersistent
	keep.SupersededBy = []string{"mid"}
	mid := candidate("mid", "proj", "fact", "database configuration retry", 0.6)
	mid.SupersededBy = []string{"newest"}
	newest := candidate("newest", "proj", "fact", "database configuration vacuum", 0.5)
	extra := candidate("extra", "proj", "fact", "database configuration timeout", 0.2)

	res := run(t, &fakeRetriever{set: passiveSet(keep, mid, newest, extra)}, categoryCapPassiveRequest())
	if got := itemIDs(res.Items); len(got) != 3 || slices.Contains(got, "extra") {
		t.Fatalf("items = %v, want keep, mid and newest", got)
	}
}

// A superseder the cap would have carried anyway keeps counting toward it, so
// the exemption does not open an extra slot.
func TestRunCategoryCapOpensNoSlotForCarriedReplacement(t *testing.T) {
	keep := candidate("keep", "proj", "fact", "database configuration pooling", 0.9)
	keep.Retention = memory.RetentionPersistent
	keep.SupersededBy = []string{"repl"}
	repl := candidate("repl", "proj", "fact", "database configuration retry", 0.6)
	extra := candidate("extra", "proj", "fact", "database configuration timeout", 0.2)
	req := categoryCapPassiveRequest()
	req.Budget.Slices[0].CategoryCaps = map[string]int{"fact": 2}

	res := run(t, &fakeRetriever{set: passiveSet(keep, repl, extra)}, req)
	if got := itemIDs(res.Items); len(got) != 2 || slices.Contains(got, "extra") {
		t.Fatalf("items = %v, want keep and repl", got)
	}
}

// A keep-forever row the cap itself drops does not pull its superseder in.
func TestRunCategoryCapIgnoresSupersederOfDroppedRow(t *testing.T) {
	top := candidate("top", "proj", "fact", "database configuration pooling", 0.9)
	keep := candidate("keep", "proj", "fact", "database configuration retry", 0.6)
	keep.Retention = memory.RetentionPersistent
	keep.SupersededBy = []string{"repl"}
	repl := candidate("repl", "proj", "fact", "database configuration vacuum", 0.5)

	res := run(t, &fakeRetriever{set: passiveSet(top, keep, repl)}, categoryCapPassiveRequest())
	if got := itemIDs(res.Items); !eq(got, []string{"top"}) {
		t.Fatalf("items = %v, want [top]", got)
	}
}

// A supersede link may cross categories, so an ordinary row in an uncapped
// category can be replaced by a note the cap would cut.
func TestRunCategoryCapKeepsSupersederOfOrdinaryRow(t *testing.T) {
	top := candidate("top", "proj", "fact", "database configuration pooling", 0.95)
	old := candidate("old", "proj", "gotcha", "database configuration retry", 0.7)
	old.SupersededBy = []string{"repl"}
	repl := candidate("repl", "proj", "fact", "database configuration vacuum", 0.6)

	res := run(t, &fakeRetriever{set: passiveSet(top, repl, old)}, categoryCapPassiveRequest())
	if got := itemIDs(res.Items); len(got) != 3 {
		t.Fatalf("items = %v, want top, repl and old", got)
	}
	for _, it := range res.Items {
		if it.ID == "old" && !eq(it.SupersededBy, []string{"repl"}) {
			t.Errorf("old SupersededBy = %v, want [repl]", it.SupersededBy)
		}
	}
}

// The newer note the lexical guess names is held the same way, so the older row
// keeps its maybe-replaced marker.
func TestRunCategoryCapKeepsMaybeReplacementOfCarriedRow(t *testing.T) {
	top := candidate("top", "proj", "fact", "database configuration pooling", 0.95)
	old := candidate("old", "proj", "gotcha", "database configuration retry", 0.7)
	old.MaybeReplacedBy = []string{"repl"}
	repl := candidate("repl", "proj", "fact", "database configuration vacuum", 0.6)

	res := run(t, &fakeRetriever{set: passiveSet(top, old, repl)}, categoryCapPassiveRequest())
	if got := itemIDs(res.Items); len(got) != 3 {
		t.Fatalf("items = %v, want top, old and repl", got)
	}
	for _, it := range res.Items {
		if it.ID == "old" && !eq(it.MaybeReplacedBy, []string{"repl"}) {
			t.Errorf("old MaybeReplacedBy = %v, want [repl]", it.MaybeReplacedBy)
		}
	}
}

// capBackfillRows is a bucket whose fact cap lets the older row "old" in from
// past the item limit: three or more capped facts rank above it.
func capBackfillRows(maybe bool, order ...string) []memory.Candidate {
	rows := make([]memory.Candidate, 0, len(order))
	for i, id := range order {
		category := "gotcha"
		switch {
		case id[0] == 'f':
			category = "fact"
		case id[0] == 'c':
			category = "convention"
		case id == "repl":
			category = "pattern"
		}
		c := candidate(id, "proj", category, "database configuration "+id, 0.9-float64(i)*0.05)
		if id == "old" {
			c.Retention = memory.RetentionPersistent
			if maybe {
				c.MaybeReplacedBy = []string{"repl"}
			} else {
				c.SupersededBy = []string{"repl"}
			}
		}
		rows = append(rows, c)
	}
	return rows
}

// A row the cap lets in from past the item limit is not carried when the item
// limit has no room for the newer note it names.
func TestRunCategoryCapCarriesNoBackfilledRowWithoutItsReplacement(t *testing.T) {
	for name, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
		t.Run(name, func(t *testing.T) {
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 3
			req.Budget.Slices[0].OverFetch = 10
			rows := capBackfillRows(maybe, "f1", "f2", "f3", "g1", "old", "repl")
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			got := itemIDs(res.Items)
			if slices.Contains(got, "old") && !slices.Contains(got, "repl") {
				t.Fatalf("items = %v: old is carried without repl", got)
			}
			if len(got) != 3 || !slices.Contains(got, "f1") || !slices.Contains(got, "g1") {
				t.Fatalf("items = %v, want f1, g1 and the freed slot filled", got)
			}
		})
	}
}

// With room for both, the backfilled row and its newer note are carried, and a
// maybe-replaced pair reads old then new although the older row ranked past the
// item limit before the cap.
func TestRunCategoryCapPlacesBackfilledRowByItsReplacement(t *testing.T) {
	req := categoryCapPassiveRequest()
	req.Budget.Slices[0].MaxItems = 4
	rows := capBackfillRows(true, "f1", "f2", "f3", "f4", "repl", "g1", "old")
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

	if got := itemIDs(res.Items); !eq(got, []string{"f1", "old", "repl", "g1"}) {
		t.Fatalf("items = %v, want [f1 old repl g1]", got)
	}
}

// The byte cap cuts the lowest-ranked row first, which is the newer note: the
// backfilled row leaves with it.
func TestRunCategoryCapByteCutTakesBackfilledRowWithItsReplacement(t *testing.T) {
	for name, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
		t.Run(name, func(t *testing.T) {
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 5
			req.Budget.MaxBytes = 4
			req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }
			rows := capBackfillRows(maybe, "f1", "f2", "g1", "c1", "old", "repl")
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			got := itemIDs(res.Items)
			if slices.Contains(got, "old") && !slices.Contains(got, "repl") {
				t.Fatalf("items = %v: old is carried without repl", got)
			}
			if !eq(got, []string{"f1", "g1", "c1"}) {
				t.Fatalf("items = %v, want [f1 g1 c1]", got)
			}
		})
	}
}

// A row the block without caps shows unmarked is not the cap's doing: the byte
// cut of its newer note leaves it on the page when a cap dropped another row.
func TestRunCategoryCapByteCutKeepsRowShownWithoutCaps(t *testing.T) {
	for name, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
		t.Run(name, func(t *testing.T) {
			rule := candidate("rule", "proj", "gotcha", "database configuration rule", 0.95)
			rule.Retention = memory.RetentionPersistent
			if maybe {
				rule.MaybeReplacedBy = []string{"note"}
			} else {
				rule.SupersededBy = []string{"note"}
			}
			rows := []memory.Candidate{
				rule,
				candidate("f1", "proj", "fact", "database configuration pooling", 0.8),
				candidate("f2", "proj", "fact", "database configuration retry", 0.7),
				candidate("c1", "proj", "convention", "database configuration vacuum", 0.6),
				candidate("note", "proj", "pattern", "database configuration timeout", 0.5),
			}
			for _, caps := range []map[string]int{nil, {"fact": 1}} {
				req := categoryCapPassiveRequest()
				req.Budget.Slices[0].CategoryCaps = caps
				req.Budget.MaxBytes = 1
				req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }

				res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
				if got := itemIDs(res.Items); !eq(got, []string{"rule"}) {
					t.Fatalf("caps %v: items = %v, want [rule]", caps, got)
				}
				cuts := map[string]int{}
				for _, d := range res.Trace.Decisions {
					if !d.Kept {
						cuts[d.ID]++
					}
				}
				for _, id := range []string{"f1", "f2", "c1", "note"} {
					if cuts[id] != 1 {
						t.Errorf("caps %v: %s has %d drop decisions, want 1: %+v", caps, id, cuts[id], res.Trace.Decisions)
					}
				}
			}
		})
	}
}

// capHoldRows builds rows in the given rank order: f* and n* are facts, c is a
// persistent gotcha naming n1 as its replacement, and the rest are gotchas.
func capHoldRows(maybe bool, ids ...string) []memory.Candidate {
	rows := make([]memory.Candidate, 0, len(ids))
	for i, id := range ids {
		category := "gotcha"
		if id[0] == 'f' || id[0] == 'n' {
			category = "fact"
		}
		row := candidate(id, "proj", category, "database configuration "+id, 0.95-float64(i)*0.05)
		if id == "c" {
			row.Retention = memory.RetentionPersistent
			if maybe {
				row.MaybeReplacedBy = []string{"n1"}
			} else {
				row.SupersededBy = []string{"n1"}
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// A note held past the cap for a row that then loses its own slot is not named
// by anything on the page, so the cap applies to it again.
func TestRunCategoryCapReleasesReplacementWhoseReferrerFallsOff(t *testing.T) {
	for name, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
		t.Run(name, func(t *testing.T) {
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 3
			rows := capHoldRows(maybe, "f1", "n1", "g1", "c", "x")
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			if got := itemIDs(res.Items); !eq(got, []string{"f1", "g1", "x"}) {
				t.Fatalf("items = %v, want [f1 g1 x]", got)
			}
		})
	}
}

// A pinned row is never banned: when it loses its slot to the note it names, the
// note is cut by the cap and the pinned row keeps the slot.
func TestRunCategoryCapKeepsPinnedReferrerOverItsReplacement(t *testing.T) {
	for name, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
		t.Run(name, func(t *testing.T) {
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 3
			rows := capHoldRows(maybe, "f1", "n1", "g1", "c")
			rows[3].Pinned = true
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			got := itemIDs(res.Items)
			if len(got) != 3 || !slices.Contains(got, "c") || slices.Contains(got, "n1") {
				t.Fatalf("items = %v, want f1, g1 and c without n1", got)
			}
		})
	}
}

// A byte cut that removes the only row naming a held note removes the note too.
// A maybe-replaced pair reads old then new, so there the cut takes the note
// first and the older row stays, as it does with no caps.
func TestRunCategoryCapByteCutReleasesHeldReplacement(t *testing.T) {
	for name, tc := range map[string]struct {
		maybe     bool
		want, cut []string
	}{
		"superseded":     {false, []string{"f1"}, []string{"n1", "c"}},
		"maybe_replaced": {true, []string{"f1", "c"}, []string{"n1"}},
	} {
		t.Run(name, func(t *testing.T) {
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 6
			req.Budget.MaxBytes = 2
			req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }
			rows := capHoldRows(tc.maybe, "f1", "n1", "c")
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			if got := itemIDs(res.Items); !eq(got, tc.want) {
				t.Fatalf("items = %v, want %v", got, tc.want)
			}
			cuts := map[string]int{}
			for _, d := range res.Trace.Decisions {
				if !d.Kept {
					cuts[d.ID]++
				}
			}
			for _, id := range tc.cut {
				if cuts[id] != 1 {
					t.Errorf("%s has %d drop decisions, want 1: %v", id, cuts[id], cuts)
				}
			}
		})
	}
}

// A held note keeps its own replacement: both stay while the row at the head of
// the chain is carried, and both leave when a byte cut removes it.
func TestRunCategoryCapHeldChainFollowsItsReferrer(t *testing.T) {
	for name, tc := range map[string]struct {
		maxBytes int
		want     []string
	}{
		"referrer carried": {0, []string{"f1", "n1", "n2", "c"}},
		"referrer cut":     {3, []string{"f1"}},
	} {
		t.Run(name, func(t *testing.T) {
			req := categoryCapPassiveRequest()
			rows := capHoldRows(false, "f1", "n1", "n2", "c")
			rows[1].SupersededBy = []string{"n2"}
			if tc.maxBytes > 0 {
				req.Budget.MaxBytes = tc.maxBytes
				req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }
			}
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

			if got := itemIDs(res.Items); !eq(got, tc.want) {
				t.Fatalf("items = %v, want %v", got, tc.want)
			}
		})
	}
}

// A byte cap never leaves a row the category cap let in on the page without the
// note it names: not when the note was held for another row, not when the slice
// bounds had already cut it, and not when the capped block needs no cut at all.
func TestRunCategoryCapByteCapStrandsNoRow(t *testing.T) {
	// ids are in rank order: f* and n* are facts, note's category varies.
	for name, tc := range map[string]struct {
		ids          []string
		noteCategory string
		maxItems     int
		maxBytes     int
		weights      map[string]int
		uncapped     []string
		want         []string
		// A maybe-replaced pair is placed old then new, which moves the rows
		// the byte cut takes.
		maybeUncapped []string
		maybeWant     []string
	}{
		"held note released by the byte cut": {
			ids: []string{"f1", "n1", "old", "note"}, noteCategory: "fact",
			maxItems: 6, maxBytes: 2,
			uncapped: []string{"f1", "n1"}, want: []string{"f1"},
			maybeUncapped: []string{"f1", "old"}, maybeWant: []string{"f1", "old"},
		},
		"note cut by the slice bounds": {
			ids: []string{"f1", "f2", "old", "g1", "note"}, noteCategory: "gotcha",
			maxItems: 3, maxBytes: 2,
			uncapped: []string{"f1", "f2"}, want: []string{"f1", "g1"},
			maybeUncapped: []string{"f1", "old"}, maybeWant: []string{"f1", "old"},
		},
		"capped block needs no cut": {
			ids: []string{"f1", "f2", "old", "g1", "note"}, noteCategory: "gotcha",
			maxItems: 3, maxBytes: 3, weights: map[string]int{"f2": 5},
			uncapped: []string{"f1"}, want: []string{"f1", "g1"},
			maybeUncapped: []string{"f1", "old", "note"}, maybeWant: []string{"f1", "old", "note"},
		},
	} {
		for form, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
			t.Run(name+"/"+form, func(t *testing.T) {
				rows := make([]memory.Candidate, 0, len(tc.ids))
				for i, id := range tc.ids {
					category := "gotcha"
					switch {
					case id == "note":
						category = tc.noteCategory
					case id[0] == 'f' || id[0] == 'n':
						category = "fact"
					}
					c := candidate(id, "proj", category, "database configuration "+id, 0.95-float64(i)*0.05)
					switch {
					case id == "old":
						c.Retention = memory.RetentionPersistent
						if maybe {
							c.MaybeReplacedBy = []string{"note"}
						} else {
							c.SupersededBy = []string{"note"}
						}
					case id == "note" && slices.Contains(tc.ids, "n1"):
						c.Retention = memory.RetentionPersistent
						if maybe {
							c.MaybeReplacedBy = []string{"n1"}
						} else {
							c.SupersededBy = []string{"n1"}
						}
					}
					rows = append(rows, c)
				}
				measure := func(items []Item, _ *Trace) int {
					n := 0
					for _, it := range items {
						n += max(1, tc.weights[it.ID])
					}
					return n
				}
				for _, capped := range []bool{false, true} {
					req := categoryCapPassiveRequest()
					req.Budget.Slices[0].MaxItems = tc.maxItems
					if !capped {
						req.Budget.Slices[0].CategoryCaps = nil
					}
					req.Budget.MaxBytes = tc.maxBytes
					req.Budget.Measure = measure
					res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)

					want, other := tc.uncapped, tc.maybeUncapped
					if capped {
						want, other = tc.want, tc.maybeWant
					}
					if maybe {
						want = other
					}
					if got := itemIDs(res.Items); !eq(got, want) {
						t.Errorf("capped=%v: items = %v, want %v", capped, got, want)
					}
				}
			})
		}
	}
}

// The same rule for a maybe-replaced chain, where placing the pairs old then new
// lets the cap bring in a row whose note is itself cut.
func TestRunCategoryCapByteCapStrandsNoMaybeReplacedChainRow(t *testing.T) {
	rows := []memory.Candidate{
		candidate("f1", "proj", "fact", "database configuration pooling", 0.95),
		candidate("g1", "proj", "gotcha", "database configuration retry", 0.9),
		candidate("g2", "proj", "gotcha", "database configuration vacuum", 0.85),
		candidate("f2", "proj", "fact", "database configuration timeout", 0.8),
		candidate("g3", "proj", "gotcha", "database configuration cursor", 0.75),
	}
	rows[1].MaybeReplacedBy = []string{"f2"}
	rows[3].MaybeReplacedBy = []string{"g3"}
	rows[4].MaybeReplacedBy = []string{"g1"}
	rows[4].Retention = memory.RetentionPersistent

	for _, tc := range []struct {
		caps map[string]int
		want []string
	}{
		{nil, []string{"f1", "f2"}},
		{map[string]int{"fact": 1}, []string{"f1"}},
	} {
		req := categoryCapPassiveRequest()
		req.Budget.Slices[0].MaxItems = 5
		req.Budget.Slices[0].CategoryCaps = tc.caps
		req.Budget.MaxBytes = 2
		req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }

		res := run(t, &fakeRetriever{set: passiveSet(slices.Clone(rows)...)}, req)
		if got := itemIDs(res.Items); !eq(got, tc.want) {
			t.Errorf("caps %v: items = %v, want %v", tc.caps, got, tc.want)
		}
	}
}

// With no cap that acts, a row naming a note the slice bounds left out is cut
// by the byte fit in rank order, the same as any other row. Removing it first
// would free its bytes for rows ranked under it.
func TestRunNoActingCategoryCapByteCutKeepsRankOrder(t *testing.T) {
	configs := map[string]map[string]int{
		"no caps":           nil,
		"cap on no row":     {"decision": 1},
		"cap never reached": {"fact": 10},
	}
	for name, caps := range configs {
		for _, maybe := range []bool{false, true} {
			naming := candidate("r1", "proj", "fact", "database configuration retry", 0.8)
			if maybe {
				naming.MaybeReplacedBy = []string{"late"}
			} else {
				naming.SupersededBy = []string{"late"}
			}
			rows := []memory.Candidate{
				candidate("r0", "proj", "fact", "database configuration pooling", 0.9),
				naming,
				candidate("r2", "proj", "fact", "database configuration vacuum", 0.7),
				candidate("r3", "proj", "fact", "database configuration timeout", 0.6),
				candidate("late", "proj", "fact", "database configuration backup", 0.5),
			}
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].CategoryCaps = caps
			req.Budget.Slices[0].MaxItems = 4
			req.Budget.MaxBytes = 3
			req.Budget.Measure = func(items []Item, _ *Trace) int {
				n := 0
				for _, it := range items {
					n++
					if it.ID == "r1" {
						n += 9
					}
				}
				return n
			}

			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
			if got := itemIDs(res.Items); !eq(got, []string{"r0"}) {
				t.Errorf("%s, maybe %v: items = %v, want [r0]", name, maybe, got)
			}
		}
	}
}

// The comparison block the byte fit builds carries the bound counts of its own
// walk, not those of the capped block.
func TestRunBudgetComparisonCountsItsOwnBoundCuts(t *testing.T) {
	rows := []memory.Candidate{
		candidate("f1", "proj", "fact", "database configuration pooling", 0.9),
		candidate("f2", "proj", "fact", "database configuration retry", 0.8),
		candidate("f3", "proj", "fact", "database configuration vacuum", 0.7),
		candidate("f4", "proj", "fact", "database configuration timeout", 0.6),
		candidate("g1", "proj", "gotcha", "database configuration backup", 0.5),
	}
	items := make([]Item, len(rows))
	for i, c := range rows {
		items[i] = Item{ID: c.ID, ProjectID: c.ProjectID, Bucket: "proj", Content: "x", Bytes: 1}
	}
	req := categoryCapPassiveRequest()
	req.Budget.Slices[0].MaxItems = 4
	req.Budget.MaxItems = 3
	p := &pipeline{
		req:            req,
		passive:        true,
		trace:          newTrace(req, passiveSet(rows...)),
		rows:           rows,
		items:          items,
		droppedBy:      map[string]int{},
		droppedByBound: map[string]int{},
		dropped:        map[string]string{},
	}
	runBudget(p)

	if p.uncapped == nil {
		t.Fatal("no comparison block, though the cap changed the selection")
	}
	// Capped: f2, f3 and f4 over the cap, leaving f1 and g1 under both bounds.
	// Uncapped: g1 over the slice bound, then f4 over the total bound.
	for _, want := range []struct {
		name  string
		got   map[string]int
		items int
		total int
	}{
		{"capped", p.droppedByBound, 3, 0},
		{"comparison", p.uncapped.droppedByBound, 1, 1},
	} {
		if want.got[boundSliceItems] != want.items || want.got[boundTotalItems] != want.total {
			t.Errorf("%s bound counts = %v, want slice items %d and total %d", want.name, want.got, want.items, want.total)
		}
	}
}

// A byte cut that would take rows the block without caps shows falls on a row
// only the caps let in instead. A reserve does not shield such a row when the
// cut would remove it anyway, and does when the row would have stayed.
func TestRunCategoryCapByteCutTakesCapOnlyRowBeforeShownRows(t *testing.T) {
	for name, tc := range map[string]struct {
		maxItems int
		ids      []string
		reserved string
		maxBytes int
		caps     map[string]int
		want     []string
	}{
		"no caps":                  {maxItems: 3, maxBytes: 2, ids: []string{"r0", "r1", "r2", "r3", "r4"}, want: []string{"r3", "r0"}},
		"capped":                   {maxItems: 3, maxBytes: 2, ids: []string{"r0", "r1", "r2", "r3", "r4"}, caps: map[string]int{"fact": 1}, want: []string{"r3", "r0"}},
		"reserved row goes anyway": {maxItems: 3, maxBytes: 2, ids: []string{"r0", "r1", "r2", "r3", "r4"}, reserved: "r4", caps: map[string]int{"fact": 1}, want: []string{"r3", "r0"}},
		"reserved row would stay":  {maxItems: 4, maxBytes: 3, ids: []string{"r0", "r1", "r2", "r3", "r4", "x"}, reserved: "x", caps: map[string]int{"fact": 1}, want: []string{"x"}},
	} {
		t.Run(name, func(t *testing.T) {
			rows := make([]memory.Candidate, 0, len(tc.ids))
			for i, id := range tc.ids {
				category, project := "fact", "proj"
				if id == "r3" || id == "r4" || id == "x" {
					category = "gotcha"
				}
				if id == tc.reserved {
					project = "other"
				}
				c := candidate(id, project, category, "database configuration "+id, 0.95-float64(i)*0.05)
				c.FetchedBy = "proj"
				switch id {
				case "r2", "r3":
					c.MaybeReplacedBy = []string{"r0"}
				case "r4":
					c.MaybeReplacedBy = []string{"r3"}
				}
				rows = append(rows, c)
			}
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = tc.maxItems
			req.Budget.Slices[0].CategoryCaps = tc.caps
			req.Budget.MaxBytes = tc.maxBytes
			req.Budget.KeepPinned = true
			if tc.reserved != "" {
				req.Budget.ReserveByProject = map[string]int{"other": 1}
			}
			req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }

			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
			if got := itemIDs(res.Items); !eq(got, tc.want) {
				t.Errorf("items = %v, want %v", got, tc.want)
			}
		})
	}
}

// A byte cut on a row the block without caps shows, which would only go on to
// remove a row the caps let in, falls on the cap-only row alone and keeps the
// shown one.
func TestRunCategoryCapByteCutKeepsShownRowOverCapOnlyCascade(t *testing.T) {
	for name, caps := range map[string]map[string]int{
		"no caps": nil,
		"capped":  {"fact": 1},
	} {
		t.Run(name, func(t *testing.T) {
			rows := []memory.Candidate{
				candidate("r0", "proj", "gotcha", "database configuration pooling", 0.9),
				candidate("r1", "proj", "fact", "database configuration retry", 0.8),
				candidate("r2", "proj", "fact", "database configuration vacuum", 0.7),
				candidate("r3", "proj", "gotcha", "database configuration timeout", 0.6),
			}
			rows[0].MaybeReplacedBy = []string{"r1"}
			rows[3].MaybeReplacedBy = []string{"r0"}
			for i := range rows {
				rows[i].Retention = "persistent"
			}
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 3
			req.Budget.Slices[0].CategoryCaps = caps
			req.Budget.MaxBytes = 1
			req.Budget.KeepPinned = true
			req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }

			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
			if got := itemIDs(res.Items); !eq(got, []string{"r0"}) {
				t.Errorf("items = %v, want [r0]", got)
			}
		})
	}
}

// A byte cut on a row the block without caps shows falls on a row only the caps
// let in even where cutting the shown row would remove nothing else.
func TestRunCategoryCapByteCutTakesCapOnlyRowWithoutCascade(t *testing.T) {
	for name, caps := range map[string]map[string]int{
		"no caps": nil,
		"capped":  {"fact": 1},
	} {
		t.Run(name, func(t *testing.T) {
			categories := []string{"fact", "gotcha", "gotcha", "fact", "gotcha", "fact"}
			replacedBy := map[string]string{"r2": "r1", "r4": "r5", "r5": "r0"}
			rows := make([]memory.Candidate, 0, len(categories))
			for i, category := range categories {
				id := "r" + strconv.Itoa(i)
				c := candidate(id, "proj", category, "database configuration "+id, 0.95-float64(i)*0.05)
				c.Retention = "persistent"
				if by := replacedBy[id]; by != "" {
					c.MaybeReplacedBy = []string{by}
				}
				rows = append(rows, c)
			}
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = 5
			req.Budget.Slices[0].CategoryCaps = caps
			req.Budget.MaxBytes = 2
			req.Budget.KeepPinned = true
			req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }

			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
			if got := itemIDs(res.Items); !eq(got, []string{"r0", "r2"}) {
				t.Errorf("items = %v, want [r0 r2]", got)
			}
		})
	}
}

// Any one carried replacement keeps a row marked, so a cap holds no more of
// them than that. A guessed replacement does not stand in for a supersede link.
func TestRunCategoryCapHoldsOnlyTheReplacementNeeded(t *testing.T) {
	type link struct{ superseded, maybe []string }
	for name, tc := range map[string]struct {
		ids      []string
		links    map[string]link
		maxItems int
		maxBytes int
		want     []string
	}{
		"superseder already carried": {
			ids:   []string{"f1", "old", "f2"},
			links: map[string]link{"old": {superseded: []string{"f1", "f2"}}},
			want:  []string{"f1", "old"},
		},
		"maybe replacement already carried": {
			ids:   []string{"f1", "old", "f2"},
			links: map[string]link{"old": {maybe: []string{"f1", "f2"}}},
			want:  []string{"f1", "old"},
		},
		"none carried holds the best ranked": {
			ids:   []string{"f0", "old", "f1", "f2"},
			links: map[string]link{"old": {superseded: []string{"f2", "f1"}}},
			want:  []string{"f0", "old", "f1"},
		},
		"one note serves two rows": {
			ids: []string{"f0", "old", "older", "f1", "f2"},
			links: map[string]link{
				"old":   {superseded: []string{"f1", "f2"}},
				"older": {superseded: []string{"f2"}},
			},
			want: []string{"f0", "old", "older", "f2"},
		},
		"guess carried, superseder missing": {
			ids:   []string{"f1", "old", "f2"},
			links: map[string]link{"old": {superseded: []string{"f2"}, maybe: []string{"f1"}}},
			want:  []string{"f1", "old", "f2"},
		},
		"superseder carried, guess missing": {
			ids:   []string{"f1", "old", "f2"},
			links: map[string]link{"old": {superseded: []string{"f1"}, maybe: []string{"f2"}}},
			want:  []string{"f1", "old"},
		},
		"other referrer pushed off by the item bound": {
			ids: []string{"f1", "f2", "old", "other"},
			links: map[string]link{
				"old":   {superseded: []string{"f1", "f2"}},
				"other": {superseded: []string{"f2"}},
			},
			maxItems: 3,
			want:     []string{"f1", "old"},
		},
		"other referrer cut by the byte fit": {
			ids: []string{"f1", "old", "f2", "other"},
			links: map[string]link{
				"old":   {superseded: []string{"f1", "f2"}},
				"other": {superseded: []string{"f2"}},
			},
			maxBytes: 3,
			want:     []string{"f1", "old"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := make([]memory.Candidate, 0, len(tc.ids))
			for i, id := range tc.ids {
				category := "gotcha"
				if id[0] == 'f' {
					category = "fact"
				}
				c := candidate(id, "proj", category, "database configuration "+id, 0.95-float64(i)*0.05)
				c.Retention = memory.RetentionPersistent
				c.SupersededBy, c.MaybeReplacedBy = tc.links[id].superseded, tc.links[id].maybe
				rows = append(rows, c)
			}
			req := categoryCapPassiveRequest()
			if tc.maxItems > 0 {
				req.Budget.Slices[0].MaxItems = tc.maxItems
			}
			if tc.maxBytes > 0 {
				req.Budget.MaxBytes = tc.maxBytes
				req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }
			}

			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
			got, want := itemIDs(res.Items), slices.Clone(tc.want)
			slices.Sort(got)
			slices.Sort(want)
			if !eq(got, want) {
				t.Errorf("items = %v, want %v in any order", got, want)
			}
		})
	}
}

// A byte cut that would take a row through a chain of replacements is answered
// with the block fitted without caps: the cap costs no row that block shows.
func TestRunCategoryCapByteFitCascadeKeepsRowsShownWithoutCaps(t *testing.T) {
	for name, maybe := range map[string]bool{"superseded": false, "maybe_replaced": true} {
		t.Run(name, func(t *testing.T) {
			rows := []memory.Candidate{
				candidate("f0", "proj", "fact", "database configuration pooling", 0.95),
				candidate("f1", "proj", "fact", "database configuration retry", 0.9),
				candidate("g3", "proj", "gotcha", "database configuration vacuum", 0.85),
				candidate("f4", "proj", "fact", "database configuration timeout", 0.8),
			}
			for i, ids := range map[int][]string{0: {"f1", "g3"}, 2: {"f4"}} {
				if maybe {
					rows[i].MaybeReplacedBy = ids
				} else {
					rows[i].SupersededBy = ids
				}
			}
			for _, caps := range []map[string]int{nil, {"fact": 1}} {
				req := categoryCapPassiveRequest()
				req.Budget.Slices[0].MaxItems = 7
				req.Budget.Slices[0].CategoryCaps = caps
				req.Budget.MaxBytes = 2
				req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }

				res := run(t, &fakeRetriever{set: passiveSet(slices.Clone(rows)...)}, req)
				got := itemIDs(res.Items)
				slices.Sort(got)
				if !eq(got, []string{"f0", "f1"}) {
					t.Errorf("caps %v: items = %v, want f0 and f1", caps, got)
				}
			}
		})
	}
}

// A cap never empties a block of the rule the block without caps shows.
func TestRunCategoryCapByteFitKeepsTopRule(t *testing.T) {
	weights := map[string]int{"r0": 2, "r2": 3}
	rows := []memory.Candidate{
		candidate("r0", "proj", "gotcha", "database configuration pooling", 0.95),
		candidate("r1", "proj", "fact", "database configuration retry", 0.9),
		candidate("r2", "proj", "fact", "database configuration vacuum", 0.85),
		candidate("r3", "proj", "decision", "database configuration timeout", 0.8),
	}
	rows[2].SupersederReserved = true
	rows[2].MaybeReplacedBy = []string{"r0"}

	req := categoryCapPassiveRequest()
	req.Budget.Slices[0].MaxItems = 2
	req.Budget.MaxBytes = 2
	req.Budget.Measure = func(items []Item, _ *Trace) int {
		n := 0
		for _, it := range items {
			n += max(1, weights[it.ID])
		}
		return n
	}

	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
	if got := itemIDs(res.Items); !eq(got, []string{"r0"}) {
		t.Errorf("items = %v, want [r0]", got)
	}
	// The answer is the block without caps, and carries its whole trace.
	var got []string
	for _, s := range res.Trace.Stages {
		got = append(got, s.Stage)
	}
	var want []string
	for _, st := range stages {
		want = append(want, st.name)
	}
	want = append(want, stageResponseFit)
	if !eq(got, want) {
		t.Errorf("trace stages = %v, want %v", got, want)
	}
}

// A row in a bucket with no slice is bounded by nothing, so it is never banned
// for losing its note to the caps: Run returns, with the row still marked.
func TestRunCategoryCapReturnsForUnslicedRowLosingItsNote(t *testing.T) {
	rows := []memory.Candidate{
		candidate("f1", "proj", "fact", "aaaaaaaaaa", 0.95),
		candidate("f2", "proj", "fact", "bbbbbbbbbb", 0.9),
		candidate("g", "proj", "gotcha", "ccccccccccccccc", 0.85),
		candidate("n", "proj", "fact", "ddddd", 0.8),
		candidate("old", "other", "fact", "eeeee", 0.75),
	}
	rows[4].SupersededBy = []string{"n"}
	req := categoryCapPassiveRequest()
	req.Budget.Slices[0].MaxBytes = 25

	type answer struct {
		res Result
		err error
	}
	done := make(chan answer, 1)
	go func() {
		res, err := Run(context.Background(), &fakeRetriever{set: passiveSet(rows...)}, req)
		done <- answer{res, err}
	}()
	select {
	case a := <-done:
		if a.err != nil {
			t.Fatalf("Run: %v", a.err)
		}
		if got := itemIDs(a.res.Items); !eq(got, []string{"f1", "f2", "n", "old"}) {
			t.Errorf("items = %v, want [f1 f2 n old]", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

// Exempt rows that the byte fit then cuts do not leave the cap used up.
func TestRunCategoryCapUnshownExemptRowsCostNoRow(t *testing.T) {
	weights := map[string]int{"r1": 2, "r2": 2}
	rows := []memory.Candidate{
		candidate("r0", "proj", "fact", "database configuration pooling", 0.95),
		candidate("r1", "proj", "fact", "database configuration retry", 0.9),
		candidate("r2", "proj", "fact", "database configuration vacuum", 0.85),
	}
	rows[1].Pinned = true
	rows[2].SupersederReserved = true

	req := categoryCapPassiveRequest()
	req.Budget.MaxBytes = 1
	req.Budget.Measure = func(items []Item, _ *Trace) int {
		n := 0
		for _, it := range items {
			n += max(1, weights[it.ID])
		}
		return n
	}

	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
	if got := itemIDs(res.Items); !eq(got, []string{"r0"}) {
		t.Errorf("items = %v, want [r0]", got)
	}
	budgetStages := 0
	for _, s := range res.Trace.Stages {
		if s.Stage == stageBudget {
			budgetStages++
		}
	}
	if budgetStages != 1 {
		t.Errorf("trace has %d budget stages, want 1", budgetStages)
	}
}

// Over small random row sets with no reserve, every row the block without caps
// shows within its cap is in the capped block too.
func TestRunCategoryCapNeverCostsARowShownWithoutCaps(t *testing.T) {
	categories := []string{"fact", "fact", "gotcha", "decision", "pattern"}
	for seed := range uint64(20000) {
		rng := rand.New(rand.NewPCG(seed, 1))
		rows := make([]memory.Candidate, 2+rng.IntN(6))
		weights := map[string]int{}
		for i := range rows {
			id := "r" + strconv.Itoa(i)
			rows[i] = candidate(id, "proj", categories[rng.IntN(len(categories))], "database configuration "+id, 0.95-float64(i)*0.05)
			rows[i].Pinned = rng.IntN(8) == 0
			rows[i].SupersederReserved = rng.IntN(8) == 0
			if rng.IntN(3) == 0 {
				rows[i].Retention = memory.RetentionPersistent
			}
			weights[id] = 1 + rng.IntN(5)/3*(1+rng.IntN(2))
		}
		for i := range rows {
			if rng.IntN(5) > 1 {
				continue
			}
			var ids []string
			for range 1 + rng.IntN(2) {
				if j := rng.IntN(len(rows)); j != i {
					ids = append(ids, rows[j].ID)
				}
			}
			if rng.IntN(2) == 0 {
				rows[i].SupersededBy = ids
			} else {
				rows[i].MaybeReplacedBy = ids
			}
		}
		caps := map[string]int{"fact": 1 + rng.IntN(2), "decision": 1}
		maxItems, total, maxBytes := 1+rng.IntN(7), rng.IntN(8), rng.IntN(7)
		keepPinned := rng.IntN(2) == 0

		fit := func(caps map[string]int) []Item {
			req := categoryCapPassiveRequest()
			req.Budget.Slices[0].MaxItems = maxItems
			req.Budget.Slices[0].CategoryCaps = caps
			req.Budget.MaxItems = total
			req.Budget.MaxBytes = maxBytes
			req.Budget.KeepPinned = keepPinned
			req.Budget.Measure = func(items []Item, _ *Trace) int {
				n := 0
				for _, it := range items {
					n += weights[it.ID]
				}
				return n
			}
			return run(t, &fakeRetriever{set: passiveSet(slices.Clone(rows)...)}, req).Items
		}
		plain, capped := fit(nil), fit(caps)

		byID := map[string]memory.Candidate{}
		for _, c := range rows {
			byID[c.ID] = c
		}
		count := map[string]int{}
		for _, it := range plain {
			if c := byID[it.ID]; capExempt(c) {
				count[c.Category]++
			}
		}
		for _, it := range plain {
			c := byID[it.ID]
			overCap := false
			if n := caps[c.Category]; n > 0 && !capExempt(c) {
				overCap = count[c.Category] >= n
				count[c.Category]++
			}
			if !overCap && !slices.Contains(itemIDs(capped), c.ID) {
				t.Fatalf("seed %d: caps %v lost %s: without %v, with %v", seed, caps, c.ID, itemIDs(plain), itemIDs(capped))
			}
		}
		if len(plain) > 0 && len(capped) == 0 {
			t.Fatalf("seed %d: the capped block is empty, without caps %v", seed, itemIDs(plain))
		}
	}
}
