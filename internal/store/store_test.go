package store

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// users_test.go and totp_test.go (the kit's) test the users, sessions, TOTP and
// History code. This file keeps what is orchestra-node's own: the import of the
// old auth.json and the migration of audit_log into History. openTestDB is the
// helper the kit's users_test.go calls.

func openTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	// Closed before the temp folder is removed: Windows cannot delete an open file.
	t.Cleanup(func() { db.Close() })
	return db
}

func TestImportLegacyAuthJSON(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, filepath.Join(dir, DBFile))
	hash, err := bcrypt.GenerateFromPassword([]byte(goodPassword), bcrypt.DefaultCost)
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

// A database from before History has an audit_log full of lines. The migration
// that creates History copies them in, so none is lost: the time becomes unix
// seconds, the user name finds its account (0 when there is none), "error"
// becomes "failed", and each command becomes a line "$ command" in the detail.
func TestMigrationCopiesAuditLogIntoHistory(t *testing.T) {
	// The History migration is the 7th entry: users, sessions, its index,
	// audit_log, TOTP, settings, then History.
	const before = 6
	if len(migrations) <= before {
		t.Fatalf("there are %d migrations, the History one (the 7th) is missing", len(migrations))
	}

	path := filepath.Join(t.TempDir(), DBFile)
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	old.SetMaxOpenConns(1)
	for i, m := range migrations[:before] {
		if _, err := old.Exec(m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	if _, err := old.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}

	res, err := old.Exec(`INSERT INTO users (username, password_hash, role, created_at) VALUES ('alice', 'x', 'admin', 1700000000)`)
	if err != nil {
		t.Fatal(err)
	}
	aliceID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ time, user, ip, action, status, detail, commands string }{
		{"2026-11-22T12:00:00Z", "alice", "10.0.0.1", "POST /api/nodes/n1/cordon", "ok", "", `["kubectl cordon n1","kubectl get node n1"]`},
		{"2026-11-22T12:05:00Z", "", "10.0.0.2", "login", "refused", "wrong user name or password", `[]`},
		{"2026-11-22T12:10:00Z", "bob", "10.0.0.3", "DELETE /api/pods/default/p", "error", "boom", `[]`},
	} {
		_, err := old.Exec(`INSERT INTO audit_log (time, user, ip, action, status, detail, commands) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			row.time, row.user, row.ip, row.action, row.status, row.detail, row.commands)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db := openTestDB(t, path) // runs the History migration

	newest, err := ListEvents(db, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(newest) != 3 {
		t.Fatalf("%d lines in History, want 3: %+v", len(newest), newest)
	}
	// ListEvents is newest first; the audit order is the other way round.
	events := []Event{newest[2], newest[1], newest[0]}
	if !(events[0].ID < events[1].ID && events[1].ID < events[2].ID) {
		t.Errorf("ids are not in audit order: %d, %d, %d", events[0].ID, events[1].ID, events[2].ID)
	}

	for i, w := range []struct {
		at       int64
		userID   int64
		username string
		action   string
		result   string
		detail   string
		ip       string
	}{
		{1795348800, aliceID, "alice", "POST /api/nodes/n1/cordon", ResultOK, "$ kubectl cordon n1\n$ kubectl get node n1", "10.0.0.1"},
		{1795349100, 0, "", "login", ResultRefused, "wrong user name or password", "10.0.0.2"},
		{1795349400, 0, "bob", "DELETE /api/pods/default/p", ResultFailed, "boom", "10.0.0.3"},
	} {
		e := events[i]
		if e.At != w.at || e.UserID != w.userID || e.Username != w.username || e.Action != w.action ||
			e.Result != w.result || e.Detail != w.detail || e.IP != w.ip || e.Target != "" {
			t.Errorf("line %d = %+v, want %+v", i+1, e, w)
		}
	}

	// Migration 7 drops the legacy audit_log table once its rows live in history.
	var name string
	err = db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'audit_log'`).Scan(&name)
	if err == nil {
		t.Errorf("audit_log table still exists after migration 7")
	}
}

func TestOpenDBMigratesLegacyDBFile(t *testing.T) {
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, legacyDBFile)
	old := openTestDB(t, legacyPath)
	if _, err := CreateUser(old, "alice", goodPassword, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	newPath := filepath.Join(dir, DBFile)
	db := openTestDB(t, newPath)
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy database %s still exists: %v", legacyPath, err)
	}
	u, _, err := FindForLogin(db, "alice")
	if err != nil || u.Username != "alice" || u.Role != RoleAdmin {
		t.Fatalf("user after DB rename = %+v (%v), want alice admin", u, err)
	}
}
