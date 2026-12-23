package portable

import (
	"context"
	"strings"
	"testing"
)

// TestImportNeverRestoresATokenShapedPointerFromTheStore: an older store can
// hold a task or decision under a token-shaped id. A pointer at it in an
// artifact must not be written back onto a new record just because the row is
// there, and the report has to say it was dropped, without printing it.
func TestImportNeverRestoresATokenShapedPointerFromTheStore(t *testing.T) {
	const tokenID = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	ctx := context.Background()
	body := `{"type":"header","schema_version":2}` + "\n" +
		`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
		`{"type":"task","task":{"id":"t1","project_id":"p1","title":"a task","status":"blocked","priority":2,"blocked_by":"` + tokenID + `"}}` + "\n" +
		`{"type":"decision","decision":{"id":"d1","project_id":"p1","title":"a decision","decision":"d","rationale":"r","status":"superseded","superseded_by":"` + tokenID + `"}}` + "\n"
	for _, apply := range []bool{false, true} {
		t.Run("apply="+boolName(apply), func(t *testing.T) {
			db, store := newTestStoreWithDB(t)
			for _, q := range []string{
				`INSERT INTO projects (id, path, name) VALUES ('p1', '/src/p1', 'one')`,
				`INSERT INTO tasks (id, project_id, title, status, priority, created_at, updated_at)
				 VALUES ('` + tokenID + `', 'p1', 'legacy', 'pending', 2, datetime('now'), datetime('now'))`,
				`INSERT INTO decisions (id, project_id, title, decision, rationale, status, created_at, updated_at)
				 VALUES ('` + tokenID + `', 'p1', 'legacy', 'd', 'r', 'active', datetime('now'), datetime('now'))`,
			} {
				if _, err := db.ExecContext(ctx, q); err != nil {
					t.Fatalf("plant: %v", err)
				}
			}
			dropped := map[string]RecordResult{}
			report, err := Import(ctx, store, strings.NewReader(body), ImportOptions{Apply: apply}, func(r RecordResult) {
				if r.DroppedRef != "" {
					dropped[r.ID] = r
				}
			})
			if err != nil {
				t.Fatalf("Import: %v", err)
			}
			if report.Created[TypeTask] != 1 || report.Created[TypeDecision] != 1 {
				t.Errorf("created %v, want t1 and d1", report.Created)
			}
			for _, id := range []string{"t1", "d1"} {
				r, ok := dropped[id]
				if !ok {
					t.Errorf("%s: the pointer was not reported as dropped", id)
					continue
				}
				if r.DropReason != DropTokenShaped {
					t.Errorf("%s: reason = %v, want token-shaped", id, r.DropReason)
				}
				if strings.Contains(r.DroppedRef, "ghp_") || !strings.Contains(r.DroppedRef, "withheld") {
					t.Errorf("%s: the dropped pointer is not withheld", id)
				}
			}
			if !apply {
				return
			}
			var n int
			if err := db.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM tasks WHERE id = 't1' AND blocked_by IS NOT NULL) +
				(SELECT COUNT(*) FROM decisions WHERE id = 'd1' AND superseded_by IS NOT NULL)`).Scan(&n); err != nil {
				t.Fatalf("read pointers: %v", err)
			}
			if n != 0 {
				t.Errorf("%d token-shaped pointers were written", n)
			}
		})
	}
}
