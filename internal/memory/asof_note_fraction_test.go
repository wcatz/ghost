package memory

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// TestAsOfNotesKeepFractionalInstant: the shared as_of sentences name the
// requested instant. Formatting with time.RFC3339 drops a fractional second, so
// the answer names an instant other than the one asked about.
func TestAsOfNotesKeepFractionalInstant(t *testing.T) {
	at := time.Date(2026, 1, 15, 12, 0, 0, 200_000_000, time.UTC)
	const want = "2026-01-15T12:00:00.2Z"
	notes := []struct {
		name string
		text string
	}{
		{"source note", AsOfSourceNote(at)},
		{"validity note", AsOfValidityNote(at, 0)},
		{"borrowed window note", AsOfBorrowedWindowNote(at)},
	}
	for _, note := range notes {
		if !strings.Contains(note.text, want) {
			t.Errorf("%s does not name the fractional instant %s: %s", note.name, want, note.text)
		}
	}
}

// wrongShapeQueryer answers every query with its own SQL, so a ReadMemoriesAsOf
// failure can be driven on a real database without a fake store method.
type wrongShapeQueryer struct {
	db    *sql.DB
	query string
}

func (q wrongShapeQueryer) QueryContext(ctx context.Context, _ string, _ ...any) (*sql.Rows, error) {
	return q.db.QueryContext(ctx, q.query)
}

func (q wrongShapeQueryer) QueryRowContext(ctx context.Context, _ string, _ ...any) *sql.Row {
	return q.db.QueryRowContext(ctx, q.query)
}

// TestReadMemoriesAsOfErrorKeepsFractionalInstant: each error path in
// ReadMemoriesAsOf names the instant through FormatAsOfInstant. Formatting the
// SQL stamp instead put the second-precision stored layout in the error, so a
// caller read two different instants in one answer.
func TestReadMemoriesAsOfErrorKeepsFractionalInstant(t *testing.T) {
	at := time.Date(2026, 1, 15, 12, 0, 0, 200_000_000, time.UTC)
	const want = "2026-01-15T12:00:00.2Z"
	check := func(t *testing.T, err error, verb string) {
		t.Helper()
		if err == nil {
			t.Fatalf("ReadMemoriesAsOf returned no error for %s", verb)
		}
		if !strings.Contains(err.Error(), verb+" memories as of "+want) {
			t.Errorf("%s error does not name the fractional instant %s: %v", verb, want, err)
		}
		if strings.Contains(err.Error(), "2026-01-15 12:00:00") {
			t.Errorf("%s error still emits the second-precision stored stamp: %v", verb, err)
		}
	}

	t.Run("read", func(t *testing.T) {
		db, err := OpenDB(":memory:")
		if err != nil {
			t.Fatalf("OpenDB: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		_, err = ReadMemoriesAsOf(context.Background(), db, ProjectScoped, testProject, at)
		check(t, err, "read")
	})

	shapeDB, err := OpenDB(":memory:")
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { _ = shapeDB.Close() })

	t.Run("scan", func(t *testing.T) {
		_, err := ReadMemoriesAsOf(context.Background(), wrongShapeQueryer{db: shapeDB, query: "SELECT 1"}, ProjectScoped, testProject, at)
		check(t, err, "scan")
	})

	t.Run("iterate", func(t *testing.T) {
		// The first row scans cleanly into the 25 expected columns; stepping to
		// the second row fails in SQLite, which surfaces through rows.Err.
		const iterateErrorQuery = `SELECT
			CASE WHEN r.n = 2 THEN json('{') ELSE 'ok' END,
			'p', 1, NULL, NULL, NULL, NULL, 0, NULL, NULL,
			NULL, NULL, NULL, NULL, 0, NULL, NULL, NULL, NULL,
			0, NULL, NULL, NULL, NULL, 0
			FROM (SELECT 1 AS n UNION ALL SELECT 2) r`
		_, err := ReadMemoriesAsOf(context.Background(), wrongShapeQueryer{db: shapeDB, query: iterateErrorQuery}, ProjectScoped, testProject, at)
		check(t, err, "iterate")
	})
}
