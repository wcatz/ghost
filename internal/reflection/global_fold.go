package reflection

import (
	"sort"
	"strings"
	"unicode"

	"github.com/wcatz/ghost/internal/memory"
)

// GlobalFoldCluster is one group of near-duplicate _global rows: the row that
// stays and the rows folded into it.
type GlobalFoldCluster struct {
	Survivor memory.Memory
	Folded   []memory.Memory
}

func negatesText(content string) bool {
	lower := strings.ReplaceAll(strings.ToLower(content), "’", "'")
	for _, w := range strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && r != '\''
	}) {
		switch w {
		case "never", "not", "no", "cannot", "nor", "without":
			return true
		}
		if strings.HasSuffix(w, "n't") {
			return true
		}
	}
	return false
}

var stanceWord = map[string]string{
	"use": "use", "uses": "use", "using": "use",
	"avoid": "avoid", "avoids": "avoid", "avoiding": "avoid",
	"enable": "enable", "enables": "enable", "enabled": "enable", "enabling": "enable",
	"disable": "disable", "disables": "disable", "disabled": "disable", "disabling": "disable",
	"allow": "allow", "allows": "allow", "allowed": "allow", "allowing": "allow",
	"deny": "deny", "denies": "deny", "denied": "deny",
	"forbid": "forbid", "forbids": "forbid", "forbidden": "forbid",
	"always": "always",
}

var opposedStances = [][2]string{
	{"use", "avoid"}, {"enable", "disable"}, {"allow", "deny"}, {"allow", "forbid"}, {"always", "avoid"},
}

func stanceInfo(content string) (stems map[string]bool, preferred string) {
	stems = map[string]bool{}
	words := strings.FieldsFunc(strings.ToLower(content), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, w := range words {
		if st, ok := stanceWord[w]; ok {
			stems[st] = true
		}
		switch w {
		case "prefer", "prefers", "preferred", "preferring":
			for _, n := range words[i+1:] {
				if n == "to" || n == "using" || n == "use" || n == "the" || n == "a" || n == "an" {
					continue
				}
				if preferred == "" {
					preferred = n
				}
				break
			}
		}
	}
	return stems, preferred
}

func swapTokens(content string) map[string]bool {
	t := tokenize(content)
	for _, w := range strings.FieldsFunc(strings.ToLower(content), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if w == "on" {
			t["on"] = true
		}
	}
	return t
}

// swappedSets reports whether two rows differ by a swap rather than by an addition:
// each has at least one token the other lacks, and the smaller side of that
// difference is at most two tokens. "indent with tabs" against "indent with
// spaces", "turn on the cache" against "turn off the cache", "squash then rebase"
// against "rebase then squash" with a word changed: one word swapped for its
// opposite scores as a near-duplicate under Jaccard, and no list of opposites is
// complete. A pure addition (one row is the other plus detail) is not a swap and
// still folds. Like numericConflict this is a guard on the pair, and it is
// deliberately strict: a harmless paraphrase that swaps one word stays two rows.
func swappedSets(ta, tb map[string]bool) bool {
	onlyA, onlyB := 0, 0
	for t := range ta {
		if !tb[t] {
			onlyA++
		}
	}
	for t := range tb {
		if !ta[t] {
			onlyB++
		}
	}
	return onlyA > 0 && onlyB > 0 && min(onlyA, onlyB) <= 2
}

// polarityProfile is what the polarity guard reads from a row, computed once
// per row when the plan is built: the content is tokenized and scanned once,
// not once per pair, so a large _global corpus does not pay five passes over
// the text for every pair. Two rows with the same profile answer every
// samePolarity question the same way.
type polarityProfile struct {
	tokens    map[string]bool
	swap      map[string]bool
	stems     map[string]bool
	preferred string
	negated   bool
	scope     map[string]string
}

func newPolarityProfile(content string, scope map[string]string) polarityProfile {
	stems, preferred := stanceInfo(content)
	return polarityProfile{
		tokens:    tokenize(content),
		swap:      swapTokens(content),
		stems:     stems,
		preferred: preferred,
		negated:   negatesText(content),
		scope:     scope,
	}
}

// samePolarity is the pairwise guard the _global fold adds to the project
// rule: two rows never cluster when one is negated and the other is not, when
// they take opposed stances (use/avoid, enable/disable, allow/deny or forbid,
// always/avoid), when both prefer something and the preferred things differ,
// or when they differ by a swapped word rather than an addition. The stance
// list is conservative and not a classifier: an opposite it does not name is a
// FALSE CLUSTER, which deletes the opposite of an instruction, so the swap rule
// is the generic catch and a harmless paraphrase that swaps a word is left as
// two rows.
func (p polarityProfile) samePolarity(q polarityProfile) bool {
	if memory.ScopesConflict(p.scope, q.scope) || p.negated != q.negated || swappedSets(p.swap, q.swap) {
		return false
	}
	for _, pair := range opposedStances {
		if (p.stems[pair[0]] && q.stems[pair[1]]) || (p.stems[pair[1]] && q.stems[pair[0]]) {
			return false
		}
	}
	return p.preferred == q.preferred || p.preferred == "" || q.preferred == ""
}

// groupKey identifies profiles that answer every near-duplicate and polarity
// question identically: same token set, same negation, same "on" token, same
// preferred object and same scope. Answering alike does not make two members
// compatible with each other: a row that names both sides of an opposed pair
// ("use tabs avoid spaces") is not compatible with its own twin, and the
// planner reuses an acceptance only for a group that is.
func (p polarityProfile) groupKey() string {
	toks := make([]string, 0, len(p.tokens))
	for t := range p.tokens {
		toks = append(toks, t)
	}
	sort.Strings(toks)
	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t)
		b.WriteByte(0)
	}
	b.WriteByte(1)
	if p.negated {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(0)
	if p.swap["on"] {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(0)
	b.WriteString(p.preferred)
	b.WriteByte(0)
	b.WriteString(scopeGroupKey(p.scope))
	return b.String()
}

func scopeGroupKey(scope map[string]string) string {
	if len(scope) == 0 {
		return ""
	}
	keys := make([]string, 0, len(scope))
	for k := range scope {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(0)
		b.WriteString(scope[k])
		b.WriteByte(0)
	}
	return b.String()
}

func containsAll(a, b map[string]bool) bool {
	for t := range b {
		if !a[t] {
			return false
		}
	}
	return true
}

func chooseSurvivor(members []memory.Memory) memory.Memory {
	toks := make([]map[string]bool, len(members))
	for i, m := range members {
		toks[i] = tokenize(m.Content)
	}
	contains := make([]bool, len(members))
	anyContains := false
	for i := range members {
		contains[i] = true
		for j := range members {
			if i != j && !containsAll(toks[i], toks[j]) {
				contains[i] = false
				break
			}
		}
		anyContains = anyContains || contains[i]
	}
	best := -1
	for i, m := range members {
		if anyContains && !contains[i] {
			continue
		}
		if best < 0 || longerOrNewer(m, members[best]) {
			best = i
		}
	}
	chosen := members[best]
	var kept *memory.Memory
	for i := range members {
		m := &members[i]
		if m.Content != chosen.Content {
			continue
		}
		if kept == nil {
			kept = m
			continue
		}
		mSame, kSame := m.Category == chosen.Category, kept.Category == chosen.Category
		if mSame != kSame {
			if mSame {
				kept = m
			}
		} else if olderRow(*m, *kept) {
			kept = m
		}
	}
	return *kept
}

func longerOrNewer(a, b memory.Memory) bool {
	if len(a.Content) != len(b.Content) {
		return len(a.Content) > len(b.Content)
	}
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt > b.CreatedAt
	}
	return a.ID > b.ID
}

