package memory

import (
	"context"
	"fmt"
)

// IsConsolidatable reports whether m may be rewritten by reflect.
// It is the Go mirror of replaceableRowSQL: a row the replace may delete,
// reuse or merge into. Every caller that decides "will reflect see this?"
// uses this predicate, so the filter lives in one place.
func IsConsolidatable(m Memory) bool {
	if m.Pinned {
		return false
	}
	if RetentionExempt(m) {
		return false
	}
	if m.Source == "manual" || m.Source == "builtin" {
		return false
	}
	if m.ResolvedAt != nil {
		return false
	}
	return true
}

// IsFrozen reports whether reflect will never consolidate m.
func IsFrozen(m Memory) bool { return !IsConsolidatable(m) }

// ReflectionExclusionStats counts, per project, how many live rows
// reflect cannot touch and why. Total is COUNT(*) for the project;
type ReflectionExclusionStats struct {
	Total          int
	Frozen         int
	Consolidatable int
	Pinned         int
	Persistent     int
	Manual         int
	Builtin        int
	Resolved       int
}

// GlobalConsolidationDiagnostics is the bounded read behind the _global
// consolidation diagnostics: the project's total row count, the count of
// reflection-written consolidatable rows, and at most MaxConsolidationInput of
// those rows in GetAll order. Truncated reports whether the count exceeds the
// rows returned.
type GlobalConsolidationDiagnostics struct {
	TotalMemories            int
	ReflectionConsolidatable int
	Rows                     []Memory
	Truncated                bool
}

const reflectionConsolidatableRowSQL = `source = 'reflection' AND ` + replaceableRowSQL

// GlobalConsolidationDiagnostics reads the _global diagnostic figures without
// loading every row: the counts are one aggregate and the planner sees at most
// MaxConsolidationInput rows, both through queryDB so a diagnostic view keeps
// them in one snapshot.
func (s *Store) GlobalConsolidationDiagnostics(ctx context.Context) (GlobalConsolidationDiagnostics, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out GlobalConsolidationDiagnostics
	counts := `SELECT COUNT(*), COUNT(CASE WHEN source = 'reflection' AND ` + replaceableRowSQL + `
		THEN 1 END) FROM memories WHERE project_id = ?`
	if err := s.queryDB().QueryRowContext(ctx, counts, GlobalProjectID).Scan(&out.TotalMemories, &out.ReflectionConsolidatable); err != nil {
		return GlobalConsolidationDiagnostics{}, fmt.Errorf("count global consolidation diagnostics: %w", err)
	}

	rows, err := s.queryDB().QueryContext(ctx, `
		SELECT `+memoryColumns+`
		FROM memories
		WHERE project_id = ? AND source = 'reflection' AND `+replaceableRowSQL+`
		ORDER BY importance DESC, created_at DESC
		LIMIT ?
	`, GlobalProjectID, MaxConsolidationInput)
	if err != nil {
		return GlobalConsolidationDiagnostics{}, fmt.Errorf("read global consolidation rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out.Rows, err = scanMemories(rows)
	if err != nil {
		return GlobalConsolidationDiagnostics{}, fmt.Errorf("read global consolidation rows: %w", err)
	}
	out.Truncated = out.ReflectionConsolidatable > MaxConsolidationInput
	return out, nil
}

// ReflectionExclusionStats returns the per-project exclusion breakdown.
// It reads through queryDB so a diagnostic transaction sees one snapshot.
func (s *Store) ReflectionExclusionStats(ctx context.Context, projectID string) (ReflectionExclusionStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var st ReflectionExclusionStats
	const q = `
		SELECT
			COUNT(*),
			COUNT(CASE WHEN pinned = 1 THEN 1 END),
			COUNT(CASE WHEN retention = '` + RetentionPersistent + `' THEN 1 END),
			COUNT(CASE WHEN source = 'manual' THEN 1 END),
			COUNT(CASE WHEN source = 'builtin' THEN 1 END),
			COUNT(CASE WHEN resolved_at IS NOT NULL THEN 1 END),
			COUNT(CASE WHEN source NOT IN ('manual','builtin') AND pinned = 0 AND resolved_at IS NULL AND COALESCE(retention,'project') <> '` + RetentionPersistent + `' THEN 1 END)
		FROM memories WHERE project_id = ?
	`
	if err := s.queryDB().QueryRowContext(ctx, q, projectID).Scan(
		&st.Total,
		&st.Pinned,
		&st.Persistent,
		&st.Manual,
		&st.Builtin,
		&st.Resolved,
		&st.Consolidatable,
	); err != nil {
		return ReflectionExclusionStats{}, fmt.Errorf("count reflection exclusions: %w", err)
	}
	st.Frozen = st.Total - st.Consolidatable
	return st, nil
}
