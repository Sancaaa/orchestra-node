package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const testPass = "correct horse battery"

func openTestDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := OpenDB(filepath.Join(dir, DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, dir
}

func TestUsersAndLastAdminGuard(t *testing.T) {
	db, _ := openTestDB(t)

	admin, err := CreateUser(db, "Alice", testPass, RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if admin.Username != "alice" || admin.Role != RoleAdmin || admin.Disabled {
		t.Fatalf("unexpected user: %+v", admin)
	}

	// Duplicate, invalid role, short/long password rejected.
	if _, err := CreateUser(db, "alice", testPass, RoleViewer); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("duplicate: got %v, want ErrUsernameTaken", err)
	}
	if _, err := CreateUser(db, "bob", testPass, "superuser"); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("bad role: got %v, want ErrInvalidRole", err)
	}
	if _, err := CreateUser(db, "bob", "short", RoleViewer); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("short pass: got %v, want ErrInvalidPassword", err)
	}
	if _, err := CreateUser(db, "bob", strings.Repeat("a", MaxPasswordLen+1), RoleViewer); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("long pass: got %v, want ErrInvalidPassword", err)
	}

	// Last enabled admin cannot be demoted or disabled.
	if err := SetRole(db, admin.ID, RoleOperator); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin: got %v, want ErrLastAdmin", err)
	}
	if err := SetDisabled(db, admin.ID, true); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("disable last admin: got %v, want ErrLastAdmin", err)
	}

	// Adding a second admin allows demoting/disabling the first.
	admin2, err := CreateUser(db, "bob", testPass, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetRole(db, admin.ID, RoleOperator); err != nil {
		t.Fatalf("demote with second admin: %v", err)
	}
	if err := SetDisabled(db, admin.ID, true); err != nil {
		t.Fatalf("disable operator: %v", err)
	}
	if err := SetDisabled(db, admin2.ID, true); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("disable remaining admin: got %v, want ErrLastAdmin", err)
	}
}

