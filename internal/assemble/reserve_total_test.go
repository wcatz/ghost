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

func TestRunTotalBoundProjectPinsOutrankAllRowFloor(t *testing.T) {
	var rows []memory.Candidate
	for i := 0; i < 5; i++ {
		c := candidate(fmt.Sprintf("p%d", i), "proj", "fact", "project pin", 0.9-float64(i)*0.01)
		c.Pinned = true
		rows = append(rows, c)
	}
	rows = append(rows, candidate("g0", memory.GlobalProjectID, "fact", "global floor", 0.1))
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
