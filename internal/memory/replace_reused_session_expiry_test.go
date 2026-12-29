package memory

import (
	"context"
	"testing"
	"time"
)

func TestReplaceNonManualRefreshesSessionExpiryForReusedRow(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	aID, err := s.Create(ctx, testProject, Memory{
		Category: "gotcha", Content: "same content", Source: "reflection",
		Importance: 0.5, Retention: RetentionSession,
	})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	bID, err := s.Create(ctx, testProject, Memory{
		Category: "gotcha", Content: "other content", Source: "reflection",
		Importance: 0.5, Retention: RetentionSession,
	})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}

	const stale = "2000-01-01 00:00:00"
	for _, id := range []string{aID, bID} {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE memories SET created_at = ?, updated_at = ?, expires_at = ? WHERE id = ?`,
			stale, stale, stale, id); err != nil {
			t.Fatalf("backdate %s: %v", id, err)
		}
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "fact", Content: "same content", Importance: 0.5,
		ReplacesIDs: []string{aID, bID},
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	got := getOne(t, s, aID)
	if got.CreatedAt == stale {
		t.Fatalf("created_at was not refreshed: %q", got.CreatedAt)
	}
	if got.ExpiresAt == nil {
		t.Fatal("expires_at is nil, want refreshed session expiry")
	}
	if *got.ExpiresAt == stale {
		t.Fatalf("expires_at = %q, want refreshed session expiry", *got.ExpiresAt)
	}
	expires, err := time.Parse("2006-01-02 15:04:05", *got.ExpiresAt)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", *got.ExpiresAt, err)
	}
	if expires.Before(time.Now().UTC().Add(23 * time.Hour)) {
		t.Fatalf("expires_at = %q, want a fresh session expiry", *got.ExpiresAt)
	}
}

func TestReplaceNonManualVerbatimReuseRaisesRetentionRecordsHistory(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	aID, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "same content", Importance: 0.5, Source: "reflection", Retention: RetentionSession})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	bID, err := s.Create(ctx, testProject, Memory{Category: "fact", Content: "other content", Importance: 0.5, Source: "reflection", Retention: RetentionProject})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}
	setUpdatedAt(t, s, aID, "2020-01-01 00:00:00")

	before := getOne(t, s, aID)
	if before.Retention != RetentionSession {
		t.Fatalf("before retention = %q, want session", before.Retention)
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "fact", Content: "same content", Importance: 0.5, Tags: []string{},
		RestatesID: aID, ReplacesIDs: []string{bID},
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	after := getOne(t, s, aID)
	if after.Retention != RetentionProject {
		t.Fatalf("retention = %q, want %q", after.Retention, RetentionProject)
	}
	if after.ExpiresAt != nil {
		t.Fatalf("expires_at = %q, want nil", *after.ExpiresAt)
	}
	if after.UpdatedAt == before.UpdatedAt {
		t.Fatalf("updated_at stayed %q: a retention raise is a write", after.UpdatedAt)
	}
	hist, err := s.MemoryHistory(ctx, aID, 20)
	if err != nil {
		t.Fatalf("MemoryHistory: %v", err)
	}
	foundReflect := false
	for _, h := range hist {
		if h.Phase == phaseReflect {
			foundReflect = true
			break
		}
	}
	if !foundReflect {
		phases := make([]string, 0, len(hist))
		for _, h := range hist {
			phases = append(phases, h.Phase)
		}
		t.Fatalf("history phases = %v, want a reflect entry", phases)
	}
}

func TestReplaceNonManualRefreshesSessionExpiryOnRetagReuse(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	id, err := s.Create(ctx, testProject, Memory{
		Category: "gotcha", Content: "same content", Source: "reflection",
		Importance: 0.5, Retention: RetentionSession, Tags: []string{"old"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	const stale = "2000-01-01 00:00:00"
	if _, err := s.db.ExecContext(ctx,
		`UPDATE memories SET created_at = ?, updated_at = ?, expires_at = ? WHERE id = ?`,
		stale, stale, stale, id); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "gotcha", Content: "same content", Importance: 0.9,
		Tags: []string{"new"}, RestatesID: id,
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	got := getOne(t, s, id)
	if got.CreatedAt != stale {
		t.Fatalf("created_at = %q, want preserved %q", got.CreatedAt, stale)
	}
	if got.UpdatedAt == stale {
		t.Fatal("updated_at was not refreshed")
	}
	if got.Importance != 0.9 || len(got.Tags) != 1 || got.Tags[0] != "new" {
		t.Fatalf("importance=%v tags=%v, want updated", got.Importance, got.Tags)
	}
	if got.ExpiresAt == nil {
		t.Fatal("expires_at is nil, want refreshed session expiry")
	}
	if *got.ExpiresAt == stale {
		t.Fatalf("expires_at = %q, want refreshed session expiry", *got.ExpiresAt)
	}
	expires, err := time.Parse("2006-01-02 15:04:05", *got.ExpiresAt)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", *got.ExpiresAt, err)
	}
	if expires.Before(time.Now().UTC().Add(23 * time.Hour)) {
		t.Fatalf("expires_at = %q, want a fresh session expiry", *got.ExpiresAt)
	}
}

func TestReplaceNonManualVerbatimReuseAbsorbingConsumedRefreshesSessionExpiry(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()

	aID, err := s.Create(ctx, testProject, Memory{
		Category: "gotcha", Content: "same content", Source: "reflection",
		Importance: 0.5, Retention: RetentionSession,
	})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	bID, err := s.Create(ctx, testProject, Memory{
		Category: "gotcha", Content: "absorbed content", Source: "reflection",
		Importance: 0.5, Retention: RetentionSession,
	})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}

	const stale = "2000-01-01 00:00:00"
	for _, id := range []string{aID, bID} {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE memories SET created_at = ?, updated_at = ?, expires_at = ? WHERE id = ?`,
			stale, stale, stale, id); err != nil {
			t.Fatalf("backdate %s: %v", id, err)
		}
	}

	if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
		Category: "gotcha", Content: "same content", Importance: 0.5, Tags: []string{},
		RestatesID: aID, ReplacesIDs: []string{bID},
	}}, "", nil); err != nil {
		t.Fatalf("ReplaceNonManual: %v", err)
	}

	got := getOne(t, s, aID)
	if got.CreatedAt != stale {
		t.Fatalf("created_at = %q, want preserved %q", got.CreatedAt, stale)
	}
	if got.UpdatedAt == stale {
		t.Fatal("updated_at was not refreshed")
	}
	if got.ExpiresAt == nil {
		t.Fatal("expires_at is nil, want refreshed session expiry")
	}
	if *got.ExpiresAt == stale {
		t.Fatalf("expires_at = %q, want refreshed session expiry", *got.ExpiresAt)
	}
	expires, err := time.Parse("2006-01-02 15:04:05", *got.ExpiresAt)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", *got.ExpiresAt, err)
	}
	if expires.Before(time.Now().UTC().Add(23 * time.Hour)) {
		t.Fatalf("expires_at = %q, want a fresh session expiry", *got.ExpiresAt)
	}
	hist, err := s.MemoryHistory(ctx, aID, 20)
	if err != nil {
		t.Fatalf("MemoryHistory: %v", err)
	}
	foundReflect := false
	for _, h := range hist {
		if h.Phase == phaseReflect {
			foundReflect = true
			break
		}
	}
	if !foundReflect {
		t.Fatal("expected reflect history entry when verbatim reuse absorbs consumed source and refreshes expiry")
	}
}

