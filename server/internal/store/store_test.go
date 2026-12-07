package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreMigrationsAndSessionCRUD(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ariazero", "ariazero.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Re-open to verify migration idempotency
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	st, err = Open(dbPath)
	if err != nil {
		t.Fatalf("re-open store: %v", err)
	}

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	sess := Session{
		TokenHash: "hash-123",
		Username:  "admin",
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}

	got, err := st.GetSession(ctx, "hash-123")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Username != "admin" || !got.ExpiresAt.Equal(sess.ExpiresAt) {
		t.Fatalf("unexpected session: %+v", got)
	}

	nextExp := now.Add(2 * time.Hour)
	if err := st.UpdateSessionExpiry(ctx, "hash-123", nextExp); err != nil {
		t.Fatalf("update expiry: %v", err)
	}
	got, err = st.GetSession(ctx, "hash-123")
	if err != nil || !got.ExpiresAt.Equal(nextExp) {
		t.Fatalf("expected updated expiry %v, got %v (err=%v)", nextExp, got.ExpiresAt, err)
	}

	if err := st.DeleteExpiredSessions(ctx, now.Add(30*time.Minute)); err != nil {
		t.Fatalf("delete expired: %v", err)
	}
	if _, err := st.GetSession(ctx, "hash-123"); err != nil {
		t.Fatalf("session should still exist: %v", err)
	}

	if err := st.DeleteExpiredSessions(ctx, nextExp); err != nil {
		t.Fatalf("delete expired at boundary: %v", err)
	}
	if _, err := st.GetSession(ctx, "hash-123"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}

	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("re-create session: %v", err)
	}
	if err := st.DeleteSession(ctx, "hash-123"); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if _, err := st.GetSession(ctx, "hash-123"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound after delete, got %v", err)
	}
}
