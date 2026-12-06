package web

import (
	"net/http"
	"strconv"
	"testing"

	"orchestra-node/internal/store"
)

// The sensitive endpoints ask for the logged-in person's password again
// (confirmPassword): a stolen session alone must not be enough to read the join
// token, the kubeconfig or a worker script, or to uninstall k3s.
func TestSensitiveEndpointsRequirePasswordReAuth(t *testing.T) {
	a := newTestApp(t)
	alice, cookie := a.user("alice", store.RoleAdmin)
	limiterKey := "user:" + strconv.FormatInt(alice.ID, 10)

	// Wrong password returns 403 (not 401, so the browser stays logged in).
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/cluster/token", map[string]any{"password": "wrong password"}},
		{"/api/cluster/kubeconfig", map[string]any{"server": "10.0.0.1", "password": "wrong password"}},
		{"/api/workers/script", map[string]any{"worker_ip": "10.0.0.2", "password": "wrong password"}},
		{"/api/cluster/uninstall", map[string]any{"password": "wrong password"}},
	} {
		// Reset the limiter between checks so we test the password refusal, not a 429.
		a.s.loginLimit.reset(limiterKey)
		rec := a.do(http.MethodPost, tc.path, cookie, tc.body)
		want(t, rec, http.StatusForbidden)
		if !a.has("POST "+tc.path, store.ResultRefused) {
			t.Errorf("%s: the refusal is not in History", tc.path)
		}
	}

	// The right password passes the re-authentication on token, kubeconfig and
	// worker script (uninstall is not run here: its wrong-password refusal above
	// shows that it asks). What these answer after that depends on the machine, so
	// the test only checks that they are not the refusals of the password check.
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/cluster/token", map[string]any{"password": testPassword}},
		{"/api/cluster/kubeconfig", map[string]any{"server": "10.0.0.1", "password": testPassword}},
		{"/api/workers/script", map[string]any{"worker_ip": "10.0.0.2", "password": testPassword}},
	} {
		a.s.loginLimit.reset(limiterKey)
		rec := a.do(http.MethodPost, tc.path, cookie, tc.body)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("%s right password was refused: %d", tc.path, rec.Code)
		}
	}
}

// Guessing the password on a sensitive endpoint shares the budget of the Profile
// page (the key "user:<id>"), so a stolen session cannot guess it there either.
func TestPasswordReAuthIsRateLimited(t *testing.T) {
	a := newTestApp(t)
	_, cookie := a.user("alice", store.RoleAdmin)
	body := map[string]any{"password": "wrong password"}

	// Three wrong guesses are free, the fourth is still answered, then the wait starts.
	for i := 1; i <= 4; i++ {
		want(t, a.do(http.MethodPost, "/api/cluster/token", cookie, body), http.StatusForbidden)
	}
	rec := a.do(http.MethodPost, "/api/cluster/token", cookie, body)
	want(t, rec, http.StatusTooManyRequests)
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
}
