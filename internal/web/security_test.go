package web

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"k3s-manager/internal/store"
)

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		name   string
		method string
		header map[string]string
		tls    bool
		want   bool
	}{
		{"page loads itself", "GET", nil, false, true},
		{"fetch from our page", "POST", map[string]string{"Origin": "http://10.0.0.5:8080", "Sec-Fetch-Site": "same-origin"}, false, true},
		{"post without origin", "POST", nil, false, false},
		{"post from another site", "POST", map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"}, false, false},
		{"post, origin of another site, no fetch metadata", "POST", map[string]string{"Origin": "http://evil.example"}, false, false},
		{"delete from another port", "DELETE", map[string]string{"Origin": "http://10.0.0.5:9999"}, false, false},
		// Reading is allowed (a link from a chat must open the page); only changing is guarded.
		{"get from another site", "GET", map[string]string{"Sec-Fetch-Site": "cross-site"}, false, true},
		{"post, same origin header but marked cross-site", "POST", map[string]string{"Origin": "http://10.0.0.5:8080", "Sec-Fetch-Site": "cross-site"}, false, false},
		// Scheme checks: http vs https must match.
		{"https origin against plain http", "POST", map[string]string{"Origin": "https://10.0.0.5:8080", "Sec-Fetch-Site": "same-origin"}, false, false},
		{"http origin against direct tls", "POST", map[string]string{"Origin": "http://10.0.0.5:8080", "Sec-Fetch-Site": "same-origin"}, true, false},
		{"https origin against direct tls", "POST", map[string]string{"Origin": "https://10.0.0.5:8080", "Sec-Fetch-Site": "same-origin"}, true, true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "http://10.0.0.5:8080/api/x", nil)
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		if got := sameOrigin(r); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSecureSetsSecurityHeadersAndAPINoStore(t *testing.T) {
	handler := Secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Static page gets CSP, nosniff, Referrer-Policy, Permissions-Policy, without no-store.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("no Content-Security-Policy header")
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := rec.Header().Get("Permissions-Policy"); got != "camera=(), microphone=(), geolocation=()" {
		t.Fatalf("Permissions-Policy = %q, want camera=(), microphone=(), geolocation=()", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "" {
		t.Fatalf("static route Cache-Control = %q, want empty", got)
	}

	// API routes (authenticated, unauthenticated 401, and login) must all set Cache-Control: no-store.
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	loginRec, cookie := env.login("alice", testPass)
	if got := loginRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST /api/login Cache-Control = %q, want no-store", got)
	}

	for _, tc := range []struct {
		method string
		path   string
		cookie *http.Cookie
		body   any
	}{
		{http.MethodGet, "/api/me", nil, nil},
		{http.MethodGet, "/api/me", cookie, nil},
		{http.MethodGet, "/api/audit", cookie, nil},
		{http.MethodGet, "/api/configmaps/default/app", cookie, nil},
		{http.MethodPost, "/api/cluster/token", cookie, map[string]string{"password": testPass}},
		{http.MethodPost, "/api/cluster/kubeconfig", cookie, map[string]string{"server": "10.0.0.1", "password": testPass}},
		{http.MethodPost, "/api/workers/script", cookie, map[string]any{"worker_ip": "10.0.0.2", "password": testPass}},
	} {
		r := env.do(tc.method, tc.path, tc.cookie, tc.body, true)
		if got := r.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s %s (authed=%v): Cache-Control = %q, want no-store", tc.method, tc.path, tc.cookie != nil, got)
		}
		if got := r.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s %s: Referrer-Policy = %q, want no-referrer", tc.method, tc.path, got)
		}
		if got := r.Header().Get("Permissions-Policy"); got != "camera=(), microphone=(), geolocation=()" {
			t.Errorf("%s %s: Permissions-Policy = %q", tc.method, tc.path, got)
		}
	}
}

func TestBehindCaddyClientIPAndOrigin(t *testing.T) {
	// X-Forwarded-For is believed only from loopback (Caddy).
	r := httptest.NewRequest("POST", "http://k3s.example.com/api/login", nil)
	r.RemoteAddr = "127.0.0.1:43210"
	r.Header.Set("X-Forwarded-For", "198.51.100.2, 203.0.113.5")
	if got := clientIP(r); got != "203.0.113.5" {
		t.Fatalf("clientIP behind loopback = %q, want 203.0.113.5", got)
	}

	// From a non-loopback peer, X-Forwarded-For is ignored.
	r2 := httptest.NewRequest("POST", "http://k3s.example.com/api/login", nil)
	r2.RemoteAddr = "198.51.100.9:43210"
	r2.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := clientIP(r2); got != "198.51.100.9" {
		t.Fatalf("clientIP non-loopback = %q, want 198.51.100.9", got)
	}

	// Origin matches public Host and X-Forwarded-Proto forwarded by Caddy.
	r3 := httptest.NewRequest("POST", "http://k3s.example.com/api/login", nil)
	r3.RemoteAddr = "127.0.0.1:43210"
	r3.Header.Set("X-Forwarded-Proto", "https")
	r3.Header.Set("Origin", "https://k3s.example.com")
	if !sameOrigin(r3) {
		t.Fatal("sameOrigin refused matching Caddy Host and https scheme")
	}

	// Downgraded http Origin against Caddy https request is refused.
	r3.Header.Set("Origin", "http://k3s.example.com")
	if sameOrigin(r3) {
		t.Fatal("sameOrigin allowed http Origin on forwarded https request")
	}

	// Forged X-Forwarded-Proto from non-loopback is ignored, so https Origin is refused.
	r3.RemoteAddr = "198.51.100.9:43210"
	r3.Header.Set("Origin", "https://k3s.example.com")
	if sameOrigin(r3) {
		t.Fatal("sameOrigin trusted X-Forwarded-Proto from non-loopback")
	}

	// X-Forwarded-Host from loopback is accepted, from non-loopback is refused.
	r4 := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/login", nil)
	r4.RemoteAddr = "127.0.0.1:43210"
	r4.Header.Set("X-Forwarded-Host", "k3s.example.com")
	r4.Header.Set("X-Forwarded-Proto", "https")
	r4.Header.Set("Origin", "https://k3s.example.com")
	if !sameOrigin(r4) {
		t.Fatal("sameOrigin refused X-Forwarded-Host from loopback")
	}
	r4.RemoteAddr = "198.51.100.9:43210"
	if sameOrigin(r4) {
		t.Fatal("sameOrigin trusted X-Forwarded-Host from non-loopback")
	}
}

func TestSSHJoinRequiresHTTPSOrLoopback(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	_, cookie := env.login("alice", testPass)

	send := func(remoteAddr, proto, xff, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://k3s.example.com/api/workers/ssh-join", nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		env.srv.ServeHTTP(rec, req)
		return rec
	}

	// Plain HTTP from non-loopback is refused with 403 (even if X-Forwarded-Proto is forged).
	if rec := send("198.51.100.10:1234", "https", "", "http://k3s.example.com"); rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback forged proto: got %d, want 403", rec.Code)
	}
	// Plain HTTP via local proxy is refused with 403.
	if rec := send("127.0.0.1:1234", "http", "198.51.100.10", "http://k3s.example.com"); rec.Code != http.StatusForbidden {
		t.Fatalf("proxied plain HTTP: got %d, want 403", rec.Code)
	}
	// HTTPS via local proxy (Caddy) passes the HTTPS check (gets 400 on empty body, not 403).
	if rec := send("127.0.0.1:1234", "https", "198.51.100.10", "https://k3s.example.com"); rec.Code != http.StatusBadRequest {
		t.Fatalf("proxied HTTPS: got %d, want 400", rec.Code)
	}
	// Direct 127.0.0.1 passes the HTTPS check.
	if rec := send("127.0.0.1:1234", "", "", "http://k3s.example.com"); rec.Code != http.StatusBadRequest {
		t.Fatalf("direct loopback: got %d, want 400", rec.Code)
	}
}

