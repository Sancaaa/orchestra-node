package web

import (
	"errors"
	"net/http"
	"strconv"

	"orchestra-node/internal/store"
)

// confirmPassword re-checks the logged-in user's password before sensitive
// actions (token, kubeconfig, worker script, uninstall). Answers 403 (not 401)
// on mismatch so the browser keeps the session open. It stays orchestra-node's
// own: the kit's handlers check passwords their own way (OD-40).
func (s *Server) confirmPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	me, ok := userFromContext(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "Log in first.")
		return false
	}
	// The same limiter and key as changePassword in profile.go, so guessing here
	// and guessing there share one budget.
	key := "user:" + strconv.FormatInt(me.ID, 10)
	if refuseWhileLimited(w, s.loginLimit, key) {
		return false
	}
	hash, err := store.PasswordHash(s.db, me.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "Log in first.")
		return false
	}
	if err != nil {
		serverError(w, "read the password hash", err)
		return false
	}
	right, err := s.checkPassword(r, hash, password)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The server is busy. Try again in a moment.")
		return false
	}
	if !right {
		writeError(w, http.StatusForbidden, "Wrong password.")
		return false
	}
	s.loginLimit.reset(key)
	return true
}