func TestSessionsAndRevocation(t *testing.T) {
	db, _ := openTestDB(t)
	u, err := CreateUser(db, "alice", testPass, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	tok1, err := CreateSession(db, u.ID, "198.51.100.1", "Firefox", now)
	if err != nil {
		t.Fatal(err)
	}
	tok2, err := CreateSession(db, u.ID, "198.51.100.2", "Chrome", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	tok3, err := CreateSession(db, u.ID, "198.51.100.3", "Safari", now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	// Valid before 7 days, expired at 7 days.
	if got, err := SessionUser(db, tok1, now.Add(SessionLifetime-time.Minute)); err != nil || got.Username != "alice" {
		t.Fatalf("SessionUser valid: %+v %v", got, err)
	}
	if _, err := SessionUser(db, tok1, now.Add(SessionLifetime)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SessionUser expired: got %v, want ErrNotFound", err)
	}

	// Revoke one individual session by RowID.
	list, err := ListSessions(db, u.ID, now.Add(3*time.Minute))
	if err != nil || len(list) != 3 {
		t.Fatalf("ListSessions: len=%d err=%v", len(list), err)
	}
	var tok2RowID int64
	for _, s := range list {
		if s.TokenHash == TokenID(tok2) {
			tok2RowID = s.RowID
		}
	}
	if ok, err := DeleteSessionByRowID(db, u.ID, tok2RowID); err != nil || !ok {
		t.Fatalf("DeleteSessionByRowID: ok=%v err=%v", ok, err)
	}
	if _, err := SessionUser(db, tok2, now.Add(3*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tok2 should be gone: %v", err)
	}

	// Revoke other sessions keeps tok1 and drops tok3.
	ended, err := DeleteOtherSessions(db, u.ID, tok1)
	if err != nil || ended != 1 {
		t.Fatalf("DeleteOtherSessions: ended=%d err=%v", ended, err)
	}
	if _, err := SessionUser(db, tok1, now.Add(3*time.Minute)); err != nil {
		t.Fatalf("tok1 should remain valid: %v", err)
	}
	if _, err := SessionUser(db, tok3, now.Add(3*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("tok3 should be gone: %v", err)
	}
}

func TestImportLegacyAuthJSON(t *testing.T) {
	db, dir := openTestDB(t)
	hash, err := bcrypt.GenerateFromPassword([]byte(testPass), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{
		"users": []map[string]any{
			{"username": "admin", "hash": string(hash), "disabled": false, "created_at": 1700000000},
			{"username": "old", "hash": string(hash), "disabled": true, "created_at": 1700000001},
		},
	}
	raw, _ := json.Marshal(legacy)
	legacyPath := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(legacyPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	n, err := ImportLegacyAuthJSON(db, dir)
	if err != nil || n != 2 {
		t.Fatalf("ImportLegacyAuthJSON: n=%d err=%v", n, err)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatal("auth.json was not renamed after import")
	}
	if _, err := os.Stat(legacyPath + ".imported"); err != nil {
		t.Fatalf("auth.json.imported missing: %v", err)
	}

	u, storedHash, err := FindForLogin(db, "admin")
	if err != nil || u.Role != RoleAdmin || u.Disabled || storedHash != string(hash) {
		t.Fatalf("imported admin unexpected: %+v err=%v", u, err)
	}
	u2, _, err := FindForLogin(db, "old")
	if err != nil || !u2.Disabled || u2.Role != RoleAdmin {
		t.Fatalf("imported disabled user unexpected: %+v err=%v", u2, err)
	}
}

func TestAuditSearchAndPagination(t *testing.T) {
	db, _ := openTestDB(t)
	for i := 1; i <= 5; i++ {
		if err := AddAudit(db, AuditEntry{
			User:     "alice",
			IP:       "10.0.0.1",
			Action:   fmt.Sprintf("DELETE /api/pods/default/pod-%d", i),
			Status:   "ok",
			Commands: []string{fmt.Sprintf("kubectl delete pod pod-%d -n default", i)},
		}); err != nil {
			t.Fatal(err)
		}
	}

	page1, total, err := ListAudit(db, 2, 0, "")
	if err != nil || total != 5 || len(page1) != 2 || page1[0].Action != "DELETE /api/pods/default/pod-5" {
		t.Fatalf("page1: len=%d total=%d first=%+v err=%v", len(page1), total, page1, err)
	}
	page2, total, err := ListAudit(db, 2, 2, "")
	if err != nil || total != 5 || len(page2) != 2 || page2[0].Action != "DELETE /api/pods/default/pod-3" {
		t.Fatalf("page2: len=%d total=%d first=%+v err=%v", len(page2), total, page2, err)
	}

	filtered, total, err := ListAudit(db, 10, 0, "POD-4")
	if err != nil || total != 1 || len(filtered) != 1 || filtered[0].Commands[0] != "kubectl delete pod pod-4 -n default" {
		t.Fatalf("filtered: %+v total=%d err=%v", filtered, total, err)
	}
}

func TestTOTPStoreLifecycleAndReplayProtection(t *testing.T) {
	db, _ := openTestDB(t)
	u, err := CreateUser(db, "alice", testPass, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if u.TOTPEnabled {
		t.Fatal("new user should not have TOTP enabled")
	}

	// EnsureTOTPSecret generates once and stays stable while disabled.
	sec1, enabled, err := EnsureTOTPSecret(db, u.ID)
	if err != nil || enabled || sec1 == "" {
		t.Fatalf("EnsureTOTPSecret #1: sec=%q enabled=%v err=%v", sec1, enabled, err)
	}
	sec2, enabled, err := EnsureTOTPSecret(db, u.ID)
	if err != nil || enabled || sec2 != sec1 {
		t.Fatalf("EnsureTOTPSecret #2: sec=%q want %q enabled=%v err=%v", sec2, sec1, enabled, err)
	}

	// UseTOTPStep refuses before EnableTOTP.
	if ok, err := UseTOTPStep(db, u.ID, 100); err != nil || ok {
		t.Fatalf("UseTOTPStep before enable: ok=%v err=%v", ok, err)
	}

	// EnableTOTP marks enabled and records initial step.
	if err := EnableTOTP(db, u.ID, 100); err != nil {
		t.Fatalf("EnableTOTP: %v", err)
	}
	gotUser, err := GetUser(db, u.ID)
	if err != nil || !gotUser.TOTPEnabled {
		t.Fatalf("GetUser after enable: %+v err=%v", gotUser, err)
	}
	// JSON serialization of User must never include totp_secret.
	rawUser, _ := json.Marshal(gotUser)
	if strings.Contains(string(rawUser), sec1) || strings.Contains(string(rawUser), "totp_secret") {
		t.Fatalf("User JSON leaked TOTP secret: %s", rawUser)
	}

	// Replay at same or earlier step is refused; strictly newer step succeeds once.
	if ok, err := UseTOTPStep(db, u.ID, 100); err != nil || ok {
		t.Fatalf("UseTOTPStep same step: ok=%v err=%v", ok, err)
	}
	if ok, err := UseTOTPStep(db, u.ID, 99); err != nil || ok {
		t.Fatalf("UseTOTPStep older step: ok=%v err=%v", ok, err)
	}
	if ok, err := UseTOTPStep(db, u.ID, 101); err != nil || !ok {
		t.Fatalf("UseTOTPStep next step: ok=%v err=%v", ok, err)
	}
	if ok, err := UseTOTPStep(db, u.ID, 101); err != nil || ok {
		t.Fatalf("UseTOTPStep replay of 101: ok=%v err=%v", ok, err)
	}

	// ResetTOTP clears secret, enabled flag, last step, and revokes all sessions.
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	tok, err := CreateSession(db, u.ID, "198.51.100.1", "Browser", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := ResetTOTP(db, u.ID); err != nil {
		t.Fatalf("ResetTOTP: %v", err)
	}
	if _, err := SessionUser(db, tok, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session should be revoked after ResetTOTP: got %v", err)
	}
	secAfter, enabledAfter, err := TOTPSecret(db, u.ID)
	if err != nil || enabledAfter || secAfter != "" {
		t.Fatalf("TOTPSecret after reset: sec=%q enabled=%v err=%v", secAfter, enabledAfter, err)
	}
	if err := ResetTOTP(db, 99999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ResetTOTP missing user: got %v, want ErrNotFound", err)
	}
}
