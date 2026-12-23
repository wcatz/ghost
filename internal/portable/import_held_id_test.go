package portable

import (
	"context"
	"strings"
	"testing"
)

// TestImportSkipsAHeldTokenShapedID: a store an older build wrote can hold
// records under token-shaped ids. Re-running the import of its artifact writes
// nothing for them, so each is a skip and not a rejection, while a new record
// pointing at one still travels without the pointer.
func TestImportSkipsAHeldTokenShapedID(t *testing.T) {
	const tokenID = "ghp_0123456789abcdefghijklmnopqrstuvwxyzAB"
	const otherID = "ghp_BA9876543210zyxwvutsrqponmlkjihgfedcba"
	ctx := context.Background()
	body := `{"type":"header","schema_version":2}` + "\n" +
		`{"type":"project","project":{"id":"p1","path":"/src/p1","name":"one"}}` + "\n" +
		`{"type":"memory","memory":{"id":"` + tokenID + `","project_id":"p1","category":"fact","content":"held","source":"mcp"}}` + "\n" +
		`{"type":"memory","memory":{"id":"` + otherID + `","project_id":"p1","category":"fact","content":"held too","source":"mcp"}}` + "\n" +
		`{"type":"link","link":{"source_id":"` + tokenID + `","target_id":"` + otherID + `","relation":"supersedes","source":"manual","strength":1}}` + "\n" +
		`{"type":"task","task":{"id":"` + tokenID + `","project_id":"p1","title":"held","status":"pending","priority":2}}` + "\n" +
		`{"type":"task","task":{"id":"t-new","project_id":"p1","title":"waiting","status":"blocked","priority":2,"blocked_by":"` + tokenID + `"}}` + "\n" +
		`{"type":"decision","decision":{"id":"` + tokenID + `","project_id":"p1","title":"held","decision":"d","rationale":"r","status":"active"}}` + "\n" +
		`{"type":"decision","decision":{"id":"d-new","project_id":"p1","title":"old","decision":"d","rationale":"r","status":"superseded","superseded_by":"` + tokenID + `"}}` + "\n"
	for _, apply := range []bool{false, true} {
		t.Run("apply="+boolName(apply), func(t *testing.T) {
			db, store := newTestStoreWithDB(t)
			for _, q := range []string{
				`INSERT INTO projects (id, path, name) VALUES ('p1', '/src/p1', 'one')`,
				`INSERT INTO memories (id, project_id, category, content, source, tags, created_at, updated_at)
				 VALUES ('` + tokenID + `', 'p1', 'fact', 'held', 'mcp', '[]', datetime('now'), datetime('now')),
				        ('` + otherID + `', 'p1', 'fact', 'held too', 'mcp', '[]', datetime('now'), datetime('now'))`,
				`INSERT INTO memory_links (source_id, target_id, relation, strength, source, created_at)
				 VALUES ('` + tokenID + `', '` + otherID + `', 'supersedes', 1, 'manual', datetime('now'))`,
				`INSERT INTO tasks (id, project_id, title, status, priority, created_at, updated_at)
				 VALUES ('` + tokenID + `', 'p1', 'held', 'pending', 2, datetime('now'), datetime('now'))`,
				`INSERT INTO decisions (id, project_id, title, decision, rationale, status, created_at, updated_at)
				 VALUES ('` + tokenID + `', 'p1', 'held', 'd', 'r', 'active', datetime('now'), datetime('now'))`,
			} {
				if _, err := db.ExecContext(ctx, q); err != nil {
					t.Fatalf("plant: %v", err)
				}
			}
			var seen []RecordResult
			report, err := Import(ctx, store, strings.NewReader(body), ImportOptions{Apply: apply}, func(r RecordResult) {
				seen = append(seen, r)
			})
			if err != nil {
				t.Fatalf("Import: %v", err)
			}
			if report.Rejected != 0 {
				t.Errorf("rejected %d records, want none: %v", report.Rejected, report.Errors)
			}
			for kind, want := range map[string]int{TypeMemory: 2, TypeLink: 1, TypeTask: 1, TypeDecision: 1} {
				if report.Skipped[kind] != want {
					t.Errorf("skipped %d %s records, want %d", report.Skipped[kind], kind, want)
				}
			}
			dropped := 0
			for _, r := range seen {
				if strings.Contains(r.Detail, "ghp_") || strings.Contains(r.DroppedRef, "ghp_") {
					t.Errorf("line %d: the result prints a token-shaped value", r.Line)
				}
				if r.DroppedRef != "" {
					dropped++
					if r.DropReason != DropTokenShaped {
						t.Errorf("line %d: reason = %v, want token-shaped", r.Line, r.DropReason)
					}
				}
			}
			if dropped != 2 {
				t.Errorf("%d pointers reported dropped, want 2", dropped)
			}
			if !apply {
				return
			}
			var n int
			if err := db.QueryRowContext(ctx, `SELECT
				(SELECT COUNT(*) FROM tasks WHERE id = 't-new' AND blocked_by IS NULL) +
				(SELECT COUNT(*) FROM decisions WHERE id = 'd-new' AND superseded_by IS NULL)`).Scan(&n); err != nil {
				t.Fatalf("read pointers: %v", err)
			}
			if n != 2 {
				t.Errorf("%d of the two new records landed without a pointer, want 2", n)
			}
		})
	}
}
