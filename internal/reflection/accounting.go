package reflection

import (
	"sort"

	"github.com/wcatz/ghost/internal/memory"
)

// AccountMerge describes one merge operation in reflection accounting.
type AccountMerge struct {
	IDs         []string
	Text        string
	In          bool
	SourceBytes int
	Guarded     int
}

// AccountScopeRefusal describes one emission refused because the scopes of the
// rows it claims disagree. Kind is the operation it came from: merge, rewrite,
// keep, pass-through, or output. Carriers are unnamed rows that already hold
// the emission's clamped text, which the replace keeps too. Scopes is every
// claimed row's scope, including a row another line already lists.
type AccountScopeRefusal struct {
	Kind     string
	IDs      []string
	Carriers []string
	Scopes   []map[string]string
}

// AccountLinkOverflow describes one emission refused because the decision links
// of the rows it claims do not fit one source_ref. Kind is as for
// AccountScopeRefusal.
type AccountLinkOverflow struct {
	Kind     string
	IDs      []string
	Carriers []string
	Links    int
	Bound    int
}

// AccountRewrite is one rewrite line: the id it replaced, the text it wrote
// instead, and whether that text is one of the result's memories.
type AccountRewrite struct {
	ID      string
	Text    string
	In      bool
	Guarded bool
}

// AccountDrop describes one drop operation in reflection accounting.
type AccountDrop struct {
	ID        string
	Reason    string
	Successor string
	Guarded   bool
}

const (
	deletedNoCarrier = "no surviving output carries this row"
	deletedDuplicate = "an identical row is reused in its place"
)

// AccountDeleted is one input row an apply removes, and why.
type AccountDeleted struct {
	ID     string
	Reason string
}

// InputAccounting partitions each input memory of one consolidation run.
type InputAccounting struct {
	Inputs        int
	Merges        []AccountMerge
	Refusals      []Refusal
	LinkOverflows []AccountLinkOverflow
	ScopeRefusals []AccountScopeRefusal
	Rewrites      []AccountRewrite
	Drops         []AccountDrop
	Kept          []string
	Passed        []string
	Deleted       []AccountDeleted
}

type claimCandidate struct {
	id       string
	category string
	created  string
}

type emission struct {
	content  string
	category string
	restates string
	replaces []string
}

func claimedRows(input []memory.Memory, emitted []emission) map[string]bool {
	reusable := make(map[string][]claimCandidate, len(input))
	rowContent := make(map[string]string, len(input))
	for _, m := range input {
		reusable[m.Content] = append(reusable[m.Content], claimCandidate{
			id: m.ID, category: m.Category, created: m.CreatedAt,
		})
		rowContent[memIDKey(m.ID)] = m.Content
	}
	for content, bucket := range reusable {
		sorted := append([]claimCandidate(nil), bucket...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].created != sorted[j].created {
				return sorted[i].created < sorted[j].created
			}
			return sorted[i].id < sorted[j].id
		})
		reusable[content] = sorted
	}
	claimed := make(map[string]bool, len(input))
	handled := make([]bool, len(emitted))
	// A keep or pass-through claims the row it restates by id before text-keyed
	// reuse runs for the rest, as the replace does.
	for i, e := range emitted {
		if e.restates == "" {
			continue
		}
		key := memIDKey(e.restates)
		content, ok := rowContent[key]
		if !ok || claimed[key] {
			continue
		}
		bucket := reusable[content]
		for j, c := range bucket {
			if memIDKey(c.id) != key {
				continue
			}
			claimed[key] = true
			handled[i] = true
			reusable[content] = append(bucket[:j:j], bucket[j+1:]...)
			break
		}
	}
	// An emission prefers a row among the sources it names before the generic
	// text-keyed pick, as the replace's takeOwnSourceReusableRow does.
	for i, e := range emitted {
		if handled[i] {
			continue
		}
		bucket := reusable[e.content]
		if len(bucket) == 0 {
			continue
		}
		own := make(map[string]bool, len(e.replaces))
		for _, id := range e.replaces {
			own[memIDKey(id)] = true
		}
		pick := -1
		for j, c := range bucket {
			if !own[memIDKey(c.id)] {
				continue
			}
			if pick < 0 {
				pick = j
			}
			if c.category == e.category {
				pick = j
				break
			}
		}
		if pick < 0 {
			continue
		}
		claimed[memIDKey(bucket[pick].id)] = true
		handled[i] = true
		reusable[e.content] = append(bucket[:pick:pick], bucket[pick+1:]...)
	}
	for i, e := range emitted {
		if handled[i] {
			continue
		}
		bucket := reusable[e.content]
		if len(bucket) == 0 {
			continue
		}
		pick := 0
		for j, c := range bucket {
			if c.category == e.category {
				pick = j
				break
			}
		}
		claimed[memIDKey(bucket[pick].id)] = true
		reusable[e.content] = append(bucket[:pick:pick], bucket[pick+1:]...)
	}
	return claimed
}

