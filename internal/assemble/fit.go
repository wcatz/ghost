package assemble

import "github.com/wcatz/ghost/internal/memory"

// FitOutcome describes how the fit rule settled.
type FitOutcome int

const (
	FitFits FitOutcome = iota
	FitFramingIsTheExcess
	FitLastRowKept
	FitNoRowsLeft
)

// FitItems fits a block of rows to Budget.MaxBytes using the caller's measure, framing, and cut callbacks.
func FitItems(items []Item, budget Budget, measure func([]Item) int, allCutFraming func() int, cut func([]Item, int) []Item, giveWay func() bool, keepLastRow bool) ([]Item, FitOutcome) {
	asked, excess := false, false

	for {
		measured := measure(items)
		if budget.MaxBytes <= 0 || measured <= budget.MaxBytes {
			return items, FitFits
		}
		if !asked {
			asked = true
			excess = budget.FramingCeiling > 0 && allCutFraming() >= budget.FramingCeiling
		}
		if excess {
			if giveWay != nil && budget.SaveFrame != nil {
				restore := budget.SaveFrame()
				helped := false
				for giveWay() {
					if budget.FramingCeiling <= 0 || allCutFraming() < budget.FramingCeiling {
						helped = true
						break
					}
				}
				if helped {
					asked = false
					continue
				}
				restore()
			}
			return items, FitFramingIsTheExcess
		}
		if keepLastRow && len(items) == 1 {
			return items, FitLastRowKept
		}
		if len(items) == 0 {
			if giveWay != nil && giveWay() {
				continue
			}
			return items, FitNoRowsLeft
		}

		tiers := reserveTiers(items, budget)
		cutDone := false
		for i, rr := range tiers {
			at := findCutCandidateFor(items, budget, rr)
			if at >= 0 {
				items = cut(items, at)
				cutDone = true
				break
			}
			// Before dropping protection and cutting a reserved row, let the
			// caller shrink framing.
			if giveWay != nil && i < len(tiers)-1 && giveWay() {
				cutDone = true
				break
			}
		}
		if cutDone {
			continue
		}
		if giveWay != nil && giveWay() {
			continue
		}
		return items, FitNoRowsLeft
	}
}

// reserveTiers returns reserve levels from most to least protective. Fixed
// framing is given a chance to shrink before a more protective tier is dropped.
// Pinned reserves for whole-row-reserved buckets outrank other pinned reserves
// (pinned globals over project pins), and the whole-row floor is kept last.
func reserveTiers(items []Item, budget Budget) []reserves {
	all := budget.ReserveByProject
	allCounts := reserveCounts(items, all, false)
	pinned := budget.ReservePinnedByProject
	pinnedCounts := reserveCounts(items, pinned, true)
	preferredPinned := preferredReserve(pinned, all)
	preferredPinnedCounts := reserveCounts(items, preferredPinned, true)

	tiers := []reserves{{all: all, allCounts: allCounts, pinned: pinned, pinnedCounts: pinnedCounts}}
	if len(preferredPinned) > 0 && !sameReserve(pinned, preferredPinned) {
		tiers = append(tiers, reserves{all: all, allCounts: allCounts, pinned: preferredPinned, pinnedCounts: preferredPinnedCounts})
	}
	tiers = append(tiers, reserves{all: all, allCounts: allCounts})
	tiers = append(tiers, reserves{})
	return tiers
}

func preferredReserve(reserve, preferred map[string]int) map[string]int {
	if len(reserve) == 0 {
		return nil
	}
	if len(preferred) == 0 {
		if v, ok := reserve[memory.GlobalProjectID]; ok {
			return map[string]int{memory.GlobalProjectID: v}
		}
		return nil
	}
	out := make(map[string]int)
	for k, v := range reserve {
		if _, ok := preferred[k]; ok {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sameReserve(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func findCutCandidateFor(items []Item, budget Budget, rr reserves) int {
	if budget.KeepPinned {
		if at := findCutCandidate(items, rr, false); at >= 0 {
			return at
		}
	}
	return findCutCandidate(items, rr, true)
}

type reserves struct {
	all, allCounts       map[string]int
	pinned, pinnedCounts map[string]int
}

func (r reserves) protects(it Item) bool {
	if min, ok := r.all[it.ProjectID]; ok && r.allCounts[it.ProjectID] <= min {
		return true
	}
	if it.Pinned {
		if min, ok := r.pinned[it.ProjectID]; ok && r.pinnedCounts[it.ProjectID] <= min {
			return true
		}
	}
	return false
}

func reserveCounts(items []Item, reserve map[string]int, pinnedOnly bool) map[string]int {
	if len(reserve) == 0 {
		return nil
	}
	counts := make(map[string]int, len(reserve))
	for _, it := range items {
		if pinnedOnly && !it.Pinned {
			continue
		}
		if _, ok := reserve[it.ProjectID]; ok {
			counts[it.ProjectID]++
		}
	}
	return counts
}

func findCutCandidate(items []Item, r reserves, allowPinned bool) int {
	for i := len(items) - 1; i >= 0; i-- {
		if !allowPinned && items[i].Pinned {
			continue
		}
		if r.protects(items[i]) {
			continue
		}
		return i
	}
	return -1
}
