package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AsOfRow is one memory's state at the requested instant.
type AsOfRow struct {
	Memory

	VersionRecordedAt string
	VersionPhase      string

	// SupersededBy is the newest live supersede source at T whose current scope
	// does not conflict with the row's, and empty when no such live edge claims
	// it. SupersededByAll carries every compatible live source at T, newest
	// first, so demotion and marking use any co-present edge rather than only
	// the newest.
	SupersededBy    string
	SupersededByAll []string
}

// AsOfSet is one project's memory set as it stood at an instant.
type AsOfSet struct {
	Rows    []AsOfRow
	Unknown []AsOfRow
	AsOf    time.Time
}

// UnknownNote is the sentence a surface must show when Unknown is non-empty, and
// "" when it is not. It is a method rather than a field so a caller cannot
// render a disclosure that is no longer true: the note is a statement about this
// set, and a set that is complete has none to make.
func (s *AsOfSet) UnknownNote() string {
	if s == nil {
		return ""
	}
	return AsOfUnknownNote(len(s.Unknown))
}

// UnknownIDs is the ids Unknown names, for a caller that reports the gap as a
// list rather than a count.
func (s *AsOfSet) UnknownIDs() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.Unknown))
	for _, r := range s.Unknown {
		out = append(out, r.ID)
	}
	return out
}

// Live returns the rows a knowledge surface shows: the known ones that were not
// resolved at T. It is a named filter so a caller cannot invent its own idea of
// "live" — the current read excludes resolved rows in SQL
// (GetTopMemories) and a historical read has to exclude them by the same rule
// or the two surfaces would disagree about what a project knows.
func (s *AsOfSet) Live() []AsOfRow {
	if s == nil {
		return nil
	}
	out := make([]AsOfRow, 0, len(s.Rows))
	for _, r := range s.Rows {
		if r.ResolvedAt == nil {
			out = append(out, r)
		}
	}
	return out
}

// asOfStampLayout is fixed-width so SQLite's lexical comparison against stored
// stamps keeps time order whether a stored stamp carries no fraction, one
// digit or all nine.
const asOfStampLayout = StoredStampLayout + ".000000000"

func asOfStamp(t time.Time) string { return t.UTC().Format(asOfStampLayout) }

// asOfScopeClause is the project predicate and its arguments, matching the
// retrieval legs' three-way distinction. One function applies it to both the
// history and live tables so they cannot disagree about scope.
func asOfScopeClause(mode ProjectMode, projectID string) (string, []any) {
	switch mode {
	case AllProjects:
		return "1 = 1", nil
	case GlobalOnly:
		return "project_id = ?", []any{GlobalProjectID}
	default:
		return "(project_id = ? OR project_id = ?)", []any{projectID, GlobalProjectID}
	}
}

