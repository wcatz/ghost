package memory

import (
	"context"
	"testing"
)

func TestReturnedRestatementBesideLiveScopeKeptRowCarriesNothing(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	const text = "shared text kept"
	restated, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: text, Source: "mcp", Importance: 0.5, Scope: map[string]string{"environment": "staging"}})
	if err != nil {
		t.Fatal(err)
	}
	padEvidence(t, s, restated, 2)
	other, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: text, Source: "mcp", Importance: 0.5, Scope: map[string]string{"environment": "production"}})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "another source", Source: "mcp", Importance: 0.5, Scope: map[string]string{"environment": "staging"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatal(err)
	}
	merge := Memory{Category: "fact", Content: text, Importance: 0.5, ReplacesIDs: []string{other, source}}
	returned := Memory{Category: "fact", Content: text, Importance: 0.5, Source: "reflection", RestatesID: restated, Scope: map[string]string{"environment": "staging"}}
	_, promoted, kept, _, _, _, _, _, err := s.ApplyReflection(ctx, testProject, []Memory{merge}, []Memory{returned}, "", true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if promoted != 0 || len(kept) != 1 {
		t.Fatalf("promoted=%d kept=%d want 0/1", promoted, len(kept))
	}
	if !rowExists(t, s, restated) {
		t.Fatal("live restated row was deleted")
	}
	var newID string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM memories WHERE project_id=? AND content=? AND id NOT IN (?,?)`, testProject, text, restated, other).Scan(&newID); err != nil {
		t.Fatal(err)
	}
	if counts := carriedCounts(t, s, newID); counts[restated] != 0 {
		t.Errorf("returned row %s carried evidence %v from live row %s, want none", newID, counts, restated)
	}
	if own := ownEvidence(t, s, restated); own != 2 {
		t.Errorf("live row own evidence = %d, want 2 unchanged", own)
	}
	if hist := successorsOf(t, s, restated); len(hist) != 0 {
		t.Errorf("live row delete history = %v, want none", hist)
	}
}
