package assemble

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

func reserveRequest(maxItems int, rows int) Request {
	req := passiveRequest()
	req.Budget.MaxItems = maxItems
	req.Budget.Slices = []Slice{{
		Bucket:        "proj",
		IncludeGlobal: true,
		MaxItems:      0,
		OverFetch:     rows,
		Order:         memory.OrderDecay,
	}}
	req.Budget.ReserveByProject = map[string]int{memory.GlobalProjectID: 1}
	req.Budget.ReservePinnedByProject = map[string]int{
		"proj":                 memory.PinnedProjectCap,
		memory.GlobalProjectID: memory.PinnedGlobalCap,
	}
	return req
}

func TestRunTotalBoundKeepsPinnedGlobalsOverProjectPins(t *testing.T) {
	var rows []memory.Candidate
	for i := 0; i < 20; i++ {
		c := candidate(fmt.Sprintf("p%02d", i), "proj", "fact", "project pin", 0.9-float64(i)*0.01)
		c.Pinned = true
		rows = append(rows, c)
	}
	for i := 0; i < 3; i++ {
		c := candidate(fmt.Sprintf("g%02d", i), memory.GlobalProjectID, "fact", "global pin", 0.1)
		c.Pinned = true
		rows = append(rows, c)
	}
	req := reserveRequest(10, 40)
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
	globals, projects := 0, 0
	for _, id := range itemIDs(res.Items) {
		if strings.HasPrefix(id, "g") {
			globals++
		} else {
			projects++
		}
	}
	if globals != 3 || projects != 7 {
		t.Errorf("kept %d globals and %d project pins, want 3 and 7: %v", globals, projects, itemIDs(res.Items))
	}
}

func TestRunTotalBoundKeepsMarkerOfReservedPin(t *testing.T) {
	oldPin := candidate("old-pinned", "proj", "fact", "old cluster", 0.9)
	oldPin.Pinned = true
	oldPin.SupersededBy = []string{"new-row"}
	oldPin.MaybeReplacedBy = []string{"new-row"}
	newRow := candidate("new-row", "proj", "fact", "new cluster", 0.1)
	newRow.SupersederReserved = true
	pinC := candidate("pin-c", "proj", "fact", "rule c", 0.95)
	pinC.Pinned = true
	pinD := candidate("pin-d", "proj", "fact", "rule d", 0.94)
	pinD.Pinned = true
	pinE := candidate("pin-e", "proj", "fact", "rule e", 0.93)
	pinE.Pinned = true
	rows := []memory.Candidate{pinC, pinD, pinE, oldPin, newRow}
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, reserveRequest(4, 10))
	ids := itemIDs(res.Items)
	joined := strings.Join(ids, ",")
	if !strings.Contains(joined, "new-row") {
		t.Errorf("kept %q, want the superseder new-row: the marker must not be dropped for its superseded pin", joined)
	}
	for _, it := range res.Items {
		if it.ID == "old-pinned" && len(it.SupersededBy) == 0 {
			t.Errorf("old-pinned is kept without its marker: %q", joined)
		}
	}
}

func TestRunSliceReserveOnlyBypassesSliceCapWithTotalBound(t *testing.T) {
	mkRows := func() []memory.Candidate {
		p0 := candidate("p0", "proj", "gotcha", "first", 0.9)
		p1 := candidate("p1", "proj", "preference", "second", 0.8)
		pin := candidate("pin", "proj", "fact", "reserved pin", 0.5)
		pin.Pinned = true
		return []memory.Candidate{p0, p1, pin}
	}
	sliceOnly := func() Request {
		req := reserveRequest(0, 3)
		req.Budget.Slices = []Slice{{Bucket: "proj", MaxItems: 2, OverFetch: 3}}
		req.Budget.ReserveByProject = nil
		req.Budget.ReservePinnedByProject = map[string]int{"proj": 1}
		req.Budget.Measure = func(items []Item, _ *Trace) int { return len(items) }
		req.Budget.MaxBytes = 100
		return req
	}
	res := run(t, &fakeRetriever{set: passiveSet(mkRows()...)}, sliceOnly())
	if len(res.Items) != 2 {
		t.Errorf("slice-only reserve kept %d rows, want 2 under the slice cap", len(res.Items))
	}
	if ids := strings.Join(itemIDs(res.Items), ","); ids != "p0,p1" {
		t.Errorf("slice-only reserve kept %q, want p0,p1: a reserve does not widen a slice-only budget", ids)
	}

	withTotal := sliceOnly()
	withTotal.Budget.MaxItems = 2
	res = run(t, &fakeRetriever{set: passiveSet(mkRows()...)}, withTotal)
	if len(res.Items) != 2 {
		t.Errorf("total bound kept %d rows, want 2", len(res.Items))
	}
	if ids := strings.Join(itemIDs(res.Items), ","); ids != "p0,pin" {
		t.Errorf("total-bound reserve kept %q, want p0,pin: the pinned row takes a slot under the total bound", ids)
	}
}