// ReadMemoriesAsOf reads the set a project held at t from any handle. It is a
// package function because most callers hold no Store — the same reason the
// penalty helpers are.
func ReadMemoriesAsOf(ctx context.Context, q Queryer, mode ProjectMode, projectID string, t time.Time) (*AsOfSet, error) {
	stamp := asOfStamp(t)
	clause, clauseArgs := asOfScopeClause(mode, projectID)
	historyScope := qualifyScopeClause(clause, "h")
	memoryScope := qualifyScopeClause(clause, "m")

	rows, err := q.QueryContext(ctx, `
		WITH newest AS (
		    SELECT h.memory_id, h.project_id, h.recorded_at, h.phase, h.content,
		           h.category, h.importance, h.resolved_at, h.source, h.related_id,
		           ROW_NUMBER() OVER (PARTITION BY h.memory_id
		                               ORDER BY h.recorded_at DESC, h.rowid DESC) AS rn
		    FROM memory_history h
		    WHERE h.recorded_at <= ? AND `+historyScope+`
		),
		-- One event per edge, so the newest supersede/unsupersede row per
		-- (memory, related_id) decides that edge; a live claim is then any edge
		-- whose newest event is a supersede. Withdrawing one of two live
		-- superseders must not clear the other edge.
		claim AS (
		    SELECT h.memory_id, h.phase, h.related_id, h.recorded_at,
		           h.rowid AS history_rowid,
		           ROW_NUMBER() OVER (PARTITION BY h.memory_id, h.related_id
		                               ORDER BY h.recorded_at DESC, h.rowid DESC) AS edge_rn
		    FROM memory_history h
		    WHERE h.recorded_at <= ?
		      AND h.phase IN ('`+phaseSupersede+`', '`+phaseUnsupersede+`')
		      AND `+historyScope+`
		),
		live_claim AS (
		    SELECT c.memory_id, c.related_id,
		           COALESCE(sm.scope, '') AS source_scope,
		           ROW_NUMBER() OVER (PARTITION BY c.memory_id
		                               ORDER BY c.recorded_at DESC, c.history_rowid DESC) AS rn
		    FROM claim c
		    LEFT JOIN memories sm ON sm.id = c.related_id
		    WHERE c.edge_rn = 1 AND c.phase = '`+phaseSupersede+`'
		),
		-- Every live source a target has at T, numbered newest first so the newest
		-- is primary and any co-present source can still demote or mark the row.
		live_claim_all AS (
		    SELECT memory_id,
		           json_group_array(json_object('rn', rn, 'id', related_id, 'scope', source_scope)) AS sources
		    FROM live_claim
		    GROUP BY memory_id
		),
		versioned AS (
		    SELECT v.memory_id, v.project_id, v.recorded_at, v.phase, v.content,
		           v.category, v.importance, v.resolved_at, v.source,
		           c.sources AS superseded_by_all
		    FROM newest v
		    LEFT JOIN live_claim_all c ON c.memory_id = v.memory_id
		    WHERE v.rn = 1 AND v.phase <> '`+phaseDelete+`'
		),
		-- The unversioned rows: the in-scope memories that existed at T and have
		-- NO version recorded at or before it. Both halves of this are time-bounded,
		-- which is the whole content of the test. An unbounded NOT EXISTS answered a
		-- different question — "does this memory have history at all" — and a
		-- pre-v17 memory that the lifecycle touched after the upgrade has history
		-- (a resolve, a supersede, a delete, a reflection reuse: only UpdateMemory
		-- files a baseline, and every other first write records the state it read),
		-- so the memory was in neither half of the read and VANISHED from an answer
		-- it belongs to. Left unsaid, a vanished memory is indistinguishable from a
		-- memory that was never there.
		--
		-- The second half reaches the tombstones, because those have no row left to
		-- select from: a delete takes the memory, so a pre-v17 memory deleted after T
		-- has neither a live row nor a version at or before T, and reporting the gap
		-- needs the tombstone's own project id. Its text is not used — a delete row
		-- is dated D and says what the memory held at D, which is not a claim about
		-- T.
		--
		-- A tombstone has no created_at, so this half reads creation from the
		-- history: a save row is filed only when a row is inserted, and one at or
		-- before T is already excluded above, so any save row left is a memory
		-- created after T. An import row proves nothing of the kind, because an
		-- import keeps the artifact's created_at.
		--
		-- The two halves are NOT disjoint, and two things are needed for one memory
		-- to be counted once. First, "tombstoned" does not imply "not live": a
		-- snapshot restore reinstates the row under the id it recorded (and appends
		-- its own restore row), so a memory that was deleted and then restored is
		-- live, is in scope by created_at, and has no version at or before T — it
		-- matched both halves, and one memory was disclosed as two. Second, a memory
		-- can hold MORE THAN ONE tombstone (delete, restore, delete again), so the
		-- tombstone half is ranked per memory and keeps its newest row — the same
		-- (recorded_at DESC, rowid DESC) ranking the version set uses, because both
		-- are the same question: one row per memory. Either defect alone reaches
		-- CandidateSet.Unrecorded and every surface's count.
		unrecorded AS (
		    SELECT m.id AS memory_id, m.project_id, m.created_at
		    FROM memories m
		    WHERE m.created_at <= ?
		      AND NOT EXISTS (SELECT 1 FROM memory_history h
		                      WHERE h.memory_id = m.id AND h.recorded_at <= ?)
		      AND `+memoryScope+`
		    UNION ALL
		    SELECT memory_id, project_id, NULL FROM (
		        SELECT h.memory_id, h.project_id,
		               ROW_NUMBER() OVER (PARTITION BY h.memory_id
		                                  ORDER BY h.recorded_at DESC, h.rowid DESC) AS rn
		        FROM memory_history h
		        WHERE h.phase = '`+phaseDelete+`'
		          AND NOT EXISTS (SELECT 1 FROM memory_history v
		                          WHERE v.memory_id = h.memory_id AND v.recorded_at <= ?)
		          AND NOT EXISTS (SELECT 1 FROM memories m WHERE m.id = h.memory_id)
		          AND NOT EXISTS (SELECT 1 FROM memory_history c
		                          WHERE c.memory_id = h.memory_id AND c.phase = '`+phaseSave+`')
		          AND `+historyScope+`
		    ) WHERE rn = 1
		)
		SELECT memory_id, project_id, known, phase, recorded_at, content, category,
		       importance, resolved_at, source, superseded_by_all,
		       created_at, updated_at, tags, pinned, scope, valid_from, valid_until,
		       verified_at, access_count, last_accessed, agent, session_id,
		       source_ref, confidence
		FROM (
		    SELECT v.memory_id, v.project_id, 1 AS known, v.phase, v.recorded_at,
		           v.content, v.category, v.importance, v.resolved_at, v.source,
		           v.superseded_by_all,
		           m.created_at, m.updated_at, m.tags, m.pinned, m.scope,
		           m.valid_from, m.valid_until, m.verified_at, m.access_count,
		           m.last_accessed, m.agent, m.session_id, m.source_ref, m.confidence
		    FROM versioned v
		    LEFT JOIN memories m ON m.id = v.memory_id
		    UNION ALL
		    SELECT u.memory_id, u.project_id, 0, NULL, NULL,
		           NULL, NULL, NULL, NULL, NULL,
		           NULL,
		           u.created_at, m.updated_at, m.tags, m.pinned, m.scope,
		           m.valid_from, m.valid_until, m.verified_at, m.access_count,
		           m.last_accessed, m.agent, m.session_id, m.source_ref, m.confidence
		    FROM unrecorded u
		    LEFT JOIN memories m ON m.id = u.memory_id
		)`, asOfArgs(stamp, clauseArgs)...)
	if err != nil {
		return nil, fmt.Errorf("read memories as of %s: %w", FormatAsOfInstant(t), err)
	}
	defer rows.Close() //nolint:errcheck

	set := &AsOfSet{AsOf: t}
	for rows.Next() {
		var (
			r                                            AsOfRow
			known                                        int
			phase, recordedAt, content, category, source sql.NullString
			importance                                   sql.NullFloat64
			resolvedAt, supersededByAll                  sql.NullString
			createdAt, updatedAt, tagsJSON               sql.NullString
			pinned                                       sql.NullInt64
			scopeRaw, validFrom, validUntil, verifiedAt  sql.NullString
			accessCount                                  sql.NullInt64
			lastAccessed, agent, sessionID, sourceRef    sql.NullString
			confidence                                   sql.NullFloat64
		)
		if err := rows.Scan(
			&r.ID, &r.ProjectID, &known, &phase, &recordedAt, &content, &category,
			&importance, &resolvedAt, &source, &supersededByAll,
			&createdAt, &updatedAt, &tagsJSON, &pinned, &scopeRaw,
			&validFrom, &validUntil, &verifiedAt, &accessCount,
			&lastAccessed, &agent, &sessionID, &sourceRef, &confidence,
		); err != nil {
			return nil, fmt.Errorf("scan memories as of %s: %w", FormatAsOfInstant(t), err)
		}
		// than fresh, so an unreadable age can never win a ranking.
		r.CreatedAt = asOfCreatedAt(createdAt.String, recordedAt.String, t)
		r.VersionPhase = phase.String
		r.VersionRecordedAt = recordedAt.String
		r.UpdatedAt = updatedAt.String
		r.Pinned = pinned.Int64 == 1
		r.AccessCount = int(accessCount.Int64)
		if tagsJSON.Valid {
			var tags []string
			if err := json.Unmarshal([]byte(tagsJSON.String), &tags); err == nil {
				r.Tags = tags
			}
		}
		r.Scope = parseScope(scopeRaw)
		r.SupersededByAll = parseAsOfSuperseders(supersededByAll, r.Scope)
		if len(r.SupersededByAll) > 0 {
			r.SupersededBy = r.SupersededByAll[0]
		}
		// --as-of opens the store read-only) must not name a column a store predating
		r.Importance = float32(importance.Float64)
		if confidence.Valid {
			v := confidence.Float64
			r.Confidence = &v
		}
		r.LastAccessed = optionalString(lastAccessed)
		r.Agent = optionalText(agent)
		r.SessionID = optionalText(sessionID)
		r.SourceRef = optionalText(sourceRef)
		r.ValidFrom = optionalString(validFrom)
		r.ValidUntil = optionalString(validUntil)
		r.VerifiedAt = optionalString(verifiedAt)

		if known == 0 {
			// Reported, never guessed. The state columns stay empty whatever the
			set.Unknown = append(set.Unknown, r)
			continue
		}
		r.Content = content.String
		r.Category = category.String
		r.Source = source.String
		if resolvedAt.Valid {
			v := resolvedAt.String
			r.ResolvedAt = &v
		}
		set.Rows = append(set.Rows, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate memories as of %s: %w", FormatAsOfInstant(t), err)
	}
	sortAsOfRows(set.Rows, t)
	sort.SliceStable(set.Unknown, func(i, j int) bool {
		if set.Unknown[i].CreatedAt != set.Unknown[j].CreatedAt {
			return set.Unknown[i].CreatedAt < set.Unknown[j].CreatedAt
		}
		return set.Unknown[i].ID < set.Unknown[j].ID
	})
	return set, nil
}

type asOfSuperseder struct {
	RN    int    `json:"rn"`
	ID    string `json:"id"`
	Scope string `json:"scope"`
}

// parseAsOfSuperseders decodes every live supersede source carried for a row,
// returned newest first with scope-conflicting edges dropped against the current
// target scope. The SQL aggregate does not promise array order, so the stored
// recency rank decides it rather than the aggregate's output order.
func parseAsOfSuperseders(v sql.NullString, targetScope map[string]string) []string {
	if !v.Valid || v.String == "" {
		return nil
	}
	var entries []asOfSuperseder
	if err := json.Unmarshal([]byte(v.String), &entries); err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].RN < entries[j].RN })
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.ID == "" || ScopesConflict(parseScopeJSON([]byte(e.Scope)), targetScope) {
			continue
		}
		out = append(out, e.ID)
	}
	return out
}

