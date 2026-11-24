package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	RoleViewer   = "viewer"
	RoleOperator = "operator"
	RoleAdmin    = "admin"
)

const (
	MinPasswordLen = 10
	// bcrypt only reads the first 72 bytes, so longer passwords are refused.
	MaxPasswordLen = 72
)

var (
	ErrNotFound        = errors.New("not found")
	ErrUsernameTaken   = errors.New("That user name is already taken.")
	ErrInvalidUsername = errors.New("A user name is 1 to 32 characters: lowercase letters, digits, dot, dash or underscore.")
	ErrInvalidPassword = fmt.Errorf("A password is %d to %d bytes long.", MinPasswordLen, MaxPasswordLen)
	ErrInvalidRole     = errors.New("The role must be viewer, operator or admin.")
	ErrLastAdmin       = errors.New("That would leave the dashboard without an enabled admin.")
)

var usernameRe = regexp.MustCompile(`^[a-z0-9._-]{1,32}$`)

// User is the public view of an account. Password hashes and TOTP secrets are
// never included.
type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Role        string `json:"role"`
	Disabled    bool   `json:"disabled"`
	TOTPEnabled bool   `json:"totp_enabled"`
	CreatedAt   int64  `json:"created_at"`
}

func ValidRole(role string) bool {
	return role == RoleViewer || role == RoleOperator || role == RoleAdmin
}

func NormalizeUsername(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func HashPassword(password string) (string, error) {
	if len(password) < MinPasswordLen || len(password) > MaxPasswordLen {
		return "", ErrInvalidPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash the password: %w", err)
	}
	return string(hash), nil
}

const userColumns = `id, username, role, disabled, totp_enabled, created_at`

func CreateUser(db *sql.DB, username, password, role string) (User, error) {
	username = NormalizeUsername(username)
	if !usernameRe.MatchString(username) {
		return User{}, ErrInvalidUsername
	}
	if !ValidRole(role) {
		return User{}, ErrInvalidRole
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}

	now := time.Now().Unix()
	res, err := db.Exec(
		`INSERT INTO users (username, password_hash, role, created_at) VALUES (?, ?, ?, ?)`,
		username, hash, role, now)
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return User{}, ErrUsernameTaken
	}
	if err != nil {
		return User{}, fmt.Errorf("store the user: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, fmt.Errorf("read the new user's id: %w", err)
	}
	return User{ID: id, Username: username, Role: role, CreatedAt: now}, nil
}

// FindForLogin returns the user and their bcrypt hash, including disabled
// accounts so callers still run bcrypt for constant-time responses.
func FindForLogin(db *sql.DB, username string) (User, string, error) {
	var u User
	var hash string
	var disabled, totpEnabled int
	err := db.QueryRow(`SELECT `+userColumns+`, password_hash FROM users WHERE username = ?`,
		NormalizeUsername(username)).Scan(&u.ID, &u.Username, &u.Role, &disabled, &totpEnabled, &u.CreatedAt, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrNotFound
	}
	if err != nil {
		return User{}, "", fmt.Errorf("look up the user: %w", err)
	}
	u.Disabled = disabled == 1
	u.TOTPEnabled = totpEnabled == 1
	return u, hash, nil
}

func PasswordHash(db *sql.DB, id int64) (string, error) {
	var hash string
	err := db.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, id).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read the password hash: %w", err)
	}
	return hash, nil
}

