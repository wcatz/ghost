package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wcatz/ghost/internal/memory"
	"github.com/wcatz/ghost/internal/reflection"
)

// TestCredentialRemovalIsReportedOnlyAfterAReplace pins that the removal claim
// is a statement about a write that happened, not a prediction about one.
//
// The per-drop note used to say "any stored memory it carried forward is
// REMOVED from the project", unconditionally, before anything knew whether a
// replace would run. It would not whenever the project set the replace works
// from was empty — ApplyReflection skips ReplaceNonManual unless there is one,
// so a surviving global candidate under --promote-globals was enough — and the
// stored row survived while the log said it was deleted.
//
// A number is not available to print here and the note does not try: `dropped`
// counts proposals removed from the emitted set, and the count of rows the
// replace deleted is different in both directions — a fresh merge carried
// nothing, and a manual, builtin, pinned or resolved row is not in the replace's
// candidate set at all. So the note states the mechanism and where to look.
func TestCredentialRemovalIsReportedOnlyAfterAReplace(t *testing.T) {
	credential := "ghp_" + strings.Repeat("a1B2c3D4e5F6", 3) + "AbCd"

	t.Run("a surviving project proposal means the replace ran, so the note fires", func(t *testing.T) {
		f := &fakeReflectionApplier{resultReplaceRan: true}
		stderr := captureStderr(t, func() {
			res2, err := applyReflection(
				context.Background(), f, "p1",
				projectMemories("the relay listens on 2222", "the deploy token is "+credential),
				nil, "since", false, nil, nil)

			if err != nil {
				t.Fatalf("applyReflection: %v", err)
			}
			if !res2.Applied {
				t.Error("applied = false, want true — a project proposal survived, so a replace ran")
			}
		})
		if f.calls != 1 {
			t.Fatalf("ApplyReflection called %d times, want 1", f.calls)
		}
		if !strings.Contains(stderr, "project replace has just removed") {
			t.Errorf("the replace ran but the removal was not reported:\n%s", stderr)
		}
		// It must not assert a count of deleted rows: it cannot know one.
		if strings.Contains(stderr, "were REMOVED by the project replace") {
			t.Errorf("the note claims a count of deleted rows, which is not knowable here:\n%s", stderr)
		}
		if strings.Contains(stderr, credential) {
			t.Errorf("the report printed the credential:\n%s", stderr)
		}
	})

	t.Run("the drop emptying the set means no replace, so no removal is claimed", func(t *testing.T) {
		f := &fakeReflectionApplier{}
		stderr := captureStderr(t, func() {
			res, err := applyReflection(
				context.Background(), f, "p1",
				projectMemories("the deploy token is "+credential),
				nil, "since", false, nil, nil)

			if err != nil {
				t.Fatalf("applyReflection: %v", err)
			}
			if res.Applied {
				t.Error("applied = true, want false — the drop left nothing to write")
			}
		})
		if f.calls != 0 {
			t.Errorf("ApplyReflection called %d times, want 0 — the drop left nothing to write", f.calls)
		}
		if strings.Contains(stderr, "project replace has just removed") {
			t.Errorf("a removal was claimed with no replace to have done it — the stored row survives and the report must not say otherwise:\n%s", stderr)
		}
		if !strings.Contains(stderr, "not applied") {
			t.Errorf("the drop was not reported at all:\n%s", stderr)
		}
		if strings.Contains(stderr, credential) {
			t.Errorf("the report printed the credential:\n%s", stderr)
		}
	})

	t.Run("a surviving global with an empty project set means no replace either", func(t *testing.T) {
		// The shape that made a `dropped > 0` gate insufficient: the project set
		// the replace works from is empty, so ReplaceNonManual never runs, while
		// a global candidate is still promoted and written to _global.
		f := &fakeReflectionApplier{resultPromoted: 1}
		stderr := captureStderr(t, func() {
			if _, err := applyReflection(
				context.Background(), f, "p1",
				projectMemories("the deploy token is "+credential),
				globals("tabs, not spaces, in every repository we touch"),
				"since", true, nil, nil); err != nil {
				t.Fatalf("applyReflection: %v", err)
			}
		})
		if strings.Contains(stderr, "project replace has just removed") {
			t.Errorf("a project-removal was claimed although no project replace ran — the credential's stored row survives:\n%s", stderr)
		}
	})

	t.Run("a failed apply claims no removal", func(t *testing.T) {
		f := &fakeReflectionApplier{err: context.DeadlineExceeded}
		stderr := captureStderr(t, func() {
			res, err := applyReflection(
				context.Background(), f, "p1",
				projectMemories("the relay listens on 2222", "the deploy token is "+credential),
				nil, "since", false, nil, nil)

			if err == nil {
				t.Fatal("applyReflection: want the store's error")
			}
			if res.Applied {
				t.Error("applied = true, want false — the apply failed")
			}
		})
		if strings.Contains(stderr, "project replace has just removed") {
			t.Errorf("a removal was claimed although the apply failed, so nothing was replaced:\n%s", stderr)
		}
	})
}

