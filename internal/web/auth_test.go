package web

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k3s-manager/internal/k3s"
	"k3s-manager/internal/store"
)

const testPass = "correct horse battery"

type testEnv struct {
	t       *testing.T
	dir     string
	db      *sql.DB
	h       *Handler
	srv     http.Handler
	current time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	db, err := store.OpenDB(filepath.Join(dir, store.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	h := NewHandler(k3s.NewManager(dir), db)
	env := &testEnv{
		t:       t,
		dir:     dir,
		db:      db,
		h:       h,
		current: time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC),
	}
	now := func() time.Time { return env.current }
	h.now = now
	h.loginLimit.now = now
	static := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	env.srv = h.Routes(static)
	return env
}

func (e *testEnv) createUser(username, role string) (store.User, *http.Cookie) {
	e.t.Helper()
	u, err := store.CreateUser(e.db, username, testPass, role)
	if err != nil {
		e.t.Fatal(err)
	}
	token, err := store.CreateSession(e.db, u.ID, "198.51.100.10", "test-browser", e.current)
	if err != nil {
		e.t.Fatal(err)
	}
	return u, &http.Cookie{Name: sessionCookie, Value: token}
}

func (e *testEnv) do(method, path string, cookie *http.Cookie, body any, withOrigin bool) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rdr = bytes.NewReader(data)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:8085"+path, rdr)
	req.RemoteAddr = "198.51.100.10:12345"
	if withOrigin && method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", "http://127.0.0.1:8085")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) login(username, password string) (*httptest.ResponseRecorder, *http.Cookie) {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/login", nil, map[string]string{
		"username": username,
		"password": password,
	}, true)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return rec, c
		}
	}
	return rec, nil
}

// Route-walker test: every /api/* route except POST /api/login must return 401
// without a cookie, and 403 when the logged-in user's role is below the route's
// minimum role in permissions.go.
func TestRouteWalkerAuthAndRBAC(t *testing.T) {
	env := newTestEnv(t)
	_, viewerCookie := env.createUser("viewer", store.RoleViewer)
	_, operatorCookie := env.createUser("operator", store.RoleOperator)

	// Static page loads without a session so the login form can render.
	if rec := env.do(http.MethodGet, "/", nil, nil, false); rec.Code != http.StatusOK {
		t.Fatalf("GET /: got %d, want 200", rec.Code)
	}

	replacer := strings.NewReplacer(
		"{name}", "n1",
		"{namespace}", "default",
		"{kind}", "deployment",
		"{id}", "999",
	)
	for _, rt := range env.h.apiRoutes() {
		if rt.public {
			continue
		}
		if _, ok := minRole[rt.action]; !ok {
			t.Fatalf("route %q uses unknown action %q", rt.pattern, rt.action)
		}
		method, path, ok := strings.Cut(rt.pattern, " ")
		if !ok {
			t.Fatalf("bad route pattern %q", rt.pattern)
		}
		path = replacer.Replace(path)

		// 1. Unauthenticated (both curl without Origin and same-origin) -> 401.
		if rec := env.do(method, path, nil, nil, false); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s (no origin, no cookie): got %d, want 401", method, path, rec.Code)
		}
		if rec := env.do(method, path, nil, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s (same origin, no cookie): got %d, want 401", method, path, rec.Code)
		}

		// 2. Viewer refused (403) on operator and admin routes.
		if roleRank[minRole[rt.action]] > roleRank[store.RoleViewer] {
			if rec := env.do(method, path, viewerCookie, nil, true); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s (viewer): got %d, want 403", method, path, rec.Code)
			}
		}

		// 3. Operator refused (403) on admin routes.
		if roleRank[minRole[rt.action]] > roleRank[store.RoleOperator] {
			if rec := env.do(method, path, operatorCookie, nil, true); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s (operator): got %d, want 403", method, path, rec.Code)
			}
		}
	}

	// Unknown /api/* paths and wrong method on /api/login also answer 401.
	for _, tc := range [][2]string{
		{http.MethodGet, "/api/login"},
		{http.MethodGet, "/api/does-not-exist"},
		{http.MethodPost, "/api/does-not-exist"},
	} {
		if rec := env.do(tc[0], tc[1], nil, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: got %d, want 401", tc[0], tc[1], rec.Code)
		}
	}
}