func TestLoginLimiterBoundedMemory(t *testing.T) {
	l := newLoginLimiter()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	// Flood with more than maxTracked distinct IPs within a single minute (none expired).
	total := maxTracked + 250
	for i := 0; i < total; i++ {
		now = now.Add(time.Millisecond)
		key := fmt.Sprintf("198.51.%d.%d", i/256, i%256)
		if wait := l.begin(key); wait != 0 {
			t.Fatalf("first attempt for %s had wait %v", key, wait)
		}
		if len(l.byKey) > maxTracked {
			t.Fatalf("byKey exceeded maxTracked (%d): got %d at step %d", maxTracked, len(l.byKey), i)
		}
	}
	if len(l.byKey) != maxTracked {
		t.Fatalf("byKey length = %d, want %d", len(l.byKey), maxTracked)
	}

	// Oldest key (0) was evicted; newest key (total-1) is still tracked.
	if _, ok := l.byKey["198.51.0.0"]; ok {
		t.Fatal("oldest entry 198.51.0.0 should have been evicted")
	}
	newest := fmt.Sprintf("198.51.%d.%d", (total-1)/256, (total-1)%256)
	if _, ok := l.byKey[newest]; !ok {
		t.Fatalf("newest entry %s should still be tracked", newest)
	}

	// After forgetAfter, adding one new key prunes all expired entries first.
	now = now.Add(forgetAfter + time.Second)
	l.begin("203.0.113.1")
	if len(l.byKey) != 1 {
		t.Fatalf("after expiry prune, byKey length = %d, want 1", len(l.byKey))
	}
}
