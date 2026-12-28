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