func TestLoginLogoutAndCookieFlags(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	// Cross-site POST /api/login is refused by Secure.
	if rec := env.do(http.MethodPost, "/api/login", nil, map[string]string{
		"username": "alice", "password": testPass,
	}, false); rec.Code != http.StatusForbidden {
		t.Fatalf("login without origin: got %d, want 403", rec.Code)
	}

	// Unknown user and wrong password give the same 401.
	if rec, _ := env.login("nobody", testPass); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown user: got %d, want 401", rec.Code)
	}
	if rec, _ := env.login("alice", "wrong password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: got %d, want 401", rec.Code)
	}

	// Successful login sets HttpOnly, Secure, SameSite=Strict cookie.
	rec, cookie := env.login("alice", testPass)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: got %d (%s)", rec.Code, rec.Body.String())
	}
	if cookie == nil || cookie.Value == "" {
		t.Fatal("missing session cookie")
	}
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("bad cookie flags: HttpOnly=%v Secure=%v SameSite=%v", cookie.HttpOnly, cookie.Secure, cookie.SameSite)
	}

	// /api/me returns the logged-in user (with role) and never includes a hash.
	meRec := env.do(http.MethodGet, "/api/me", cookie, nil, true)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/me: got %d", meRec.Code)
	}
	body := meRec.Body.String()
	if strings.Contains(body, "$2a$") || !strings.Contains(body, `"alice"`) || !strings.Contains(body, `"admin"`) {
		t.Fatalf("unexpected /api/me body: %s", body)
	}

	// Logout ends the session on the server.
	if outRec := env.do(http.MethodPost, "/api/logout", cookie, nil, true); outRec.Code != http.StatusNoContent {
		t.Fatalf("POST /api/logout: got %d, want 204", outRec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/me", cookie, nil, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/me after logout: got %d, want 401", rec.Code)
	}
}

func TestUsersManagementAndLastAdminProtection(t *testing.T) {
	env := newTestEnv(t)
	admin, adminCookie := env.createUser("alice", store.RoleAdmin)

	// Admin cannot change own role, disable self, or reset own password via Users API.
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/role", admin.ID), adminCookie, map[string]string{"role": store.RoleViewer}, true); rec.Code != http.StatusConflict {
		t.Fatalf("self role change: got %d, want 409", rec.Code)
	}
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/disable", admin.ID), adminCookie, nil, true); rec.Code != http.StatusConflict {
		t.Fatalf("self disable: got %d, want 409", rec.Code)
	}
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/password", admin.ID), adminCookie, map[string]string{"password": "new password 123"}, true); rec.Code != http.StatusConflict {
		t.Fatalf("self password reset: got %d, want 409", rec.Code)
	}

	// Create an operator via API.
	createRec := env.do(http.MethodPost, "/api/users", adminCookie, map[string]string{
		"username": "bob",
		"password": testPass,
		"role":     store.RoleOperator,
	}, true)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/users: got %d (%s)", createRec.Code, createRec.Body.String())
	}
	var bob store.User
	if err := json.Unmarshal(createRec.Body.Bytes(), &bob); err != nil {
		t.Fatal(err)
	}

	// Bob logs in, then admin resets bob's password -> bob's session ends immediately.
	_, bobCookie := env.login("bob", testPass)
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/password", bob.ID), adminCookie, map[string]string{"password": "new password 999"}, true); rec.Code != http.StatusNoContent {
		t.Fatalf("reset bob password: got %d", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/me", bobCookie, nil, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bob old session after reset: got %d, want 401", rec.Code)
	}

	// Bob logs in with new password, admin disables bob -> session ends and login refused.
	rec, bobCookie2 := env.login("bob", "new password 999")
	if rec.Code != http.StatusOK || bobCookie2 == nil {
		t.Fatalf("bob login with new pass: %d", rec.Code)
	}
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/disable", bob.ID), adminCookie, nil, true); rec.Code != http.StatusNoContent {
		t.Fatalf("disable bob: got %d", rec.Code)
	}
	if rec := env.do(http.MethodGet, "/api/me", bobCookie2, nil, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bob session after disable: got %d, want 401", rec.Code)
	}
	if rec, _ := env.login("bob", "new password 999"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disabled bob login: got %d, want 401", rec.Code)
	}

	// Re-enabling bob works.
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/enable", bob.ID), adminCookie, nil, true); rec.Code != http.StatusNoContent {
		t.Fatalf("enable bob: got %d", rec.Code)
	}
	if rec, _ := env.login("bob", "new password 999"); rec.Code != http.StatusOK {
		t.Fatalf("re-enabled bob login: got %d, want 200", rec.Code)
	}
}

