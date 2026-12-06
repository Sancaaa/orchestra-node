// Package store owns the data directory and SQLite database (orchestra-node.db)
// holding users, sessions, and History (OD-21, OD-40, OD-48).
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	_ "modernc.org/sqlite" // pure Go SQLite driver (OD-21)
)

const (
	DBFile       = "orchestra-node.db"
	legacyDBFile = "k3s-manager.db"
)

var migrations = []string{
	// 1: accounts with 3-tier global RBAC (viewer < operator < admin).
	`CREATE TABLE users (
		id            INTEGER PRIMARY KEY,
		username      TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		role          TEXT NOT NULL CHECK (role IN ('viewer', 'operator', 'admin')),
		disabled      INTEGER NOT NULL DEFAULT 0,
		created_at    INTEGER NOT NULL
	)`,

	// 2: login sessions. Only SHA-256 of the 256-bit token is stored.
	`CREATE TABLE sessions (
		id           TEXT PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at   INTEGER NOT NULL,
		last_used_at INTEGER NOT NULL,
		ip           TEXT NOT NULL DEFAULT '',
		user_agent   TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX sessions_user ON sessions (user_id)`,

	// 3: append-only audit log with sanitized commands as JSON array.
	`CREATE TABLE audit_log (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		time     TEXT NOT NULL,
		user     TEXT NOT NULL DEFAULT '',
		ip       TEXT NOT NULL DEFAULT '',
		action   TEXT NOT NULL,
		status   TEXT NOT NULL,
		detail   TEXT NOT NULL DEFAULT '',
		commands TEXT NOT NULL DEFAULT '[]'
	)`,

	// 4: mandatory TOTP (RFC 6238) authentication columns on users.
	`ALTER TABLE users ADD COLUMN totp_secret TEXT NOT NULL DEFAULT '';
	 ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE users ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0;`,

	// 5 (OD-34): small values the tool keeps about itself, as name → text.
	// The first are the addresses of the other dashboards, set by an admin.
	`CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`,

	// 6 (OD-40, kit stage K4): History, the kit's table (the same as infra-node's
	// and factory-node's), with every audit_log row copied in, oldest first, so
	// no line is lost. The time becomes unix seconds; the user name finds its
	// account (0 when there is none, as for a failed login); "error" becomes
	// "failed"; each command that ran becomes a line "$ command" under the detail,
	// the same text audited() writes for new lines. audit_log is left in place,
	// read by nothing, until a later migration drops it.
	`CREATE TABLE history (
		id       INTEGER PRIMARY KEY AUTOINCREMENT,
		at       INTEGER NOT NULL,
		user_id  INTEGER NOT NULL DEFAULT 0,
		username TEXT NOT NULL DEFAULT '',
		action   TEXT NOT NULL,
		target   TEXT NOT NULL DEFAULT '',
		result   TEXT NOT NULL,
		detail   TEXT NOT NULL DEFAULT '',
		ip       TEXT NOT NULL DEFAULT ''
	);
	INSERT INTO history (at, user_id, username, action, target, result, detail, ip)
	SELECT
		COALESCE(CAST(strftime('%s', a.time) AS INTEGER), 0),
		COALESCE((SELECT u.id FROM users u WHERE u.username = a.user), 0),
		a.user,
		a.action,
		'',
		CASE a.status WHEN 'error' THEN 'failed' ELSE a.status END,
		ltrim(a.detail || CASE WHEN json_valid(a.commands)
			THEN COALESCE((SELECT group_concat(char(10) || '$ ' || j.value, '') FROM json_each(a.commands) j), '')
			ELSE '' END, char(10)),
		a.ip
	FROM audit_log a ORDER BY a.id;`,

	// 7 (K8, OD-48): audit_log was copied into history in migration 6 and is
	// now read by nothing.
	`DROP TABLE IF EXISTS audit_log;`,
}

// PrepareDir ensures the data directory exists with mode 0700. An existing
// directory is left as-is, returning a warning on Unix if group/others have access.
func PrepareDir(dir string) (warning string, err error) {
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("create the data directory %s: %w", dir, err)
		}
		return "", nil
	case err != nil:
		return "", fmt.Errorf("look at the data directory %s: %w", dir, err)
	case !info.IsDir():
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return fmt.Sprintf("the data directory %s has mode %04o; run `chmod 700 %s`",
			dir, info.Mode().Perm(), dir), nil
	}
	return "", nil
}

// OpenDB opens orchestra-node.db with WAL, busy_timeout(5000), foreign_keys(1),
// SetMaxOpenConns(1), mode 0600 on Unix, and applies any pending migrations.
// If a legacy k3s-manager.db exists next to a missing orchestra-node.db, it is
// renamed before opening.
func OpenDB(path string) (*sql.DB, error) {
	if err := migrateLegacyDB(path); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)

	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, 0o600)
	}
	return db, nil
}

func migrateLegacyDB(path string) error {
	if filepath.Base(path) != DBFile {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check database %s: %w", path, err)
	}
	legacy := filepath.Join(filepath.Dir(path), legacyDBFile)
	if _, err := os.Stat(legacy); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("check legacy database %s: %w", legacy, err)
	}
	if err := os.Rename(legacy, path); err != nil {
		return fmt.Errorf("rename legacy database %s to %s: %w", legacy, path, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(legacy + suffix); err == nil {
			_ = os.Rename(legacy+suffix, path+suffix)
		}
	}
	return nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > len(migrations) {
		return fmt.Errorf("database schema version %d is newer than this program (%d)", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("set schema version %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", i+1, err)
		}
	}
	return nil
}

// ImportLegacyAuthJSON performs a one-time import of pre-K6 auth.json users as
// admins if auth.json is present in dataDir, then renames it to auth.json.imported.
func ImportLegacyAuthJSON(db *sql.DB, dataDir string) (int, error) {
	legacyPath := filepath.Join(dataDir, "auth.json")
	data, err := os.ReadFile(legacyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read legacy %s: %w", legacyPath, err)
	}

	var legacy struct {
		Users []struct {
			Username  string `json:"username"`
			Hash      string `json:"hash"`
			Disabled  bool   `json:"disabled"`
			CreatedAt int64  `json:"created_at"`
		} `json:"users"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return 0, fmt.Errorf("parse legacy %s: %w", legacyPath, err)
	}

	imported := 0
	for _, u := range legacy.Users {
		name := NormalizeUsername(u.Username)
		if !usernameRe.MatchString(name) || u.Hash == "" {
			continue
		}
		disabled := 0
		if u.Disabled {
			disabled = 1
		}
		created := u.CreatedAt
		if created == 0 {
			created = time.Now().Unix()
		}
		res, err := db.Exec(
			`INSERT OR IGNORE INTO users (username, password_hash, role, disabled, created_at) VALUES (?, ?, ?, ?, ?)`,
			name, u.Hash, RoleAdmin, disabled, created)
		if err != nil {
			return imported, fmt.Errorf("import user %q: %w", name, err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			imported++
		}
	}

	if err := os.Rename(legacyPath, legacyPath+".imported"); err != nil {
		return imported, fmt.Errorf("archive legacy %s: %w", legacyPath, err)
	}
	return imported, nil
}