func asOfArgs(stamp string, scope []any) []any {
	args := make([]any, 0, 7+3*len(scope))
	args = append(args, stamp) // version set: the instant
	args = append(args, scope...)
	args = append(args, stamp) // supersede claim: the instant
	args = append(args, scope...)
	args = append(args, stamp, stamp) // unversioned live rows: created_at, then history
	args = append(args, scope...)
	args = append(args, stamp) // unversioned tombstones: the history bound
	args = append(args, scope...)
	return args
}

// asOfCreatedAt is the instant a memory's AGE is measured from at T.
func asOfCreatedAt(createdAt, versionRecordedAt string, at time.Time) string {
	stamp := parseCreatedAt(createdAt)
	if !stamp.IsZero() && !stamp.After(at) {
		return createdAt
	}
	if versionRecordedAt == "" {
		return createdAt
	}
	return versionRecordedAt
}

func optionalString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func optionalText(v sql.NullString) string {
	if !v.Valid {
		return ""
	}
	return v.String
}

func qualifyScopeClause(clause, table string) string {
	if clause == "1 = 1" {
		return clause
	}
	return strings.ReplaceAll(clause, "project_id", table+".project_id")
}

// sortAsOfRows orders a set the way GetTopMemories orders the current one:
// composite score descending, then importance, then the newer memory, then id.
func sortAsOfRows(rows []AsOfRow, t time.Time) {
	if len(rows) < 2 {
		return
	}
	type rankedRow struct {
		row   AsOfRow
		score float64
	}
	ranked := make([]rankedRow, len(rows))
	for i := range rows {
		r := rows[i]
		ranked[i] = rankedRow{
			row:   r,
			score: float64(r.Importance) * DecayFactor(r.Category, r.Content, RetentionProject, r.Pinned, ageDays(r.CreatedAt, t)),
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.row.Importance != b.row.Importance {
			return a.row.Importance > b.row.Importance
		}
		if a.row.CreatedAt != b.row.CreatedAt {
			return a.row.CreatedAt > b.row.CreatedAt
		}
		return a.row.ID < b.row.ID
	})
	for i := range ranked {
		rows[i] = ranked[i].row
	}
}

// MemoriesAsOf reads the memory set this store's project held at t.
func (s *Store) MemoriesAsOf(ctx context.Context, projectID string, t time.Time) (*AsOfSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return ReadMemoriesAsOf(ctx, s.queryDB(), ProjectScoped, projectID, t)
}

// MemoriesAsOfAll is MemoriesAsOf with no project predicate, for a
// cross-project historical read. The set is the union of every project's, and a
// version row's own project_id decides which bucket each memory falls in, so a
// memory that had already been promoted is counted under the bucket it was in at
// T.
func (s *Store) MemoriesAsOfAll(ctx context.Context, t time.Time) (*AsOfSet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return ReadMemoriesAsOf(ctx, s.queryDB(), AllProjects, "", t)
}
