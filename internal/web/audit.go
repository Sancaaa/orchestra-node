package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"orchestra-node/internal/k3s"
	"orchestra-node/internal/store"
)

// auditWriter wraps http.ResponseWriter on POST and DELETE requests so one
// wrapper records every mutation and its sanitized commands.
type auditWriter struct {
	http.ResponseWriter
	status   int
	commands []string
	detail   string
	handled  bool
	body     []byte // the answer of a failed request, to read its sentence back
}

func (a *auditWriter) WriteHeader(code int) {
	a.status = code
	a.ResponseWriter.WriteHeader(code)
}

// Write keeps the start of an error answer: the kit's writeError knows nothing
// of the audit, so the sentence of a failed request is read back from the
// {"error": "..."} it wrote. The bytes always pass through.
func (a *auditWriter) Write(p []byte) (int, error) {
	if a.status >= 400 && len(a.body) < maxDetail {
		a.body = append(a.body, p...)
	}
	return a.ResponseWriter.Write(p)
}

func (a *auditWriter) Flush() {
	if f, ok := a.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (a *auditWriter) Unwrap() http.ResponseWriter {
	return a.ResponseWriter
}

// errorText is the sentence of {"error": "..."}, "" when the answer is not that.
func (a *auditWriter) errorText() string {
	var answer struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(a.body, &answer); err != nil {
		return ""
	}
	return answer.Error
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

// historyDetail is the detail of a line of History: the text, then each command
// that ran as a line "$ command". Migration 6 writes the same text for old rows.
func historyDetail(detail string, cmds []string) string {
	lines := []string{}
	if detail != "" {
		lines = append(lines, detail)
	}
	for _, cmd := range cmds {
		lines = append(lines, "$ "+cmd)
	}
	return strings.Join(lines, "\n")
}

// audited gives a k3s handler what the kit's routes expect and writes History
// for it. These handlers predate the kit: they write their own answers and
// collect the commands they ran (show-command mode, OD-02), so every POST and
// DELETE is recorded here, after the fact, with its commands. A handler that
// writes its own lines (stream) says so with auditHandled.
func (s *Server) audited(next http.HandlerFunc) handler {
	return func(w http.ResponseWriter, r *http.Request, me store.User) {
		r = r.WithContext(context.WithValue(r.Context(), userContextKey{}, me))
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			next(w, r)
			return
		}
		aw := &auditWriter{ResponseWriter: w, status: http.StatusOK}
		next(aw, r)
		if aw.handled {
			return
		}
		result := store.ResultOK
		switch {
		case aw.status == http.StatusUnauthorized || aw.status == http.StatusForbidden || aw.status == http.StatusTooManyRequests:
			result = store.ResultRefused
		case aw.status >= 400:
			result = store.ResultFailed
		}
		detail := aw.detail
		if detail == "" {
			detail = aw.errorText()
		}
		s.record(r, me, r.Method+" "+r.URL.Path, "", result, historyDetail(detail, aw.commands))
	}
}