func olderRow(a, b memory.Memory) bool {
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt < b.CreatedAt
	}
	return a.ID < b.ID
}

// PlanGlobalFold finds the near-duplicate clusters among the _global rows a
// consolidation may touch. It is pure: no store, no model, the same rows always
// give the same plan, and nil when there is nothing to fold.
//
// mems should already be limited to what a fold may touch (reflection-written,
// not pinned, resolved or persistent); the store re-checks each row when the
// fold is applied.
//
// Every row is planned. The fold command uses this: a bound here would hide the
// same tail on every run, because the rows ahead of it stay in the scope. A
// diagnostic read uses PlanGlobalFoldBounded.
//
// "Near-duplicate" is duplicateClusters, the rule the SQLite tier applies to a
// project, not a second one, plus the guards in samePolarity: rows of opposite
// polarity or stance never cluster. The survivor is chooseSurvivor's pick; the
// store keeps its text verbatim and gives it the highest importance and the
// union of the tags in the cluster.
func PlanGlobalFold(mems []memory.Memory) []GlobalFoldCluster {
	return planGlobalFold(mems, nil)
}

// PlanGlobalFoldBounded is PlanGlobalFold over the first MaxConsolidationInput
// rows, for the status and health reads, which must stay bounded however many
// _global rows the store holds. The second result reports whether that bound cut
// the input.
func PlanGlobalFoldBounded(mems []memory.Memory) ([]GlobalFoldCluster, bool) {
	truncated := len(mems) > MaxConsolidationInput
	if truncated {
		mems = mems[:MaxConsolidationInput]
	}
	return PlanGlobalFold(mems), truncated
}

// planGlobalFold is the planner. onCheck, when not nil, is called for every
// pairwise compatibility check, so a test can hold the planner to its cost.
func planGlobalFold(mems []memory.Memory, onCheck func()) []GlobalFoldCluster {
	profiles := make([]polarityProfile, len(mems))
	groupOf := make([]int, len(mems))
	groups := make(map[string]int, len(mems))
	for i := range mems {
		profiles[i] = newPolarityProfile(mems[i].Content, mems[i].Scope)
		key := profiles[i].groupKey()
		id, ok := groups[key]
		if !ok {
			id = len(groups)
			groups[key] = id
		}
		groupOf[i] = id
	}
	compatible := func(i, j int) bool {
		if onCheck != nil {
			onCheck()
		}
		return profiles[i].samePolarity(profiles[j])
	}
	var clusters []GlobalFoldCluster
	for _, idx := range duplicateClustersWhere(mems, compatible, groupOf) {
		if len(idx) == 1 {
			continue
		}
		members := make([]memory.Memory, len(idx))
		for i, j := range idx {
			members[i] = mems[j]
		}
		survivor := chooseSurvivor(members)
		sort.SliceStable(members, func(a, b int) bool { return longerOrNewer(members[a], members[b]) })
		var folded []memory.Memory
		for _, m := range members {
			if m.ID != survivor.ID {
				folded = append(folded, m)
			}
		}
		clusters = append(clusters, GlobalFoldCluster{Survivor: survivor, Folded: folded})
	}
	return clusters
}
