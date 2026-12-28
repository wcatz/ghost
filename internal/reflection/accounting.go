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

// AccountScopeRefusal describes one merge refused because source scopes disagree.
type AccountScopeRefusal struct {
	IDs    []string
	Scopes []map[string]string
}

// AccountLinkOverflow describes one merge refused because its folded links do not fit.
type AccountLinkOverflow struct {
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
		present[m.Content] = true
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
	overflowLinks := make(map[int]int)
	overflowClaims := make(map[int][]string)
	scopeRefused := make(map[int]bool)
	refusedText := make(map[string]int)
	for i, m := range result.Merges {
		if !present[m.Text] {
			continue
		}
		named := make(map[string]bool, len(m.IDs))
		for _, id := range m.IDs {
			named[storedID(id)] = true
		}
		var refs, claims []string
		for _, key := range order {
			if row := byID[key]; memory.EmissionClaimsRow(named, m.Text, row.ID, row.Content) {
				refs = append(refs, row.SourceRef)
				claims = append(claims, key)
			}
		}
		if links, over := memory.DecisionLinksOverflow(refs); over {
			overflowLinks[i] = links
			overflowClaims[i] = claims
			refusedText[m.Text]++
			continue
		}
		sources := make([]memory.SourceScope, 0, len(m.IDs))
		for _, id := range m.IDs {
			if src, ok := byID[memIDKey(id)]; ok {
				sources = append(sources, memory.SourceScope{ID: src.ID, Scope: src.Scope})
			}
		}
		if _, err := memory.FoldSourceScopes(sources); memory.IsScopeConflict(err) {
			scopeRefused[i] = true
			refusedText[m.Text]++
		}
	}
	emitted := make([]emission, 0, len(result.Memories))
	for _, m := range result.Memories {
		if refusedText[m.Content] > 0 {
			refusedText[m.Content]--
			continue
		}
		emitted = append(emitted, emission{content: m.Content, category: m.Category, restates: m.RestatesID})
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
		rewriteOf[key] = AccountRewrite{ID: storedID(r.ID), Text: r.Text, In: present[r.Text], Guarded: flagged[key]}
	}
	refused := make(map[string]bool)
	for _, r := range result.Refusals {
		for _, id := range r.IDs {
			refused[memIDKey(id)] = true
		}
	}
	kept := make(map[string]bool, len(result.Kept))
	for _, id := range result.Kept {
		kept[memIDKey(id)] = true
	}
	mergeOf := make(map[string]int, len(result.Merges))
	scopeOwned := make(map[string]bool)
	overflowOwned := make(map[string]bool)
	overflowLine := make(map[int]int)
	for i, m := range result.Merges {
		if links, ok := overflowLinks[i]; ok {
			overflowLine[i] = len(acc.LinkOverflows)
			acc.LinkOverflows = append(acc.LinkOverflows, AccountLinkOverflow{
				IDs: storedIDs(m.IDs), Links: links, Bound: memory.MaxSourceRefLen,
			})
			for _, id := range m.IDs {
				overflowOwned[memIDKey(id)] = true
			}
			continue
		}
		if scopeRefused[i] {
			line := AccountScopeRefusal{IDs: storedIDs(m.IDs)}
			for _, id := range m.IDs {
				line.Scopes = append(line.Scopes, byID[memIDKey(id)].Scope)
				scopeOwned[memIDKey(id)] = true
			}
			acc.ScopeRefusals = append(acc.ScopeRefusals, line)
			continue
		}
		line := AccountMerge{IDs: storedIDs(m.IDs), Text: m.Text, In: present[m.Text]}
		for _, id := range m.IDs {
			if src, ok := byID[memIDKey(id)]; ok {
				line.SourceBytes += len(src.Content)
			}
			mergeOf[memIDKey(id)] = len(acc.Merges)
		}
		acc.Merges = append(acc.Merges, line)
	}
	mergeSource := make(map[string]bool)
	for _, m := range result.Merges {
		for _, id := range m.IDs {
			mergeSource[memIDKey(id)] = true
		}
	}
	for i := range result.Merges {
		idx, ok := overflowLine[i]
		if !ok {
			continue
		}
		for _, key := range overflowClaims[i] {
			if mergeSource[key] || refused[key] || overflowOwned[key] {
				continue
			}
			overflowOwned[key] = true
			acc.LinkOverflows[idx].Carriers = append(acc.LinkOverflows[idx].Carriers, byID[key].ID)
		}
	}

	for _, key := range order {
		if idx, ok := mergeOf[key]; ok {
			if flagged[key] {
				acc.Merges[idx].Guarded++
			}
			continue
		}
		if overflowOwned[key] {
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
		if scopeOwned[key] {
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