// AccountInputs partitions consolidation inputs into accounting buckets.
func AccountInputs(input ReflectionInput, result ReflectionResult, guarded []DroppedGuarded) InputAccounting {
	present := make(map[string]bool, len(result.Memories))
	for _, m := range result.Memories {
		clamped, _ := memory.ClampContent(m.Content)
		present[clamped] = true
	}
	flagged := make(map[string]bool, len(guarded))
	for _, g := range guarded {
		flagged[memIDKey(g.ID)] = true
	}

	byID := make(map[string]memory.Memory, len(input.ExistingMemories))
	order := make([]string, 0, len(input.ExistingMemories))
	for _, in := range input.ExistingMemories {
		key := memIDKey(in.ID)
		if _, dup := byID[key]; dup {
			continue
		}
		byID[key] = in
		order = append(order, key)
	}
	storedID := func(id string) string {
		if m, ok := byID[memIDKey(id)]; ok {
			return m.ID
		}
		return id
	}
	storedIDs := func(ids []string) []string {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			out = append(out, storedID(id))
		}
		return out
	}

	acc := InputAccounting{Inputs: len(order)}
	for _, r := range result.Refusals {
		r.IDs = storedIDs(r.IDs)
		acc.Refusals = append(acc.Refusals, r)
	}
	rows := make([]memory.Memory, 0, len(order))
	for _, key := range order {
		rows = append(rows, byID[key])
	}
	refused := make(map[string]bool)
	for _, r := range result.Refusals {
		for _, id := range r.IDs {
			refused[memIDKey(id)] = true
		}
	}
	mergeSource := make(map[string]bool)
	for _, m := range result.Merges {
		for _, id := range m.IDs {
			mergeSource[memIDKey(id)] = true
		}
	}
	kept := make(map[string]bool, len(result.Kept))
	for _, id := range result.Kept {
		kept[memIDKey(id)] = true
	}

	// Every surviving emission is checked the way the replace checks it, over
	// the rows it claims: the row it restates, its merge or rewrite sources and
	// every row a superseded drop hands to it (ReplacedIDs, the rule the apply's
	// ReplacesIDs come from), plus any row already holding its text. The overflow
	// is asked first, then the scopes, and a refused emission keeps every row it
	// claims — so a keep carrying a superseded drop is refused exactly as a merge
	// is, and its rows are listed under the refusal rather than as kept or dropped.
	replaced := ReplacedIDs(&result)
	type emissionRefusal struct {
		overflow bool
		line     int
		claims   []string
		twins    []string
	}
	var refusals []emissionRefusal
	refusedEmission := make([]bool, len(result.Memories))
	for i, m := range result.Memories {
		claimKeys, twins, refs := emissionClaims(m, replaced, byID, order)
		kind := emissionKind(m, kept)
		if links, over := memory.DecisionLinksOverflow(refs); over {
			refusedEmission[i] = true
			refusals = append(refusals, emissionRefusal{overflow: true, line: len(acc.LinkOverflows), claims: claimKeys, twins: twins})
			acc.LinkOverflows = append(acc.LinkOverflows, AccountLinkOverflow{Kind: kind, Links: links, Bound: memory.MaxSourceRefLen})
			continue
		}
		sources := make([]memory.SourceScope, 0, len(claimKeys))
		for _, key := range claimKeys {
			sources = append(sources, memory.SourceScope{ID: byID[key].ID, Scope: byID[key].Scope})
		}
		if _, err := memory.FoldSourceScopes(sources); memory.IsScopeConflict(err) {
			refusedEmission[i] = true
			refusals = append(refusals, emissionRefusal{line: len(acc.ScopeRefusals), claims: claimKeys, twins: twins})
			line := AccountScopeRefusal{Kind: kind}
			for _, src := range sources {
				line.Scopes = append(line.Scopes, src.Scope)
			}
			acc.ScopeRefusals = append(acc.ScopeRefusals, line)
		}
	}
	// A twin a surviving emission takes (memory.EmissionTakesRow, the replace's own
	// rule) is rewritten, merged, dropped or kept by that emission, so the refusal
	// does not carry it.
	taken := make(map[string]bool)
	for i, m := range result.Memories {
		if refusedEmission[i] {
			continue
		}
		replaces := emissionReplaces(m, replaced)
		for n, id := range replaces {
			replaces[n] = memIDKey(id)
		}
		restates := memIDKey(m.RestatesID)
		for _, key := range append([]string{restates}, replaces...) {
			if memory.EmissionTakesRow(key, restates, replaces) {
				taken[key] = true
			}
		}
	}
	// The rows a refusal names come first and the rows it keeps only because they
	// already hold its text second, so a twin one refusal carries never takes a
	// row another refusal names. A row a merge or the grounding check already
	// accounts for stays on that line.
	refusalOwned := make(map[string]bool)
	for _, r := range refusals {
		for _, key := range r.claims {
			if refused[key] || refusalOwned[key] {
				continue
			}
			refusalOwned[key] = true
			if r.overflow {
				acc.LinkOverflows[r.line].IDs = append(acc.LinkOverflows[r.line].IDs, byID[key].ID)
				continue
			}
			acc.ScopeRefusals[r.line].IDs = append(acc.ScopeRefusals[r.line].IDs, byID[key].ID)
		}
	}
	for _, r := range refusals {
		for _, key := range r.twins {
			if mergeSource[key] || refused[key] || refusalOwned[key] || taken[key] {
				continue
			}
			refusalOwned[key] = true
			if r.overflow {
				acc.LinkOverflows[r.line].Carriers = append(acc.LinkOverflows[r.line].Carriers, byID[key].ID)
			} else {
				acc.ScopeRefusals[r.line].Carriers = append(acc.ScopeRefusals[r.line].Carriers, byID[key].ID)
			}
		}
	}
	// A refusal whose every row another line already accounts for has no id of
	// its own to list; its emission is still refused and still left out below.
	overflows := acc.LinkOverflows[:0]
	for _, line := range acc.LinkOverflows {
		if len(line.IDs)+len(line.Carriers) > 0 {
			overflows = append(overflows, line)
		}
	}
	acc.LinkOverflows = overflows
	scopes := acc.ScopeRefusals[:0]
	for _, line := range acc.ScopeRefusals {
		if len(line.IDs)+len(line.Carriers) > 0 {
			scopes = append(scopes, line)
		}
	}
	acc.ScopeRefusals = scopes

	emitted := make([]emission, 0, len(result.Memories))
	for i, m := range result.Memories {
		if refusedEmission[i] {
			continue
		}
		clamped, _ := memory.ClampContent(m.Content)
		emitted = append(emitted, emission{content: clamped, category: m.Category,
			restates: m.RestatesID, replaces: emissionReplaces(m, replaced)})
	}
	claimed := claimedRows(rows, emitted)

	dropOf := make(map[string]AccountDrop, len(result.Drops))
	for _, d := range result.Drops {
		dropOf[memIDKey(d.ID)] = AccountDrop{
			ID:        storedID(d.ID),
			Reason:    d.Reason,
			Successor: storedID(d.Successor),
			Guarded:   flagged[memIDKey(d.ID)],
		}
	}
	rewriteOf := make(map[string]AccountRewrite, len(result.Replacements))
	for _, r := range result.Replacements {
		key := memIDKey(r.ID)
		if _, claimed := dropOf[key]; claimed {
			continue
		}
		clamped, _ := memory.ClampContent(r.Text)
		rewriteOf[key] = AccountRewrite{ID: storedID(r.ID), Text: r.Text, In: present[clamped], Guarded: flagged[key]}
	}
	mergeOf := make(map[string]int, len(result.Merges))
	for _, m := range result.Merges {
		if refusedMerge(m, refusalOwned) {
			continue
		}
		clamped, _ := memory.ClampContent(m.Text)
		line := AccountMerge{IDs: storedIDs(m.IDs), Text: m.Text, In: present[clamped]}
		for _, id := range m.IDs {
			if src, ok := byID[memIDKey(id)]; ok {
				line.SourceBytes += len(src.Content)
			}
			mergeOf[memIDKey(id)] = len(acc.Merges)
		}
		acc.Merges = append(acc.Merges, line)
	}

	for _, key := range order {
		if idx, ok := mergeOf[key]; ok {
			if flagged[key] {
				acc.Merges[idx].Guarded++
			}
			continue
		}
		if refusalOwned[key] {
			continue
		}
		if rw, ok := rewriteOf[key]; ok {
			acc.Rewrites = append(acc.Rewrites, rw)
			continue
		}
		if d, ok := dropOf[key]; ok {
			acc.Drops = append(acc.Drops, d)
			continue
		}
		if refused[key] {
			continue
		}
		row := byID[key]
		if claimed[key] {
			if kept[key] {
				acc.Kept = append(acc.Kept, row.ID)
			} else {
				acc.Passed = append(acc.Passed, row.ID)
			}
			continue
		}
		reason := deletedNoCarrier
		if present[row.Content] {
			reason = deletedDuplicate
		}
		acc.Deleted = append(acc.Deleted, AccountDeleted{ID: row.ID, Reason: reason})
	}
	return acc
}

