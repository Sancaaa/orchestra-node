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

func (e *testEnv) loginRaw(username, password, code string) (*httptest.ResponseRecorder, *http.Cookie) {
	e.t.Helper()
	payload := map[string]string{
		"username": username,
		"password": password,
	}
	if code != "" {
		payload["code"] = code
	}
	rec := e.do(http.MethodPost, "/api/login", nil, payload, true)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return rec, c
		}
	}
	return rec, nil
}

// login completes the mandatory two-step password + TOTP flow (handling both
// first-time enrollment and subsequent 2FA logins). When a user is already
// enrolled, it advances the test clock by one 30s TOTP step so repeated helper
// logins in the same test do not trip replay protection.
func (e *testEnv) login(username, password string) (*httptest.ResponseRecorder, *http.Cookie) {
	e.t.Helper()
	rec, cookie := e.loginRaw(username, password, "")
	if rec.Code != http.StatusOK || cookie != nil {
		return rec, cookie
	}
	var step1 struct {
		TOTPSetup    bool   `json:"totp_setup"`
		TOTPRequired bool   `json:"totp_required"`
		Secret       string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &step1); err != nil {
		e.t.Fatalf("decode login step 1: %v (%s)", err, rec.Body.String())
	}
	var secret string
	switch {
	case step1.TOTPSetup:
		secret = step1.Secret
	case step1.TOTPRequired:
		u, err := store.GetUserByName(e.db, username)
		if err != nil {
			e.t.Fatal(err)
		}
		sec, _, err := store.TOTPSecret(e.db, u.ID)
		if err != nil {
			e.t.Fatal(err)
		}
		secret = sec
		e.current = e.current.Add(30 * time.Second)
	default:
		return rec, nil
	}
	code, err := store.TOTPCode(secret, e.current)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.loginRaw(username, password, code)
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

func TestMandatoryTOTPSetupLoginAndReplayProtection(t *testing.T) {
	env := newTestEnv(t)
	alice, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}

	// Wrong password must NEVER leak totp_setup or totp_required.
	badRec, _ := env.loginRaw("alice", "wrong password", "")
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password: got %d, want 401", badRec.Code)
	}
	if strings.Contains(badRec.Body.String(), "totp_") || strings.Contains(badRec.Body.String(), "secret") {
		t.Fatalf("wrong password leaked TOTP state: %s", badRec.Body.String())
	}

	// First-time enrollment prompt: 200 OK, no cookie, Cache-Control: no-store,
	// returns stable secret + otpauth URI, and does NOT count against rate limiter.
	var secret string
	for i := 0; i < 5; i++ {
		rec, cookie := env.loginRaw("alice", testPass, "")
		if rec.Code != http.StatusOK || cookie != nil {
			t.Fatalf("setup prompt #%d: status=%d cookie=%v body=%s", i+1, rec.Code, cookie, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("setup prompt Cache-Control = %q, want no-store", got)
		}
		var body struct {
			TOTPSetup  bool   `json:"totp_setup"`
			Secret     string `json:"secret"`
			OTPAuthURI string `json:"otpauth_uri"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.TOTPSetup || body.Secret == "" {
			t.Fatalf("expected totp_setup + secret, got %s", rec.Body.String())
		}
		wantURI := store.TOTPURI(store.TOTPIssuer, "alice", body.Secret)
		if body.OTPAuthURI != wantURI {
			t.Fatalf("otpauth_uri = %q, want %q", body.OTPAuthURI, wantURI)
		}
		if secret == "" {
			secret = body.Secret
		} else if body.Secret != secret {
			t.Fatalf("pending secret rotated mid-setup: got %q, want %q", body.Secret, secret)
		}
	}

	// Invalid code during setup is refused (401) and leaves TOTP disabled.
	wrongCodeRec, wrongCookie := env.loginRaw("alice", testPass, "000000")
	if wrongCodeRec.Code != http.StatusUnauthorized || wrongCookie != nil {
		t.Fatalf("bad setup code: status=%d cookie=%v", wrongCodeRec.Code, wrongCookie)
	}
	if u, err := store.GetUser(env.db, alice.ID); err != nil || u.TOTPEnabled {
		t.Fatalf("user should remain unenrolled after bad code: %+v err=%v", u, err)
	}

	// Valid code during setup enables TOTP and issues session cookie.
	setupCode, err := store.TOTPCode(secret, env.current)
	if err != nil {
		t.Fatal(err)
	}
	okRec, cookie := env.loginRaw("alice", testPass, setupCode)
	if okRec.Code != http.StatusOK || cookie == nil {
		t.Fatalf("valid setup code: status=%d cookie=%v body=%s", okRec.Code, cookie, okRec.Body.String())
	}
	if strings.Contains(okRec.Body.String(), secret) || !strings.Contains(okRec.Body.String(), `"totp_enabled":true`) {
		t.Fatalf("unexpected setup login body: %s", okRec.Body.String())
	}

	// GET /api/users and GET /api/me never expose totp_secret.
	for _, path := range []string{"/api/me", "/api/users"} {
		r := env.do(http.MethodGet, path, cookie, nil, true)
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, r.Code)
		}
		if strings.Contains(r.Body.String(), secret) || strings.Contains(r.Body.String(), "totp_secret") {
			t.Fatalf("GET %s leaked TOTP secret: %s", path, r.Body.String())
		}
	}

	// Wrong password on enrolled user still never leaks totp_required.
	badRec2, _ := env.loginRaw("alice", "wrong password", "")
	if badRec2.Code != http.StatusUnauthorized || strings.Contains(badRec2.Body.String(), "totp_required") {
		t.Fatalf("wrong password on enrolled user: status=%d body=%s", badRec2.Code, badRec2.Body.String())
	}

	// Enrolled user login without code returns totp_required, no cookie, no rate-limit failure.
	for i := 0; i < 5; i++ {
		reqRec, reqCookie := env.loginRaw("alice", testPass, "")
		if reqRec.Code != http.StatusOK || reqCookie != nil {
			t.Fatalf("totp_required prompt #%d: status=%d cookie=%v", i+1, reqRec.Code, reqCookie)
		}
		if got := reqRec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("totp_required Cache-Control = %q, want no-store", got)
		}
		var body struct {
			TOTPRequired bool   `json:"totp_required"`
			Secret       string `json:"secret"`
		}
		if err := json.Unmarshal(reqRec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !body.TOTPRequired || body.Secret != "" {
			t.Fatalf("unexpected totp_required body: %s", reqRec.Body.String())
		}
	}

	// Replaying the setup code within the same 30s window is refused.
	replayRec, replayCookie := env.loginRaw("alice", testPass, setupCode)
	if replayRec.Code != http.StatusUnauthorized || replayCookie != nil {
		t.Fatalf("replayed setup code: status=%d cookie=%v", replayRec.Code, replayCookie)
	}

	// Advancing one 30s step allows a fresh code once, and rejects immediate replay.
	env.current = env.current.Add(30 * time.Second)
	nextCode, err := store.TOTPCode(secret, env.current)
	if err != nil {
		t.Fatal(err)
	}
	login2Rec, cookie2 := env.loginRaw("alice", testPass, nextCode)
	if login2Rec.Code != http.StatusOK || cookie2 == nil {
		t.Fatalf("fresh 2FA login: status=%d cookie=%v body=%s", login2Rec.Code, cookie2, login2Rec.Body.String())
	}
	replay2Rec, replay2Cookie := env.loginRaw("alice", testPass, nextCode)
	if replay2Rec.Code != http.StatusUnauthorized || replay2Cookie != nil {
		t.Fatalf("replayed 2FA code: status=%d cookie=%v", replay2Rec.Code, replay2Cookie)
	}

	// Audit log must never contain the TOTP secret or any submitted code.
	auditRec := env.do(http.MethodGet, "/api/audit?limit=100", cookie2, nil, true)
	auditBody := auditRec.Body.String()
	for _, forbidden := range []string{secret, setupCode, nextCode, "000000"} {
		if strings.Contains(auditBody, forbidden) {
			t.Fatalf("audit log leaked %q:\n%s", forbidden, auditBody)
		}
	}
}

func TestTOTPWrongCodeRateLimit(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	// Complete initial enrollment.
	rec, cookie := env.login("alice", testPass)
	if rec.Code != http.StatusOK || cookie == nil {
		t.Fatalf("initial enrollment failed: %d", rec.Code)
	}
	alice, _ := store.GetUserByName(env.db, "alice")
	secret, _, _ := store.TOTPSecret(env.db, alice.ID)

	// 4 invalid OTP codes trigger exponential rate limit (1s delay on 5th attempt).
	for i := 1; i <= 4; i++ {
		r, _ := env.loginRaw("alice", testPass, "999999")
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("bad code #%d: got %d, want 401", i, r.Code)
		}
	}
	limited, _ := env.loginRaw("alice", testPass, "999999")
	if limited.Code != http.StatusTooManyRequests || limited.Header().Get("Retry-After") != "1" {
		t.Fatalf("after 4 bad codes: status=%d Retry-After=%q, want 429/1", limited.Code, limited.Header().Get("Retry-After"))
	}

	// After waiting out the penalty, step 1 (code=="") + immediate step 2 (valid code)
	// must both succeed without re-triggering 429.
	env.current = env.current.Add(30 * time.Second)
	prompt, _ := env.loginRaw("alice", testPass, "")
	if prompt.Code != http.StatusOK {
		t.Fatalf("prompt after wait: got %d, want 200", prompt.Code)
	}
	validCode, _ := store.TOTPCode(secret, env.current)
	okRec, okCookie := env.loginRaw("alice", testPass, validCode)
	if okRec.Code != http.StatusOK || okCookie == nil {
		t.Fatalf("valid code after wait: status=%d cookie=%v body=%s", okRec.Code, okCookie, okRec.Body.String())
	}
}

func TestAdminAndSelfTOTPReset(t *testing.T) {
	env := newTestEnv(t)
	admin, adminCookie := env.createUser("alice", store.RoleAdmin)
	bob, err := store.CreateUser(env.db, "bob", testPass, store.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}

	// Admin cannot reset own TOTP via /api/users/{id}/totp-reset.
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/totp-reset", admin.ID), adminCookie, nil, true); rec.Code != http.StatusConflict {
		t.Fatalf("self admin totp-reset: got %d, want 409", rec.Code)
	}

	// Bob enrolls and gets two sessions.
	_, bobCookie1 := env.login("bob", testPass)
	_, bobCookie2 := env.login("bob", testPass)
	oldSecret, enabled, err := store.TOTPSecret(env.db, bob.ID)
	if err != nil || !enabled || oldSecret == "" {
		t.Fatalf("bob TOTP state: sec=%q enabled=%v err=%v", oldSecret, enabled, err)
	}

	// Admin resets bob's TOTP -> all bob's sessions end immediately and next login prompts setup.
	if rec := env.do(http.MethodPost, fmt.Sprintf("/api/users/%d/totp-reset", bob.ID), adminCookie, nil, true); rec.Code != http.StatusNoContent {
		t.Fatalf("admin reset bob TOTP: got %d (%s)", rec.Code, rec.Body.String())
	}
	for i, c := range []*http.Cookie{bobCookie1, bobCookie2} {
		if rec := env.do(http.MethodGet, "/api/me", c, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("bob session %d after admin reset: got %d, want 401", i+1, rec.Code)
		}
	}

	setupRec, _ := env.loginRaw("bob", testPass, "")
	var setupBody struct {
		TOTPSetup bool   `json:"totp_setup"`
		Secret    string `json:"secret"`
	}
	if err := json.Unmarshal(setupRec.Body.Bytes(), &setupBody); err != nil {
		t.Fatal(err)
	}
	if !setupBody.TOTPSetup || setupBody.Secret == "" || setupBody.Secret == oldSecret {
		t.Fatalf("expected new totp_setup after admin reset, got %s", setupRec.Body.String())
	}

	// Bob re-enrolls with the new secret and opens a second session.
	code1, _ := store.TOTPCode(setupBody.Secret, env.current)
	_, bobSession1 := env.loginRaw("bob", testPass, code1)
	if bobSession1 == nil {
		t.Fatal("bob re-enrollment failed")
	}
	_, bobSession2 := env.login("bob", testPass)
	if bobSession2 == nil {
		t.Fatal("bob second login failed")
	}
	usedCode, _ := store.TOTPCode(setupBody.Secret, env.current)

	// Self-service reset rejects wrong password, wrong code, and replayed code (all 403, session stays open).
	if rec := env.do(http.MethodPost, "/api/me/totp/reset", bobSession1, map[string]string{
		"password": "wrong password", "code": usedCode,
	}, true); rec.Code != http.StatusForbidden {
		t.Fatalf("self reset wrong password: got %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/me/totp/reset", bobSession1, map[string]string{
		"password": testPass, "code": "000000",
	}, true); rec.Code != http.StatusForbidden {
		t.Fatalf("self reset wrong code: got %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/me/totp/reset", bobSession1, map[string]string{
		"password": testPass, "code": usedCode,
	}, true); rec.Code != http.StatusForbidden {
		t.Fatalf("self reset replayed code: got %d, want 403", rec.Code)
	}
	// Session is still valid after 403 rejections.
	if rec := env.do(http.MethodGet, "/api/me", bobSession1, nil, true); rec.Code != http.StatusOK {
		t.Fatalf("session should stay open after 403: got %d", rec.Code)
	}

	// Fresh code + right password succeeds: 204, clears cookie, ends all own sessions, forces re-enrollment.
	env.current = env.current.Add(30 * time.Second)
	freshCode, _ := store.TOTPCode(setupBody.Secret, env.current)
	resetRec := env.do(http.MethodPost, "/api/me/totp/reset", bobSession1, map[string]string{
		"password": testPass, "code": freshCode,
	}, true)
	if resetRec.Code != http.StatusNoContent {
		t.Fatalf("self reset valid: got %d (%s)", resetRec.Code, resetRec.Body.String())
	}
	clearedCookie := false
	for _, c := range resetRec.Result().Cookies() {
		if c.Name == sessionCookie && c.MaxAge < 0 {
			clearedCookie = true
		}
	}
	if !clearedCookie {
		t.Fatal("self reset did not clear session cookie")
	}
	for i, c := range []*http.Cookie{bobSession1, bobSession2} {
		if rec := env.do(http.MethodGet, "/api/me", c, nil, true); rec.Code != http.StatusUnauthorized {
			t.Errorf("bob session %d after self reset: got %d, want 401", i+1, rec.Code)
		}
	}
	reEnrollRec, _ := env.loginRaw("bob", testPass, "")
	if reEnrollRec.Code != http.StatusOK || !strings.Contains(reEnrollRec.Body.String(), `"totp_setup":true`) {
		t.Fatalf("expected totp_setup after self reset: status=%d body=%s", reEnrollRec.Code, reEnrollRec.Body.String())
	}
}
