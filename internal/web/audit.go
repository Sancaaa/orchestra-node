package web

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"k3s-manager/internal/k3s"
	"k3s-manager/internal/store"
)

// auditWriter wraps http.ResponseWriter on POST and DELETE requests so one
// middleware records every mutation and its sanitized commands.
type auditWriter struct {
	http.ResponseWriter
	status   int
	commands []string
	detail   string
	handled  bool
}

func (a *auditWriter) WriteHeader(code int) {
	a.status = code
	a.ResponseWriter.WriteHeader(code)
}

func (a *auditWriter) Flush() {
	if f, ok := a.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (a *auditWriter) Unwrap() http.ResponseWriter {
	return a.ResponseWriter
}

func auditCommands(w http.ResponseWriter, cmds k3s.Commands) {
	if aw, ok := w.(*auditWriter); ok && len(cmds) > 0 {
		aw.commands = append([]string(nil), cmds...)
	}
}

func auditDetail(w http.ResponseWriter, msg string) {
	if aw, ok := w.(*auditWriter); ok && msg != "" {
		aw.detail = msg
	}
}

func auditHandled(w http.ResponseWriter) {
	if aw, ok := w.(*auditWriter); ok {
		aw.handled = true
	}
}

func (h *Handler) writeAudit(e store.AuditEntry) {
	if h.db == nil {
		return
	}
	if e.Time == "" {
		e.Time = h.now().UTC().Format(time.RFC3339)
	}
	if err := store.AddAudit(h.db, e); err != nil {
		slog.Error("write audit log", "err", err)
	}
}

// AuditMiddleware logs every POST and DELETE request with user, client IP,
// outcome, and the sanitized commands collected during the request.
func (h *Handler) AuditMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			next.ServeHTTP(w, r)
			return
		}
		aw := &auditWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(aw, r)
		if aw.handled {
			return
		}
		user := ""
		if u, ok := userFromContext(r); ok {
			user = u.Username
		}
		status := "ok"
		if aw.status == http.StatusForbidden || aw.status == http.StatusUnauthorized || aw.status == http.StatusTooManyRequests {
			status = "refused"
		} else if aw.status >= 400 {
			status = "error"
		}
		h.writeAudit(store.AuditEntry{
			User:     user,
			IP:       clientIP(r),
			Action:   r.Method + " " + r.URL.Path,
			Status:   status,
			Detail:   aw.detail,
			Commands: aw.commands,
		})
	})
}

func (h *Handler) Audit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if text := q.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil {
			writeError(w, http.StatusBadRequest, "limit must be a number")
			return
		}
		limit = n
	}
	offset := 0
	if text := q.Get("offset"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative number")
			return
		}
		offset = n
	}
	entries, total, err := store.ListAudit(h.db, limit, offset, q.Get("q"))
	if err != nil {
		slog.Error("read audit log", "err", err)
		writeError(w, http.StatusInternalServerError, "Could not read the audit log.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":    entries,
		"total":    total,
		"limit":    limit,
		"offset":   offset,
		"commands": []string{},
	})
}
