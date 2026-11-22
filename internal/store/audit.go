package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AuditEntry is one row of audit_log. Secrets must never appear in any field.
type AuditEntry struct {
	ID       int64    `json:"id"`
	Time     string   `json:"time"`
	User     string   `json:"user"`
	IP       string   `json:"ip"`
	Action   string   `json:"action"`
	Status   string   `json:"status"`
	Detail   string   `json:"detail,omitempty"`
	Commands []string `json:"commands,omitempty"`
}

func AddAudit(db *sql.DB, e AuditEntry) error {
	if e.Time == "" {
		e.Time = time.Now().UTC().Format(time.RFC3339)
	}
	cmds := e.Commands
	if cmds == nil {
		cmds = []string{}
	}
	cmdsJSON, err := json.Marshal(cmds)
	if err != nil {
		return fmt.Errorf("encode audit commands: %w", err)
	}
	_, err = db.Exec(
		`INSERT INTO audit_log (time, user, ip, action, status, detail, commands) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.Time, e.User, e.IP, e.Action, e.Status, e.Detail, string(cmdsJSON))
	if err != nil {
		return fmt.Errorf("store audit entry: %w", err)
	}
	return nil
}

// ListAudit returns newest-first audit entries matching filter, with offset
// pagination and total count.
func ListAudit(db *sql.DB, limit, offset int, filter string) ([]AuditEntry, int, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}

	needle := strings.ToLower(strings.TrimSpace(filter))
	where := ""
	var args []any
	if needle != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(needle)
		pat := "%" + esc + "%"
		where = ` WHERE lower(time) LIKE ? ESCAPE '\' OR lower(user) LIKE ? ESCAPE '\' OR lower(ip) LIKE ? ESCAPE '\' OR lower(action) LIKE ? ESCAPE '\' OR lower(status) LIKE ? ESCAPE '\' OR lower(detail) LIKE ? ESCAPE '\' OR lower(commands) LIKE ? ESCAPE '\'`
		args = []any{pat, pat, pat, pat, pat, pat, pat}
	}

	var total int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_log`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count audit entries: %w", err)
	}

	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := db.Query(
		`SELECT id, time, user, ip, action, status, detail, commands FROM audit_log`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit entries: %w", err)
	}
	defer rows.Close()

	entries := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var cmdsJSON string
		if err := rows.Scan(&e.ID, &e.Time, &e.User, &e.IP, &e.Action, &e.Status, &e.Detail, &cmdsJSON); err != nil {
			return nil, 0, fmt.Errorf("read audit entry: %w", err)
		}
		if cmdsJSON != "" && cmdsJSON != "[]" {
			_ = json.Unmarshal([]byte(cmdsJSON), &e.Commands)
		}
		entries = append(entries, e)
	}
	return entries, total, rows.Err()
}
