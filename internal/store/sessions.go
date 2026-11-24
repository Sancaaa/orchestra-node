package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// SessionLifetime is absolute: seven days from login, no sliding renewal.
const SessionLifetime = 7 * 24 * time.Hour

// TokenID is the SHA-256 hex digest of a session token; only this is stored.
func TokenID(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Session is one active login, as shown on the Profile page.
type Session struct {
	RowID      int64  `json:"id"`
	TokenHash  string `json:"-"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"`
	IP         string `json:"ip"`
	UserAgent  string `json:"user_agent"`
}

func CreateSession(db *sql.DB, userID int64, ip, userAgent string, now time.Time) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("make a session token: %w", err)
	}
	token := hex.EncodeToString(raw)

	if len(userAgent) > 200 {
		userAgent = userAgent[:200]
	}
	_, err := db.Exec(
		`INSERT INTO sessions (id, user_id, created_at, last_used_at, ip, user_agent) VALUES (?, ?, ?, ?, ?, ?)`,
		TokenID(token), userID, now.Unix(), now.Unix(), ip, userAgent)
	if err != nil {
		return "", fmt.Errorf("store the session: %w", err)
	}
	_, _ = db.Exec(`DELETE FROM sessions WHERE created_at <= ?`, now.Add(-SessionLifetime).Unix())
	return token, nil
}

// SessionUser returns the enabled user behind token, or ErrNotFound.
func SessionUser(db *sql.DB, token string, now time.Time) (User, error) {
	if token == "" {
		return User{}, ErrNotFound
	}
	var u User
	var totpEnabled int
	var lastUsed int64
	err := db.QueryRow(
		`SELECT u.id, u.username, u.role, u.totp_enabled, u.created_at, s.last_used_at
		 FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.id = ? AND s.created_at > ? AND u.disabled = 0`,
		TokenID(token), now.Add(-SessionLifetime).Unix()).Scan(&u.ID, &u.Username, &u.Role, &totpEnabled, &u.CreatedAt, &lastUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("look up the session: %w", err)
	}
	u.TOTPEnabled = totpEnabled == 1
	if now.Unix()-lastUsed >= 60 {
		_, _ = db.Exec(`UPDATE sessions SET last_used_at = ? WHERE id = ?`, now.Unix(), TokenID(token))
	}
	return u, nil
}

func DeleteSession(db *sql.DB, token string) error {
	if token == "" {
		return nil
	}
	if _, err := db.Exec(`DELETE FROM sessions WHERE id = ?`, TokenID(token)); err != nil {
		return fmt.Errorf("delete the session: %w", err)
	}
	return nil
}

func DeleteSessionByRowID(db *sql.DB, userID, rowID int64) (bool, error) {
	res, err := db.Exec(`DELETE FROM sessions WHERE rowid = ? AND user_id = ?`, rowID, userID)
	if err != nil {
		return false, fmt.Errorf("delete the session: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func DeleteUserSessions(db *sql.DB, userID int64) error {
	if _, err := db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete the sessions: %w", err)
	}
	return nil
}

func DeleteOtherSessions(db *sql.DB, userID int64, keepToken string) (int64, error) {
	res, err := db.Exec(`DELETE FROM sessions WHERE user_id = ? AND id <> ?`, userID, TokenID(keepToken))
	if err != nil {
		return 0, fmt.Errorf("delete the other sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func ListSessions(db *sql.DB, userID int64, now time.Time) ([]Session, error) {
	rows, err := db.Query(
		`SELECT rowid, id, created_at, last_used_at, ip, user_agent FROM sessions
		 WHERE user_id = ? AND created_at > ? ORDER BY last_used_at DESC`,
		userID, now.Add(-SessionLifetime).Unix())
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	sessions := []Session{}
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.RowID, &s.TokenHash, &s.CreatedAt, &s.LastUsedAt, &s.IP, &s.UserAgent); err != nil {
			return nil, fmt.Errorf("read a session: %w", err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}