func TestDroppedMergeProposalKeepsCleanSources(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	var ids []string
	for _, c := range []string{"alpha fact", "beta fact", "gamma fact"} {
		id, err := store.Create(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	cred := reflectCredential()
	c := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
		{Category: "fact", Content: c.Content, Importance: c.Importance, Tags: c.Tags, RestatesID: ids[2]},
	}

	stderr := captureStderr(t, func() {
		_, err = applyReflection(ctx, store, "p1", projectMems, nil, "", false, nil, fed)
		if err != nil {
			t.Fatalf("applyReflection: %v", err)
		}
	})

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	if !contents["alpha fact"] {
		t.Errorf("alpha fact was deleted; contents=%v", contents)
	}
	if !contents["beta fact"] {
		t.Errorf("beta fact was deleted; contents=%v", contents)
	}
	if !contents["gamma fact"] {
		t.Errorf("gamma fact missing; contents=%v", contents)
	}
	if strings.Contains(stderr, "project replace has just removed") {
		t.Errorf("every claimed source survived, so no removal should be reported:\n%s", stderr)
	}
}

func TestDroppedMergeProposalWarnsWhenTokenShapedSourceNotRecovered(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "the deploy token is " + cred, "gamma fact"} {
		id, err := store.CreateFromCorpus(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	c := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
		{Category: "fact", Content: c.Content, Importance: c.Importance, Tags: c.Tags, RestatesID: ids[2]},
	}

	stderr := captureStderr(t, func() {
		_, err = applyReflection(ctx, store, "p1", projectMems, nil, "", false, nil, fed)
		if err != nil {
			t.Fatalf("applyReflection: %v", err)
		}
	})

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	if !contents["alpha fact"] {
		t.Errorf("clean source alpha fact was deleted; contents=%v", contents)
	}
	if contents["the deploy token is "+cred] {
		t.Errorf("token-shaped source row should not survive as recovered content; contents=%v", contents)
	}
	if !strings.Contains(stderr, "project replace has just removed") {
		t.Errorf("expected removal note when a dropped claim source was not recovered; stderr:\n%s", stderr)
	}
}

func TestDroppedProjectMergeDoesNotForceReplaceInGlobalOnlyApply(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "the deploy token is " + cred, "use tabs", "unreferenced fact"} {
		id, err := store.CreateFromCorpus(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	g := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
	}
	globalMems := []reflection.ReflectMemory{
		{Category: "preference", Content: g.Content, Importance: g.Importance, Tags: g.Tags, RestatesID: ids[2], Scope: "global"},
	}

	stderr := captureStderr(t, func() {
		_, err = applyReflection(ctx, store, "p1", projectMems, globalMems, "", true, nil, fed)
		if err != nil {
			t.Fatalf("applyReflection: %v", err)
		}
	})

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	for _, want := range []string{"alpha fact", "the deploy token is " + cred, "use tabs", "unreferenced fact"} {
		if !contents[want] {
			t.Errorf("project row %q was deleted during global-only apply; contents=%v", want, contents)
		}
	}
	if strings.Contains(stderr, "project replace has just removed") {
		t.Errorf("no project replace ran, but removal note was printed:\n%s", stderr)
	}
}

func TestDroppedGlobalProposalKeepsCleanSources(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "beta fact", "gamma fact"} {
		id, err := store.CreateFromCorpus(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	c := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: c.Content, Importance: c.Importance, Tags: c.Tags, RestatesID: ids[2]},
	}
	globalMems := []reflection.ReflectMemory{
		{Category: "preference", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, Scope: "global", SourceIDs: []string{ids[0], ids[1]}},
	}

	_, err = applyReflection(ctx, store, "p1", projectMems, globalMems, "", false, nil, fed)
	if err != nil {
		t.Fatalf("applyReflection: %v", err)
	}

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	if !contents["alpha fact"] {
		t.Errorf("alpha fact was deleted; contents=%v", contents)
	}
	if !contents["beta fact"] {
		t.Errorf("beta fact was deleted; contents=%v", contents)
	}
	if !contents["gamma fact"] {
		t.Errorf("gamma fact missing; contents=%v", contents)
	}
}

func TestDroppedProjectMergeRecoveryDoesNotForceReplaceWhenGlobalsDropped(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "beta fact", "global candidate", "unreferenced fact"} {
		id, err := store.CreateFromCorpus(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	// Make the global source concurrent so the store drops the global proposal.
	if _, err := db.Exec(`UPDATE memories SET updated_at = datetime('now', '+1 hour'), content = 'global candidate changed' WHERE id = ?`, ids[2]); err != nil {
		t.Fatalf("update global row: %v", err)
	}

	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
	}
	g := byID[ids[2]]
	globalMems := []reflection.ReflectMemory{
		{Category: "preference", Content: g.Content, Importance: g.Importance, Tags: g.Tags, RestatesID: ids[2], Scope: "global"},
	}

	stderr := captureStderr(t, func() {
		_, err = applyReflection(ctx, store, "p1", projectMems, globalMems, fed[2].UpdatedAt, false, nil, fed)
		if err != nil {
			t.Fatalf("applyReflection: %v", err)
		}
	})

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	for _, want := range []string{"alpha fact", "beta fact", "global candidate changed", "unreferenced fact"} {
		if !contents[want] {
			t.Errorf("project row %q was deleted; contents=%v", want, contents)
		}
	}
	if strings.Contains(stderr, "project replace has just removed") {
		t.Errorf("no replace should have run when folded globals were all dropped:\n%s", stderr)
	}
}