// emissionClaims is the replace's view of one emission's sources: the input rows
// it names (claimedSourceIDs — the row it restates and its ReplacesIDs), the
// input rows it does not name that already hold its text, and the source_refs of
// both, which is the set decisionLinksOverflowTx reads. The scope fold reads the
// named rows only, as inheritedScope does.
func emissionClaims(m ReflectMemory, replaced map[ReplacedKey][]string, byID map[string]memory.Memory, order []string) (named, twins, refs []string) {
	content, _ := memory.ClampContent(m.Content)
	ids := emissionReplaces(m, replaced)
	if m.RestatesID != "" {
		ids = append([]string{m.RestatesID}, ids...)
	}
	isNamed := make(map[string]bool, len(ids))
	for _, id := range ids {
		key := memIDKey(id)
		if _, ok := byID[key]; !ok || isNamed[key] {
			continue
		}
		isNamed[key] = true
		named = append(named, key)
	}
	for _, key := range order {
		row := byID[key]
		if !memory.EmissionClaimsRow(isNamed, content, key, row.Content) {
			continue
		}
		refs = append(refs, row.SourceRef)
		if !isNamed[key] {
			twins = append(twins, key)
		}
	}
	return named, twins, refs
}

// emissionReplaces is the ReplacesIDs the apply writes for m. The apply clamps
// each emission before it looks the text up, and the keys are clamped, so this
// looks up the clamped text too. The slice is the caller's own.
func emissionReplaces(m ReflectMemory, replaced map[ReplacedKey][]string) []string {
	m.Content, _ = memory.ClampContent(m.Content)
	return ProposalReplaces(m, replaced)
}

// emissionKind names the operation a refused emission came from, for its line.
func emissionKind(m ReflectMemory, kept map[string]bool) string {
	switch {
	case len(m.SourceIDs) > 1:
		return "merge"
	case len(m.SourceIDs) == 1:
		return "rewrite"
	case m.RestatesID != "" && kept[memIDKey(m.RestatesID)]:
		return "keep"
	case m.RestatesID != "":
		return "pass-through"
	default:
		return "output"
	}
}

// refusedMerge reports whether a refusal line already owns the merge's sources:
// the merge's own emission was refused, so it is listed there and not here.
func refusedMerge(m Merge, refusalOwned map[string]bool) bool {
	for _, id := range m.IDs {
		if refusalOwned[memIDKey(id)] {
			return true
		}
	}
	return false
}
