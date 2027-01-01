package memory

import (
	"context"
	"testing"
)

func TestApplyReflection_GlobalEnsureFailDropsInheritedScope(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	src, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "prod only fact", Source: "mcp", Importance: 0.5,
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_project BEFORE INSERT ON projects
		WHEN NEW.id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global project failure'); END
	`); err != nil {
		t.Fatal(err)
	}

	_, _, _, _, _, _, _, _, err = s.ApplyReflection(ctx, testProject,
		nil,
		[]Memory{{Category: "fact", Content: "prod only fact rewritten", Source: "reflection", Importance: 0.6, ReplacesIDs: []string{src}}},
		"", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}

	rows, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range rows {
		if m.Content == "prod only fact rewritten" {
			if m.Scope == nil || m.Scope["environment"] != "production" {
				t.Fatalf("scope lost: got %v want environment=production", m.Scope)
			}
			return
		}
	}
	t.Fatal("rewritten memory not found")
}

func TestApplyReflection_GlobalPromotionFailDropsReplacementSemantics(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	src, err := s.Create(ctx, testProject, Memory{
		Category: "fact", Content: "prod only fact", Source: "mcp", Importance: 0.5,
		Scope: map[string]string{"environment": "production"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_global_insert BEFORE INSERT ON memories
		WHEN NEW.project_id = '_global'
		BEGIN SELECT RAISE(ABORT, 'injected global promotion failure'); END
	`); err != nil {
		t.Fatal(err)
	}

	_, _, _, _, _, _, _, _, err = s.ApplyReflection(ctx, testProject,
		nil,
		[]Memory{{Category: "fact", Content: "prod only fact rewritten", Source: "reflection", Importance: 0.6, ReplacesIDs: []string{src}}},
		"", true, nil, nil)
	if err != nil {
		t.Fatalf("ApplyReflection: %v", err)
	}

	rows, err := s.GetAll(ctx, testProject, -1)
	if err != nil {
		t.Fatal(err)
	}
	foundSrc, foundNew := false, false
	for _, m := range rows {
		if m.ID == src {
			foundSrc = true
		}
		if m.Content == "prod only fact rewritten" {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatal("rewritten memory not found")
	}
	if foundSrc {
		t.Fatal("source row still present; expected replacement/absorption")
	}
}
