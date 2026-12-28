package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// passiveLinks is the live links among the rows one bucket's selection can
// touch, read once. Selection answers from it, so the refill's rounds issue no
// statements of their own.
type passiveLinks []passiveLink

type passiveLink struct {
	LinkEdge
	scopeConflict bool
}

// loadPassiveLinks reads the links among rows. A failed read is logged and
// yields none, so selection keeps every row in its fetched order.
func (s *Store) loadPassiveLinks(ctx context.Context, rows []Memory) passiveLinks {
	if len(rows) < 2 {
		return nil
	}
	args := make([]any, 0, len(rows)*2)
	for range 2 {
		for _, m := range rows {
			args = append(args, m.ID)
		}
	}
	list := strings.TrimSuffix(strings.Repeat("?,", len(rows)), ",")
	// The statement stays inline so the write-seam scan can see it is a SELECT.
	found, err := s.queryDB().QueryContext(ctx, fmt.Sprintf(`
		SELECT l.source_id, l.target_id, l.relation, l.strength, source_mem.scope, target_mem.scope
		FROM memory_links l
		JOIN memories source_mem ON source_mem.id = l.source_id
		JOIN memories target_mem ON target_mem.id = l.target_id
		WHERE l.invalidated_at IS NULL
		  AND l.relation IN ('related', 'duplicate', 'supersedes', 'contradicts')
		  AND l.source_id IN (%s) AND l.target_id IN (%s)
	`, list, list), args...)
	if err != nil {
		s.logger.Warn("candidates: passive link lookup failed", "error", err)
		return nil
	}
	defer found.Close() //nolint:errcheck
	links, err := scanPassiveLinks(found)
	if err != nil {
		s.logger.Warn("candidates: passive link lookup failed", "error", err)
		return nil
	}
	return links
}

func scanPassiveLinks(rows *sql.Rows) (passiveLinks, error) {
	var out passiveLinks
	for rows.Next() {
		var l passiveLink
		var sourceScope, targetScope sql.NullString
		if err := rows.Scan(&l.From, &l.To, &l.Relation, &l.Strength, &sourceScope, &targetScope); err != nil {
			return nil, err
		}
		l.scopeConflict = ScopesConflict(parseScope(sourceScope), parseScope(targetScope))
		out = append(out, l)
	}
	return out, rows.Err()
}

// supersededBy is supersedePenaltyRows over the loaded links.
func (links passiveLinks) supersededBy(ids []string, protected map[string]bool) map[string][]string {
	in := passiveIDSet(ids)
	out := map[string][]string{}
	for _, l := range links {
		if l.Relation == "supersedes" && !l.scopeConflict && !protected[l.To] && in[l.From] && in[l.To] {
			out[l.To] = append(out[l.To], l.From)
		}
	}
	return out
}

// nearDuplicates is nearDuplicatePenaltyRows over the loaded links: ids is in
// rank order.
func (links passiveLinks) nearDuplicates(ids []string, protected map[string]bool, threshold float64) []demotionPairs {
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i
	}
	var pairs []demotionPairs
	for _, l := range links {
		_, from := rank[l.From]
		_, to := rank[l.To]
		if from && to && nearDuplicateEdge(l.LinkEdge, l.scopeConflict, threshold) {
			pairs = append(pairs, nearDuplicateVerdict(l.LinkEdge, rank, protected))
		}
	}
	return pairs
}

// restatingDropped pairs each row of ids with the rows an earlier refill round
// dropped that it restates. A row loses only to a dropped row that was read
// before it and would also rank above it in one window, and never to one that
// itself lost to this row. The read-order half keeps a superseder fetched from
// far below the window from taking out a row read before it.
func (links passiveLinks) restatingDropped(ids []string, prior passiveDropped, threshold float64) []demotionPairs {
	if len(prior.rows) == 0 {
		return nil
	}
	in := passiveIDSet(ids)
	var pairs []demotionPairs
	for _, l := range links {
		if !nearDuplicateEdge(l.LinkEdge, l.scopeConflict, threshold) {
			continue
		}
		for _, end := range [2][2]string{{l.From, l.To}, {l.To, l.From}} {
			row, gone := end[0], end[1]
			lostTo, dropped := prior.lostTo[gone]
			if !in[row] || !dropped || containsString(lostTo, row) || prior.position(gone) >= prior.position(row) || prior.place[gone] >= prior.place[row] {
				continue
			}
			pairs = append(pairs, demotionPairs{loser: row, winner: gone})
		}
	}
	return pairs
}

// contradicting is contradictingIDs over the loaded links.
func (links passiveLinks) contradicting(ids []string) map[string]bool {
	in := passiveIDSet(ids)
	out := map[string]bool{}
	for _, l := range links {
		if l.Relation == "contradicts" && in[l.From] && in[l.To] {
			out[l.From], out[l.To] = true, true
		}
	}
	return out
}

// exemptReplacements is exemptReplacementPairs over the loaded links. rows must
// hold both ends of every pair that can be exempted.
func (links passiveLinks) exemptReplacements(pairs []demotionPairs, rows []Memory, now time.Time) []demotionPairs {
	parties := replacementParties(pairs, rows)
	if len(parties) < 2 {
		return pairs
	}
	cands := make([]Candidate, len(parties))
	for i, m := range parties {
		cands[i] = Candidate{Memory: m}
	}
	edges := make([]LinkEdge, len(links))
	for i, l := range links {
		edges[i] = l.LinkEdge
	}
	return withoutReplacementPairs(pairs, replacementPairKeys(lexicalReplacements(cands, edges, now)))
}

func passiveIDSet(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// passiveDropped is what the earlier refill rounds removed: the rows, what each
// lost to, every row's place in the widened read, and, for the round being
// selected, every row's place in one window holding them all.
type passiveDropped struct {
	rows   []Memory
	lostTo map[string][]string
	order  map[string]int
	place  map[string]int
}

func (d passiveDropped) ids() []string {
	out := make([]string, len(d.rows))
	for i, m := range d.rows {
		out[i] = m.ID
	}
	return out
}

// position places a row the widened read does not hold behind every row it does.
func (d passiveDropped) position(id string) int {
	if at, ok := d.order[id]; ok {
		return at
	}
	return len(d.order)
}