func TestReplaceNonManualVerbatimNoOpDoesNotRefreshSessionExpiry(t *testing.T) {
	// A verbatim restatement that names a source row but absorbs nothing must not
	// refresh expires_at (a standalone verbatim no-op keeps its expiry).
	for _, tc := range []struct {
		name   string
		source Memory
		pin    bool
	}{
		{
			name: "manual source",
			source: Memory{
				Category: "fact", Content: "named source", Source: "manual",
				Importance: 0.5, Retention: RetentionSession,
			},
		},
		{
			name: "pinned source",
			source: Memory{
				Category: "fact", Content: "named source", Source: "reflection",
				Importance: 0.5, Retention: RetentionSession,
			},
			pin: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			ctx := context.Background()

			id, err := s.Create(ctx, testProject, Memory{
				Category: "fact", Content: "same content", Source: "reflection",
				Importance: 0.5, Retention: RetentionSession, Tags: []string{},
			})
			if err != nil {
				t.Fatalf("create restated: %v", err)
			}
			sourceID, err := s.Create(ctx, testProject, tc.source)
			if err != nil {
				t.Fatalf("create source: %v", err)
			}
			if tc.pin {
				if err := s.TogglePin(ctx, sourceID, true); err != nil {
					t.Fatalf("pin source: %v", err)
				}
			}

			const stale = "2000-01-01 00:00:00"
			for _, rowID := range []string{id, sourceID} {
				if _, err := s.db.ExecContext(ctx,
					`UPDATE memories SET created_at = ?, updated_at = ?, expires_at = ? WHERE id = ?`,
					stale, stale, stale, rowID); err != nil {
					t.Fatalf("backdate %s: %v", rowID, err)
				}
			}

			if _, _, _, _, err := s.ReplaceNonManual(ctx, testProject, []Memory{{
				Category: "fact", Content: "same content", Importance: 0.5, Tags: []string{},
				RestatesID: id, ReplacesIDs: []string{sourceID},
			}}, "", nil); err != nil {
				t.Fatalf("ReplaceNonManual: %v", err)
			}

			got := getOne(t, s, id)
			if got.ExpiresAt == nil {
				t.Fatal("expires_at is nil, want stale expiry preserved")
			}
			if *got.ExpiresAt != stale {
				t.Fatalf("expires_at = %q, want unchanged %q", *got.ExpiresAt, stale)
			}
			if got.UpdatedAt != stale {
				t.Fatalf("updated_at = %q, want unchanged %q", got.UpdatedAt, stale)
			}
		})
	}
}
