package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"k3s-manager/internal/store"
)

const sessionCookie = "cplane_session"

type userContextKey struct{}

// dummyHash is a valid bcrypt hash of a password nobody has, made on first use,
// so "no such user" and "wrong password" take the same time to answer.
var dummyHash = sync.OnceValue(func() string {
	hash, _ := bcrypt.GenerateFromPassword([]byte("not a real password"), bcrypt.DefaultCost)
	return string(hash)
})

func setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func sessionToken(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil {
		return c.Value
	}
	return ""
}

func userFromContext(r *http.Request) (store.User, bool) {
	u, ok := r.Context().Value(userContextKey{}).(store.User)
	return u, ok
}

func isAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

// RequireAuth is the default-deny gate for the API: every /api/* route except
// POST /api/login answers 401 without a valid session cookie. Static files
// outside /api/ pass through so the browser can render the login form.
func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAPIPath(r.URL.Path) || (r.Method == http.MethodPost && r.URL.Path == "/api/login") {
			next.ServeHTTP(w, r)
			return
		}
		u, err := store.SessionUser(h.db, sessionToken(r), h.now())
		if errors.Is(err, store.ErrNotFound) {
			setSecurityHeaders(w, true)
			writeError(w, http.StatusUnauthorized, "Log in first.")
			return
		}
		if err != nil {
			setSecurityHeaders(w, true)
			slog.Error("check session", "err", err)
			writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userContextKey{}, u)))
	})
}

// requireAction wraps a handler with a role check via can().
func (h *Handler) requireAction(action Action, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		me, ok := userFromContext(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "Log in first.")
			return
		}
		if !can(me, action) {
			writeError(w, http.StatusForbidden, "Your role is not allowed to do that.")
			return
		}
		next(w, r)
	}
}

var errBusy = errors.New("the server is busy")

func (h *Handler) checkPassword(r *http.Request, hash, password string) (bool, error) {
	select {
	case h.checks <- struct{}{}:
	case <-r.Context().Done():
		return false, r.Context().Err()
	case <-time.After(10 * time.Second):
		return false, errBusy
	}
	defer func() { <-h.checks }()
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil, nil
}

func (h *Handler) refuseWhileLimited(w http.ResponseWriter, key string) bool {
	wait := h.loginLimit.begin(key)
	if wait <= 0 {
		return false
	}
	seconds := int((wait + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, http.StatusTooManyRequests, fmt.Sprintf("Too many failed attempts. Try again in %d seconds.", seconds))
	return true
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// fromLocalProxy reports whether the TCP peer is loopback (Caddy on the same
// machine). Proxy headers are believed only when this is true.
func fromLocalProxy(r *http.Request) bool {
	ip := net.ParseIP(remoteIP(r))
	return ip != nil && ip.IsLoopback()
}

// clientIP returns the real client address for the login limiter and audit log.
func clientIP(r *http.Request) string {
	if fromLocalProxy(r) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	return remoteIP(r)
}

// isSecureOrLocal reports whether the request arrived over HTTPS (directly or
// through Caddy on loopback) or directly from 127.0.0.1 / ::1.
func isSecureOrLocal(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !fromLocalProxy(r) {
		return false
	}
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if proto != "" {
		return strings.EqualFold(proto, "https")
	}
	return r.Header.Get("X-Forwarded-For") == ""
}

func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	auditHandled(w)
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}

	ip := clientIP(r)
	if h.refuseWhileLimited(w, ip) {
		return
	}

	user, hash, err := store.FindForLogin(h.db, req.Username)
	found := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Error("find user", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	if !found {
		hash = dummyHash()
	}
	right, err := h.checkPassword(r, hash, req.Password)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The server is busy. Try again in a moment.")
		return
	}
	if !found || !right || user.Disabled {
		if found && right {
			h.writeAudit(store.AuditEntry{User: user.Username, IP: ip, Action: "login", Status: "refused", Detail: "account is disabled"})
		} else {
			h.writeAudit(store.AuditEntry{IP: ip, Action: "login", Status: "refused", Detail: "wrong user name or password"})
		}
		writeError(w, http.StatusUnauthorized, "Wrong user name or password.")
		return
	}

	token, err := store.CreateSession(h.db, user.ID, ip, r.UserAgent(), h.now())
	if err != nil {
		slog.Error("create session", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	h.loginLimit.reset(ip)
	setSessionCookie(w, token, int(store.SessionLifetime.Seconds()))
	h.writeAudit(store.AuditEntry{User: user.Username, IP: ip, Action: "login", Status: "ok"})
	writeJSON(w, http.StatusOK, user)
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	auditHandled(w)
	if err := store.DeleteSession(h.db, sessionToken(r)); err != nil {
		slog.Error("delete session", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return
	}
	if u, ok := userFromContext(r); ok {
		h.writeAudit(store.AuditEntry{User: u.Username, IP: clientIP(r), Action: "logout", Status: "ok"})
	}
	setSessionCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Log in first.")
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// confirmPassword re-checks the logged-in user's password before sensitive
// actions (token, kubeconfig, worker script, uninstall, own password change).
// Answers 403 (not 401) on mismatch so the browser keeps the session open.
func (h *Handler) confirmPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	me, ok := userFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Log in first.")
		return false
	}
	key := "user:" + strconv.FormatInt(me.ID, 10)
	if h.refuseWhileLimited(w, key) {
		return false
	}
	hash, err := store.PasswordHash(h.db, me.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "Log in first.")
		return false
	}
	if err != nil {
		slog.Error("read password hash", "err", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
		return false
	}
	right, err := h.checkPassword(r, hash, password)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The server is busy. Try again in a moment.")
		return false
	}
	if !right {
		writeError(w, http.StatusForbidden, "Wrong password.")
		return false
	}
	h.loginLimit.reset(key)
	return true
}
