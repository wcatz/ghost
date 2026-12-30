package memory

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type globalDiagnosticRow struct {
	id       string
	content  string
	source   string
	priority string
	created  string
	pinned   int
	resolved any
	retained string
	conf     any
}

func insertGlobalDiagnosticRows(t *testing.T, s *Store, rows []globalDiagnosticRow) {
	t.Helper()
	if err := s.EnsureProject(context.Background(), GlobalProjectID, GlobalProjectID, "global"); err != nil {
		t.Fatalf("EnsureProject _global: %v", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range rows {
		if _, err := tx.Exec(`
			INSERT INTO memories (id, project_id, category, content, source, importance, created_at, updated_at, pinned, resolved_at, retention, confidence)
			VALUES (?, ?, 'fact', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.id, GlobalProjectID, r.content, r.source, r.priority, r.created, r.created, r.pinned, r.resolved, r.retained, r.conf); err != nil {
			t.Fatalf("insert row %s: %v", r.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func TestGlobalConsolidationDiagnosticsCountsAndBoundsRows(t *testing.T) {
	s := testStore(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var rows []globalDiagnosticRow
	next := 0
	add := func(content, source string, pinned int, resolved any, retained string) {
		t.Helper()
		id := fmt.Sprintf("row-%04d", next)
		stamp := base.Add(time.Duration(next) * time.Second).Format(StoredStampLayout)
		next++
		rows = append(rows, globalDiagnosticRow{
			id: id, content: content, source: source, priority: "0.5", created: stamp,
			pinned: pinned, resolved: resolved, retained: retained,
		})
	}
	add("ordinary global row", "mcp", 0, nil, "project")
	add("the relay listens on port 2222", "reflection", 1, nil, "project")
	add("the relay listens on port 2223", "reflection", 0, "2026-01-01 00:00:00", "project")
	add("the relay listens on port 2224", "reflection", 0, nil, "persistent")
	add("the relay listens on port 2225", "manual", 0, nil, "project")
	add("the relay listens on port 2226", "builtin", 0, nil, "project")
	for i := 0; i < MaxConsolidationInput+3; i++ {
		add(fmt.Sprintf("reflection row %04d", i), "reflection", 0, nil, "project")
	}
	insertGlobalDiagnosticRows(t, s, rows)

	got, err := s.GlobalConsolidationDiagnostics(context.Background())
	if err != nil {
		t.Fatalf("GlobalConsolidationDiagnostics: %v", err)
	}
	if got.TotalMemories != len(rows) {
		t.Errorf("TotalMemories = %d, want %d", got.TotalMemories, len(rows))
	}
	if got.ReflectionConsolidatable != MaxConsolidationInput+3 {
		t.Errorf("ReflectionConsolidatable = %d, want %d", got.ReflectionConsolidatable, MaxConsolidationInput+3)
	}
	if !got.Truncated {
		t.Error("Truncated = false, want true past the diagnostic bound")
	}
	if len(got.Rows) != MaxConsolidationInput {
		t.Fatalf("Rows = %d, want at most %d", len(got.Rows), MaxConsolidationInput)
	}
	wantFirst := "reflection row 2002"
	if got.Rows[0].Content != wantFirst {
		t.Errorf("first planned row = %q, want the newest reflection row %q", got.Rows[0].Content, wantFirst)
	}
	wantLast := "reflection row 0003"
	if got.Rows[len(got.Rows)-1].Content != wantLast {
		t.Errorf("last planned row = %q, want %q", got.Rows[len(got.Rows)-1].Content, wantLast)
	}
}

func TestGlobalConsolidationDiagnosticsExcludesNonReflectionAndFrozenRows(t *testing.T) {
	s := testStore(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var rows []globalDiagnosticRow
	next := 0
	add := func(content, source string, pinned int, resolved any, retained string) {
		stamp := base.Add(time.Duration(next) * time.Second).Format(StoredStampLayout)
		rows = append(rows, globalDiagnosticRow{
			id: fmt.Sprintf("small-%04d", next), content: content, source: source, priority: "0.5", created: stamp,
			pinned: pinned, resolved: resolved, retained: retained,
		})
		next++
	}
	add("reflection one", "reflection", 0, nil, "project")
	add("reflection two", "reflection", 0, nil, "project")
	add("agent global", "mcp", 0, nil, "project")
	add("pinned reflection", "reflection", 1, nil, "project")
	add("resolved reflection", "reflection", 0, "2026-01-01 00:00:00", "project")
	add("persistent reflection", "reflection", 0, nil, "persistent")
	add("manual reflection", "manual", 0, nil, "project")
	insertGlobalDiagnosticRows(t, s, rows)

	got, err := s.GlobalConsolidationDiagnostics(context.Background())
	if err != nil {
		t.Fatalf("GlobalConsolidationDiagnostics: %v", err)
	}
	if got.TotalMemories != len(rows) {
		t.Errorf("TotalMemories = %d, want %d", got.TotalMemories, len(rows))
	}
	if got.ReflectionConsolidatable != 2 {
		t.Errorf("ReflectionConsolidatable = %d, want 2", got.ReflectionConsolidatable)
	}
	if got.Truncated {
		t.Error("Truncated = true below the diagnostic bound")
	}
	if len(got.Rows) != 2 {
		t.Fatalf("Rows = %d, want 2", len(got.Rows))
	}
	for _, m := range got.Rows {
		if m.Source != "reflection" || !IsConsolidatable(m) {
			t.Errorf("returned row %s is not a reflection-written consolidatable row: source=%q pinned=%v resolved=%v retention=%q",
				m.ID, m.Source, m.Pinned, m.ResolvedAt != nil, m.Retention)
		}
	}
}

func TestGlobalConsolidationDiagnosticsDoesNotDecodeRowsPastTheBound(t *testing.T) {
	s := testStore(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := make([]globalDiagnosticRow, 0, MaxConsolidationInput+1)
	for i := 0; i < MaxConsolidationInput+1; i++ {
		stamp := base.Add(time.Duration(i) * time.Second).Format(StoredStampLayout)
		var conf any
		if i == 0 {
			conf = "not-a-number"
		}
		rows = append(rows, globalDiagnosticRow{
			id: fmt.Sprintf("bound-%04d", i), content: fmt.Sprintf("reflection row %04d", i),
			source: "reflection", priority: "0.5", created: stamp, retained: "project", conf: conf,
		})
	}
	insertGlobalDiagnosticRows(t, s, rows)

	got, err := s.GlobalConsolidationDiagnostics(context.Background())
	if err != nil {
		t.Fatalf("GlobalConsolidationDiagnostics decoded a row past the bound: %v", err)
	}
	if !got.Truncated {
		t.Error("Truncated = false, want true")
	}
	if len(got.Rows) != MaxConsolidationInput {
		t.Fatalf("Rows = %d, want %d", len(got.Rows), MaxConsolidationInput)
	}
	if got.ReflectionConsolidatable != MaxConsolidationInput+1 {
		t.Errorf("ReflectionConsolidatable = %d, want %d", got.ReflectionConsolidatable, MaxConsolidationInput+1)
	}
}
