package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"orchestra-node/internal/store"
)

// Secure wraps every route in main, so this is the check that the wrapping is
// there: the headers on every answer, and a refusal for a change that another
// site starts, even with a good session cookie. (sameOrigin and the headers of
// Secure are the kit's code, written once; this tests orchestra's wiring.)
func TestSecureWrapsTheRoutes(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("alice", store.RoleAdmin)

	// The static page and an API answer both carry the headers; only the API is no-store.
	page := a.do("GET", "/", nil, nil)
	want(t, page, http.StatusOK)
	if page.Header().Get("Content-Security-Policy") == "" || page.Header().Get("X-Content-Type-Options") != "nosniff" ||
		page.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("the page lacks security headers: %v", page.Header())
	}
	if cc := page.Header().Get("Cache-Control"); cc != "" {
		t.Errorf("the page has Cache-Control %q, want none", cc)
	}
	me := a.do("GET", "/api/me", admin, nil)
	want(t, me, http.StatusOK)
	if cc := me.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("/api/me Cache-Control = %q, want no-store", cc)
	}

	// A logout started from another site is refused before the route, and the
	// session is still alive. The same request from the page works.
	req := httptest.NewRequest("POST", "/api/logout", nil)
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(admin)
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	want(t, rec, http.StatusForbidden)
	want(t, a.do("GET", "/api/me", admin, nil), http.StatusOK)

	// A change without an Origin (curl, a script) is refused too.
	req = httptest.NewRequest("POST", "/api/logout", nil)
	req.AddCookie(admin)
	rec = httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	want(t, rec, http.StatusForbidden)
	want(t, a.do("POST", "/api/logout", admin, nil), http.StatusNoContent)
}

// Behind Caddy: the address of the person comes from X-Forwarded-For, believed
// only from loopback; and Secure compares the Origin with the Host as the
// browser sent it (Caddy passes it on), never with X-Forwarded-Host.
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

	// An empty last entry (a trailing comma) is skipped, not recorded as "".
	r3 := httptest.NewRequest("GET", "/", nil)
	r3.RemoteAddr = "127.0.0.1:43210"
	r3.Header.Set("X-Forwarded-For", "")
	if got := clientIP(r3); got != "127.0.0.1" {
		t.Fatalf("clientIP without the header = %q, want 127.0.0.1", got)
	}
	r3.Header.Set("X-Forwarded-For", "203.0.113.5,")
	if got := clientIP(r3); got != "127.0.0.1" {
		t.Fatalf("clientIP with an empty last entry = %q, want the peer 127.0.0.1", got)
	}

	// Origin against the public Host and the X-Forwarded-Proto that Caddy adds.
	reached := false
	secure := Secure(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	post := func(remoteAddr, host, origin string, headers map[string]string) int {
		reached = false
		req := httptest.NewRequest("POST", "http://"+host+"/api/login", nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("Origin", origin)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		secure.ServeHTTP(rec, req)
		return rec.Code
	}
	proxied := map[string]string{"X-Forwarded-Proto": "https"}

	if code := post("127.0.0.1:43210", "k3s.example.com", "https://k3s.example.com", proxied); code != http.StatusOK || !reached {
		t.Errorf("matching Caddy Host and https scheme: code=%d reached=%v, want 200", code, reached)
	}
	// A downgraded http Origin against a request Caddy says is https is refused.
	if code := post("127.0.0.1:43210", "k3s.example.com", "http://k3s.example.com", proxied); code != http.StatusForbidden || reached {
		t.Errorf("http Origin on a forwarded https request: code=%d reached=%v, want 403", code, reached)
	}
	// A forged X-Forwarded-Proto from a non-loopback peer is ignored, so the https Origin is refused.
	if code := post("198.51.100.9:43210", "k3s.example.com", "https://k3s.example.com", proxied); code != http.StatusForbidden || reached {
		t.Errorf("forged X-Forwarded-Proto: code=%d reached=%v, want 403", code, reached)
	}
	// X-Forwarded-Host is not read at all (the kit's Secure uses r.Host): an
	// Origin that matches only the forwarded host is refused, even from Caddy.
	forwardedHost := map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "k3s.example.com"}
	if code := post("127.0.0.1:43210", "127.0.0.1:8080", "https://k3s.example.com", forwardedHost); code != http.StatusForbidden || reached {
		t.Errorf("Origin matching only X-Forwarded-Host: code=%d reached=%v, want 403", code, reached)
	}
}

func TestSSHJoinRequiresHTTPSOrLoopback(t *testing.T) {
	a := newTestApp(t)
	_, cookie := a.user("alice", store.RoleAdmin)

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
		a.handler.ServeHTTP(rec, req)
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
