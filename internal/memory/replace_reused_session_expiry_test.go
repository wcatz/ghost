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
