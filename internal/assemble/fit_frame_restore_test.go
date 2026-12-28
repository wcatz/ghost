package assemble

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestFitResponseRestoresFrameForWinningFit exercises fitResponse's uncapped
// and capped byte fits when a category cap bites (so p.uncapped is non-nil):
// the frame state left by the fit that wins must be the one the caller sees,
// not the other pass's.
func TestFitResponseRestoresFrameForWinningFit(t *testing.T) {
	mkReq := func(frame *int, frameUnit, maxItems, maxBytes int, weights map[string]int) Request {
		req := categoryCapPassiveRequest()
		req.Budget.Slices[0].MaxItems = maxItems
		req.Budget.MaxBytes = maxBytes
		req.Budget.KeepPinned = true
		req.Budget.ReserveByProject = map[string]int{"proj": 10}
		req.Budget.SaveFrame = func() func() {
			saved := *frame
			return func() { *frame = saved }
		}
		req.Budget.GiveWay = func() bool {
			if *frame == 0 {
				return false
			}
			(*frame)--
			return true
		}
		req.Budget.Measure = func(items []Item, _ *Trace) int {
			n := *frame * frameUnit
			for _, it := range items {
				if w, ok := weights[it.ID]; ok {
					n += w
				} else {
					n++
				}
			}
			return n
		}
		return req
	}

	t.Run("uncapped wins keeps uncapped frame", func(t *testing.T) {
		rows := []memory.Candidate{
			candidate("r0", "proj", "fact", "database configuration r0", 0.95),
			candidate("r1", "proj", "fact", "database configuration r1", 0.90),
			candidate("r2", "proj", "fact", "database configuration r2", 0.85),
			candidate("r3", "proj", "fact", "database configuration r3", 0.80),
			candidate("r4", "proj", "fact", "database configuration r4", 0.75),
			candidate("r5", "proj", "pattern", "database configuration r5", 0.70),
		}
		for _, i := range []int{0, 1, 3, 5} {
			rows[i].Retention = memory.RetentionPersistent
		}
		rows[0].MaybeReplacedBy = []string{"r2"}
		rows[4].MaybeReplacedBy = []string{"r2"}
		rows[5].SupersededBy = []string{"r3"}
		weights := map[string]int{"r0": 2, "r1": 1, "r2": 3, "r3": 1, "r4": 3, "r5": 2}

		frame := 4
		req := mkReq(&frame, 1, 3, 6, weights)
		res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
		if got, want := strings.Join(itemIDs(res.Items), ","), "r0,r1,r5"; got != want {
			t.Fatalf("items = %q, want %q: the uncapped fit should win here", got, want)
		}
		if frame != 1 {
			t.Fatalf("frame = %d, want 1: the winning uncapped fit settled the frame at one", frame)
		}
	})

	t.Run("capped wins keeps capped frame", func(t *testing.T) {
		rows := []memory.Candidate{
			candidate("f1", "proj", "fact", "database configuration fact one", 0.9),
			candidate("g1", "proj", "gotcha", "database configuration gotcha one", 0.8),
			candidate("f2", "proj", "fact", "database configuration fact two", 0.7),
		}
		weights := map[string]int{"f1": 15, "g1": 15, "f2": 15}

		frame := 5
		req := mkReq(&frame, 10, 10, 40, weights)
		res := run(t, &fakeRetriever{set: passiveSet(rows...)}, req)
		if got, want := strings.Join(itemIDs(res.Items), ","), "f1,g1"; got != want {
			t.Fatalf("items = %q, want %q: the capped fit should win when the uncapped byte fit drops the capped-out row too", got, want)
		}
		if frame != 1 {
			t.Fatalf("frame = %d, want 1: the winning capped fit settled the frame at one", frame)
		}
	})
}
