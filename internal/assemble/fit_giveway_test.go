package assemble

import (
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
)

// TestFitItemsGiveWayWithFramingCeiling exercises the FitItems excess-framing
// path: give-way shrinks the frame until the all-cut framing is under the
// ceiling and the block fits, while a give-way that cannot bring the framing
// under the ceiling restores the frame and keeps the rows.
func TestFitItemsGiveWayWithFramingCeiling(t *testing.T) {
	rows := []string{"A1", "A2", "A3"}
	mk := func() *fakeRetriever {
		cands := make([]memory.Candidate, 0, len(rows))
		for i, id := range rows {
			cands = append(cands, ranked(id, i, strings.Repeat("x", 100)))
		}
		return &fakeRetriever{set: ftsOnlySet(cands...)}
	}

	t.Run("give-way shrinks framing under the ceiling and keeps the fit", func(t *testing.T) {
		frame := 1200
		giveCalls := 0
		req := baseRequest()
		req.Budget.MaxItems = 10
		req.Budget.MaxBytes = 1300
		req.Budget.FramingCeiling = 1000
		req.Budget.KeepPinned = true
		req.Budget.SaveFrame = func() func() {
			saved := frame
			return func() { frame = saved }
		}
		req.Budget.GiveWay = func() bool {
			giveCalls++
			if frame <= 900 {
				return false
			}
			frame -= 100
			return true
		}
		req.Budget.Measure = func(items []Item, _ *Trace) int {
			if len(items) == 0 {
				return frame
			}
			return frame + 100*len(items)
		}

		res := run(t, mk(), req)
		if got, want := strings.Join(itemIDs(res.Items), ","), "A1,A2,A3"; got != want {
			t.Fatalf("kept %q, want %q", got, want)
		}
		if frame != 900 {
			t.Fatalf("frame = %d after give-way, want 900", frame)
		}
		if giveCalls != 3 {
			t.Fatalf("give-way called %d times, want 3", giveCalls)
		}
	})

	t.Run("failed give-way restores the frame and keeps rows", func(t *testing.T) {
		frame := 1200
		giveCalls := 0
		req := baseRequest()
		req.Budget.MaxItems = 10
		req.Budget.MaxBytes = 1000
		req.Budget.FramingCeiling = 1000
		req.Budget.KeepPinned = true
		req.Budget.SaveFrame = func() func() {
			saved := frame
			return func() { frame = saved }
		}
		req.Budget.GiveWay = func() bool {
			giveCalls++
			if giveCalls > 1 {
				return false
			}
			frame -= 100
			return true
		}
		req.Budget.Measure = func(items []Item, _ *Trace) int {
			if len(items) == 0 {
				return frame
			}
			return frame + 100*len(items)
		}

		res := run(t, mk(), req)
		if got, want := strings.Join(itemIDs(res.Items), ","), "A1,A2,A3"; got != want {
			t.Fatalf("kept %q, want %q: framing over the ceiling keeps every row", got, want)
		}
		if frame != 1200 {
			t.Fatalf("frame = %d after failed give-way, want restored 1200", frame)
		}
		if giveCalls != 2 {
			t.Fatalf("give-way called %d times, want 2", giveCalls)
		}
	})
}