func TestDroppedProjectMergeWithFoldedGlobalKeepsCleanSources(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "beta fact", "gamma fact"} {
		id, err := store.CreateFromCorpus(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	g := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
	}
	globalMems := []reflection.ReflectMemory{
		{Category: "preference", Content: g.Content, Importance: g.Importance, Tags: g.Tags, RestatesID: ids[2], Scope: "global"},
	}

	if _, err := applyReflection(ctx, store, "p1", projectMems, globalMems, "", false, nil, fed); err != nil {
		t.Fatalf("applyReflection: %v", err)
	}

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	for _, want := range []string{"alpha fact", "beta fact", "gamma fact"} {
		if !contents[want] {
			t.Errorf("project row %q was deleted by the folded cross-project replace; contents=%v", want, contents)
		}
	}
}

func TestDroppedProjectMergeWhileReflectingGlobalKeepsCleanSources(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, memory.GlobalProjectID, "/tmp/global", "global"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "beta fact", "gamma fact"} {
		id, err := store.CreateFromCorpus(ctx, memory.GlobalProjectID, memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	g := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
	}
	globalMems := []reflection.ReflectMemory{
		{Category: "preference", Content: g.Content, Importance: g.Importance, Tags: g.Tags, RestatesID: ids[2], Scope: "global"},
	}

	if _, err := applyReflection(ctx, store, memory.GlobalProjectID, projectMems, globalMems, "", true, nil, fed); err != nil {
		t.Fatalf("applyReflection: %v", err)
	}

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	for _, want := range []string{"alpha fact", "beta fact", "gamma fact"} {
		if !contents[want] {
			t.Errorf("_global row %q was deleted by the folded replace; contents=%v", want, contents)
		}
	}
}

func TestDroppedSourceEditedDuringPassIsNotARefusedProposal(t *testing.T) {
	db, err := memory.OpenDB(filepath.Join(t.TempDir(), "reflect.sqlite"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = db.Close() }()
	store := memory.NewStore(db, nil)
	ctx := context.Background()
	if err := store.EnsureProject(ctx, "p1", "/tmp/p1", "p1"); err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}

	cred := reflectCredential()
	var ids []string
	for _, c := range []string{"alpha fact", "beta fact", "gamma fact"} {
		id, err := store.CreateFromCorpus(ctx, "p1", memory.Memory{
			Category: "fact", Content: c, Source: "mcp", Importance: 0.5, Tags: []string{},
		})
		if err != nil {
			t.Fatalf("Create %q: %v", c, err)
		}
		ids = append(ids, id)
	}
	rows, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	byID := make(map[string]memory.Memory, len(rows))
	fed := make([]memory.CorpusRow, 0, len(rows))
	for _, m := range rows {
		byID[m.ID] = m
		fed = append(fed, memory.CorpusRow{
			ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt,
			Category: m.Category, Importance: m.Importance, Tags: m.Tags,
		})
	}

	// The edit lands while the harness is answering the pass.
	edited := "alpha fact edited during pass"
	if err := store.UpdateMemory(ctx, "p1", ids[0], &edited, nil, nil, nil); err != nil {
		t.Fatalf("UpdateMemory: %v", err)
	}

	g := byID[ids[2]]
	projectMems := []reflection.ReflectMemory{
		{Category: "fact", Content: "merged " + cred, Importance: 0.5, Tags: []string{}, SourceIDs: []string{ids[0], ids[1]}},
		{Category: "fact", Content: g.Content, Importance: g.Importance, Tags: g.Tags, RestatesID: ids[2]},
	}

	res, err := applyReflection(ctx, store, "p1", projectMems, nil, "", false, nil, fed)
	if err != nil {
		t.Fatalf("applyReflection: %v", err)
	}
	if res.ProjectDropped.Total() != 0 {
		t.Errorf("dropped = %+v, want no refused proposal for the edited source", res.ProjectDropped)
	}

	got, err := store.GetByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("GetByIDs: %v", err)
	}
	contents := make(map[string]bool, len(got))
	for _, m := range got {
		contents[m.Content] = true
	}
	for _, want := range []string{edited, "beta fact", "gamma fact"} {
		if !contents[want] {
			t.Errorf("row %q was not kept; contents=%v", want, contents)
		}
	}
}
