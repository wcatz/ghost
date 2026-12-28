package memory

import (
	"context"
	"testing"
)

func restatementKeptFixture(t *testing.T) (*Store, string, string, string, []CorpusRow) {
	t.Helper()
	s := testStore(t)
	ctx := context.Background()
	a, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "row a text", Source: "mcp", Importance: 0.5, Scope: map[string]string{"environment": "a"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "row b text", Source: "mcp", Importance: 0.5, Scope: map[string]string{"environment": "b"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "shared text kept", Source: "mcp", Importance: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	fed := corpusRows(t, s, a, b, c)
	return s, a, b, c, fed
}

func TestRestatementOfRefusalKeptRowIsNotInsertedAgain(t *testing.T) {
	t.Run("project keep", func(t *testing.T) {
		s, a, b, c, fed := restatementKeptFixture(t)
		ctx := context.Background()
		if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{
			{Category: "fact", Content: "shared text kept", Importance: 0.5, ReplacesIDs: []string{a, b}},
			{Category: "fact", Content: "shared text kept", Importance: 0.5, RestatesID: c},
		}, "", fed); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE project_id=? AND content=?`, testProject, "shared text kept").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("rows holding the shared text = %d, want 1", n)
		}
	})
	t.Run("global keep without promotion", func(t *testing.T) {
		s, a, b, c, fed := restatementKeptFixture(t)
		ctx := context.Background()
		if _, _, _, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, []Memory{
			{Category: "fact", Content: "shared text kept", Importance: 0.5, ReplacesIDs: []string{a, b}},
		}, []Memory{
			{Category: "fact", Content: "shared text kept", Importance: 0.5, RestatesID: c},
		}, "", false, fed, nil); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM memories WHERE project_id=? AND content=?`, testProject, "shared text kept").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("rows holding the shared text = %d, want 1", n)
		}
	})
}
