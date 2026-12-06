package main

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"orchestra-node/internal/store"
)

func TestUserCommandTOTPReset(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenDB(filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	u, err := store.CreateUser(db, "alice", "correct horse battery", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnsureTOTPSecret(db, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.EnableTOTP(db, u.ID, 500); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tok, err := store.CreateSession(db, u.ID, "127.0.0.1", "CLI-test", now)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Unknown user fails cleanly.
	if err := userCommand([]string{"totp-reset", "-data", dir, "nobody"}, dir); err == nil {
		t.Fatal("expected error for unknown user")
	}

	// Reset clears TOTP state and active sessions.
	if err := userCommand([]string{"totp-reset", "-data", dir, "alice"}, dir); err != nil {
		t.Fatalf("userCommand totp-reset: %v", err)
	}

	db, err = store.OpenDB(filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	sec, enabled, err := store.TOTPSecret(db, u.ID)
	if err != nil || enabled || sec != "" {
		t.Fatalf("after totp-reset: sec=%q enabled=%v err=%v", sec, enabled, err)
	}
	if _, err := store.SessionUser(db, tok, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session should be revoked after CLI totp-reset, got %v", err)
	}
}