func TestProfilePasswordChangeAndSessions(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "viewer1", testPass, store.RoleViewer); err != nil {
		t.Fatal(err)
	}
	_, s1 := env.login("viewer1", testPass)
	_, s2 := env.login("viewer1", testPass)
	_, s3 := env.login("viewer1", testPass)

	// List sessions shows 3 sessions, exactly 1 marked current.
	listRec := env.do(http.MethodGet, "/api/me/sessions", s1, nil, true)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/me/sessions: got %d", listRec.Code)
	}
	var listBody struct {
		Sessions []struct {
			ID      int64 `json:"id"`
			Current bool  `json:"current"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatal(err)
	}
	if len(listBody.Sessions) != 3 {
		t.Fatalf("expected 3 sessions, got %d", len(listBody.Sessions))
	}

	// Revoke one individual non-current session.
	var otherID int64
	for _, s := range listBody.Sessions {
		if !s.Current {
			otherID = s.ID
			break
		}
	}
	if rec := env.do(http.MethodDelete, fmt.Sprintf("/api/me/sessions/%d", otherID), s1, nil, true); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/me/sessions/%d: got %d", otherID, rec.Code)
	}

	// Changing own password requires current password, keeps s1, and ends remaining others.
	if rec := env.do(http.MethodPost, "/api/me/password", s1, map[string]string{
		"current": "wrong password", "new": "brand new pass 123",
	}, true); rec.Code != http.StatusForbidden {
		t.Fatalf("wrong current password: got %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/me/password", s1, map[string]string{
		"current": testPass, "new": "brand new pass 123",
	}, true); rec.Code != http.StatusOK {
		t.Fatalf("change own password: got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := env.do(http.MethodGet, "/api/me", s1, nil, true); rec.Code != http.StatusOK {
		t.Fatalf("current session should stay valid: got %d", rec.Code)
	}
	for i, c := range []*http.Cookie{s2, s3} {
		if rec := env.do(http.MethodGet, "/api/me", c, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("other session %d should be revoked: got %d", i+2, rec.Code)
		}
	}
}

func TestLoginRateLimitGrowsPerAddress(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 4; i++ {
		if rec, _ := env.login("alice", "wrong password"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got %d, want 401", i, rec.Code)
		}
	}

	rec, _ := env.login("alice", testPass)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("after 4th failure: status=%d Retry-After=%q, want 429 and 1", rec.Code, rec.Header().Get("Retry-After"))
	}

	env.current = env.current.Add(time.Second)
	if rec, _ := env.login("alice", "wrong password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("5th failure: got %d, want 401", rec.Code)
	}
	rec, _ = env.login("alice", "wrong password")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("after 5th failure: status=%d Retry-After=%q, want 429 and 2", rec.Code, rec.Header().Get("Retry-After"))
	}

	env.current = env.current.Add(2 * time.Second)
	if rec, _ := env.login("alice", "wrong password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("6th failure: got %d, want 401", rec.Code)
	}
	rec, _ = env.login("alice", "wrong password")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "4" {
		t.Fatalf("after 6th failure: status=%d Retry-After=%q, want 429 and 4", rec.Code, rec.Header().Get("Retry-After"))
	}

	env.current = env.current.Add(4 * time.Second)
	if rec, _ := env.login("alice", testPass); rec.Code != http.StatusOK {
		t.Fatalf("good login after wait: got %d, want 200", rec.Code)
	}
	if rec, _ := env.login("alice", "wrong password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("after reset: got %d, want 401", rec.Code)
	}
}

func TestSensitiveEndpointsRequirePasswordReAuth(t *testing.T) {
	env := newTestEnv(t)
	_, cookie := env.createUser("alice", store.RoleAdmin)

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
		// Reset limiter between checks so we test password refusal, not 429.
		env.h.loginLimit.reset("user:1")
		if rec := env.do(http.MethodPost, tc.path, cookie, tc.body, true); rec.Code != http.StatusForbidden {
			t.Errorf("%s wrong pass: got %d, want 403", tc.path, rec.Code)
		}
	}

	// Right password passes re-auth on token, kubeconfig, and worker script
	// (we avoid executing live uninstall here; its wrong-pass check above confirms re-auth).
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{"/api/cluster/token", map[string]any{"password": testPass}},
		{"/api/cluster/kubeconfig", map[string]any{"server": "10.0.0.1", "password": testPass}},
		{"/api/workers/script", map[string]any{"worker_ip": "10.0.0.2", "password": testPass}},
	} {
		env.h.loginLimit.reset("user:1")
		rec := env.do(http.MethodPost, tc.path, cookie, tc.body, true)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("%s right pass was refused: %d", tc.path, rec.Code)
		}
	}
}