func TestRunTotalBoundFillDoesNotDependOnMarkerOrder(t *testing.T) {
	// markers_last fails on origin/main; markers_first is order-coverage only.
	for name, order := range map[string][]int{
		"markers last":  {0, 1, 2, 3},
		"markers first": {2, 0, 3, 1},
	} {
		t.Run(name, func(t *testing.T) {
			old1 := candidate("old1", "proj", "gotcha", "old one", 0.9)
			old1.SupersededBy = []string{"new1"}
			old2 := candidate("old2", "proj", "preference", "old two", 0.8)
			old2.SupersededBy = []string{"new2"}
			new1 := candidate("new1", "proj", "decision", "new one", 0.7)
			new2 := candidate("new2", "proj", "pattern", "new two", 0.6)
			base := []memory.Candidate{old1, old2, new1, new2}
			var rows []memory.Candidate
			for _, i := range order {
				rows = append(rows, base[i])
			}
			res := run(t, &fakeRetriever{set: passiveSet(rows...)}, reserveRequest(3, 4))
			ids := itemIDs(res.Items)
			if len(ids) != 3 {
				t.Errorf("kept %v, want 3 rows filling the limit", ids)
			}
			joined := strings.Join(ids, ",")
			for _, want := range []string{"new1", "new2", "old1"} {
				if !strings.Contains(joined, want) {
					t.Errorf("kept %q, want %s: a marker kept later in the pass must let its old row fill", joined, want)
				}
			}
		})
	}
}

func TestRunTotalBoundRefillKeepsReservedMarkerOverOrdinaryRow(t *testing.T) {
	pC := candidate("pC", "proj", "gotcha", "rule c", 0.95)
	pC.Pinned = true
	pD := candidate("pD", "proj", "preference", "rule d", 0.94)
	pD.Pinned = true
	pE := candidate("pE", "proj", "decision", "rule e", 0.93)
	pE.Pinned = true
	oldPin := candidate("oldPin", "proj", "pattern", "old pin", 0.9)
	oldPin.Pinned = true
	oldPin.SupersededBy = []string{"newRow"}
	x := candidate("X", "proj", "fact", "ordinary row", 0.8)
	newRow := candidate("newRow", "proj", "fact", "reserved marker", 0.7)
	newRow.SupersederReserved = true
	res := run(t, &fakeRetriever{set: passiveSet(pC, pD, pE, oldPin, x, newRow)}, reserveRequest(4, 6))
	joined := strings.Join(itemIDs(res.Items), ",")
	if !strings.Contains(joined, "newRow") {
		t.Errorf("kept %q, want the reserved marker newRow in the refilled slot", joined)
	}
	if strings.Contains(joined, "X") {
		t.Errorf("kept %q, want the ordinary row X out ahead of the reserved marker", joined)
	}
	for _, want := range []string{"pC", "pD", "pE"} {
		if !strings.Contains(joined, want) {
			t.Errorf("kept %q, want pinned row %s kept", joined, want)
		}
	}
}

func TestRunTotalBoundKeepsRowWithAbsentMarker(t *testing.T) {
	p0 := candidate("p0", "proj", "fact", "pinned row", 0.9)
	p0.Pinned = true
	oldPresent := candidate("old-present", "proj", "preference", "old present", 0.8)
	oldPresent.SupersededBy = []string{"present"}
	z := candidate("z", "proj", "gotcha", "ordinary row", 0.7)
	oldAbsent := candidate("old-absent", "proj", "decision", "old absent", 0.6)
	oldAbsent.SupersededBy = []string{"ghost"}
	present := candidate("present", "proj", "pattern", "present marker", 0.1)
	// Main keeps the first MaxItems rows (p0, old-present, z) and drops
	// old-absent. The branch defers old-present because its marker is present
	// in rows but not kept, so the absent-marker row must fill the slot.
	res := run(t, &fakeRetriever{set: passiveSet(p0, oldPresent, z, oldAbsent, present)}, reserveRequest(3, 5))
	ids := itemIDs(res.Items)
	joined := strings.Join(ids, ",")
	if len(ids) != 3 {
		t.Errorf("kept %v, want 3 rows filling the limit", ids)
	}
	if !strings.Contains(joined, "old-absent") {
		t.Errorf("kept %q, want old-absent: a row naming only an absent marker is ordinary", joined)
	}
	if strings.Contains(joined, "old-present") {
		t.Errorf("kept %q, want old-present deferred behind its unkept marker", joined)
	}
}

func TestRunTotalBoundProjectPinsOutrankAllRowFloor(t *testing.T) {
	rows := []memory.Candidate{candidate("g0", memory.GlobalProjectID, "fact", "global floor", 0.1)}
	for i := 0; i < 5; i++ {
		c := candidate(fmt.Sprintf("p%d", i), "proj", "fact", "project pin", 0.9-float64(i)*0.01)
		c.Pinned = true
		rows = append(rows, c)
	}
	req := reserveRequest(3, 10)
	req.Budget.ReserveByProject = map[string]int{memory.GlobalProjectID: 1}
	res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
	ids := itemIDs(res.Items)
	joined := strings.Join(ids, ",")
	if strings.Contains(joined, "g0") {
		t.Errorf("kept %q, want pinned reserves ahead of the all-row floor", joined)
	}
	projects := 0
	for _, id := range ids {
		if strings.HasPrefix(id, "p") {
			projects++
		}
	}
	if projects != 3 {
		t.Errorf("kept %q, want 3 project pins", joined)
	}
}