func GetUser(db *sql.DB, id int64) (User, error) {
	var u User
	var disabled, totpEnabled int
	err := db.QueryRow(`SELECT `+userColumns+` FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Username, &u.Role, &disabled, &totpEnabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("read the user: %w", err)
	}
	u.Disabled = disabled == 1
	u.TOTPEnabled = totpEnabled == 1
	return u, nil
}

func GetUserByName(db *sql.DB, username string) (User, error) {
	var u User
	var disabled, totpEnabled int
	err := db.QueryRow(`SELECT `+userColumns+` FROM users WHERE username = ?`, NormalizeUsername(username)).
		Scan(&u.ID, &u.Username, &u.Role, &disabled, &totpEnabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("read the user: %w", err)
	}
	u.Disabled = disabled == 1
	u.TOTPEnabled = totpEnabled == 1
	return u, nil
}

func ListUsers(db *sql.DB) ([]User, error) {
	rows, err := db.Query(`SELECT ` + userColumns + ` FROM users ORDER BY username`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := []User{}
	for rows.Next() {
		var u User
		var disabled, totpEnabled int
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &disabled, &totpEnabled, &u.CreatedAt); err != nil {
			return nil, fmt.Errorf("read a user: %w", err)
		}
		u.Disabled = disabled == 1
		u.TOTPEnabled = totpEnabled == 1
		users = append(users, u)
	}
	return users, rows.Err()
}

func CountUsers(db *sql.DB) (int, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}

// SetPassword replaces a user's password hash. Callers choose whether to revoke
// all sessions (CLI/admin reset) or only other sessions (self-change).
func SetPassword(db *sql.DB, id int64, password string) error {
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	res, err := db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
	if err != nil {
		return fmt.Errorf("store the password: %w", err)
	}
	return expectOne(res, db, id)
}

// SetRole changes a user's role. Demoting the last enabled admin is refused
// atomically inside the SQL UPDATE (OD-08).
func SetRole(db *sql.DB, id int64, role string) error {
	if !ValidRole(role) {
		return ErrInvalidRole
	}
	res, err := db.Exec(`UPDATE users SET role = ? WHERE id = ? AND (
			role <> 'admin' OR disabled = 1 OR ? = 'admin'
			OR EXISTS (SELECT 1 FROM users o WHERE o.id <> users.id AND o.role = 'admin' AND o.disabled = 0))`,
		role, id, role)
	if err != nil {
		return fmt.Errorf("change the role: %w", err)
	}
	return expectOne(res, db, id)
}

// SetDisabled disables or enables a user. Disabling the last enabled admin is
// refused atomically inside SQL; disabling ends all of that user's sessions.
func SetDisabled(db *sql.DB, id int64, disabled bool) error {
	flag := 0
	if disabled {
		flag = 1
	}
	res, err := db.Exec(`UPDATE users SET disabled = ? WHERE id = ? AND (
			? = 0 OR disabled = 1 OR role <> 'admin'
			OR EXISTS (SELECT 1 FROM users o WHERE o.id <> users.id AND o.role = 'admin' AND o.disabled = 0))`,
		flag, id, flag)
	if err != nil {
		return fmt.Errorf("change the user: %w", err)
	}
	if err := expectOne(res, db, id); err != nil {
		return err
	}
	if disabled {
		return DeleteUserSessions(db, id)
	}
	return nil
}

func expectOne(res sql.Result, db *sql.DB, id int64) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count the changed rows: %w", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := GetUser(db, id); err != nil {
		return err
	}
	return ErrLastAdmin
}

// TOTPSecret reads a user's stored TOTP secret and enabled flag without
// generating or mutating anything.
func TOTPSecret(db *sql.DB, userID int64) (secret string, enabled bool, err error) {
	var flag int
	err = db.QueryRow(`SELECT totp_secret, totp_enabled FROM users WHERE id = ?`, userID).Scan(&secret, &flag)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, fmt.Errorf("read TOTP state: %w", err)
	}
	return secret, flag == 1, nil
}

// EnsureTOTPSecret returns a user's TOTP secret and enabled state. If TOTP is
// not yet enabled and no secret has been generated yet, it generates and
// persists a new secret while leaving totp_enabled = 0.
func EnsureTOTPSecret(db *sql.DB, userID int64) (secret string, enabled bool, err error) {
	tx, err := db.Begin()
	if err != nil {
		return "", false, fmt.Errorf("begin TOTP secret setup: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var flag int
	err = tx.QueryRow(`SELECT totp_secret, totp_enabled FROM users WHERE id = ?`, userID).Scan(&secret, &flag)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, fmt.Errorf("read TOTP state: %w", err)
	}
	if flag == 1 || secret != "" {
		return secret, flag == 1, nil
	}

	secret, err = GenerateTOTPSecret()
	if err != nil {
		return "", false, err
	}
	if _, err := tx.Exec(
		`UPDATE users SET totp_secret = ? WHERE id = ? AND totp_enabled = 0 AND totp_secret = ''`,
		secret, userID); err != nil {
		return "", false, fmt.Errorf("store TOTP secret: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", false, fmt.Errorf("commit TOTP secret: %w", err)
	}
	return secret, false, nil
}

// EnableTOTP marks TOTP enabled for userID and records the verified time step.
func EnableTOTP(db *sql.DB, userID, step int64) error {
	res, err := db.Exec(
		`UPDATE users SET totp_enabled = 1, totp_last_step = ? WHERE id = ? AND totp_secret != ''`,
		step, userID)
	if err != nil {
		return fmt.Errorf("enable TOTP: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count TOTP rows: %w", err)
	}
	if n == 0 {
		if _, err := GetUser(db, userID); err != nil {
			return err
		}
		return errors.New("TOTP secret is not initialized")
	}
	return nil
}

// UseTOTPStep atomically advances totp_last_step when step is strictly greater
// than the last accepted step, preventing code replay within the same window.
func UseTOTPStep(db *sql.DB, userID, step int64) (bool, error) {
	res, err := db.Exec(
		`UPDATE users SET totp_last_step = ? WHERE id = ? AND totp_enabled = 1 AND totp_last_step < ?`,
		step, userID, step)
	if err != nil {
		return false, fmt.Errorf("record TOTP step: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count TOTP step rows: %w", err)
	}
	return n > 0, nil
}

// ResetTOTP clears a user's TOTP secret/state and revokes all of their sessions
// atomically in a single transaction.
func ResetTOTP(db *sql.DB, userID int64) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin TOTP reset: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(
		`UPDATE users SET totp_secret = '', totp_enabled = 0, totp_last_step = 0 WHERE id = ?`,
		userID)
	if err != nil {
		return fmt.Errorf("clear TOTP state: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count TOTP reset rows: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete sessions on TOTP reset: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit TOTP reset: %w", err)
	}
	return nil
}
