package web

import (
	"net/http"
	"net/url"
	"strings"
)

// Secure wraps the whole site with a check that keeps other websites from using
// this dashboard. A request that changes something (POST, DELETE) must come from
// this very address: the browser must not mark it as coming from another site,
// and its Origin header must be this host. Browsers always send Origin on POST
// and DELETE. A page on the internet could otherwise make your browser, which can
// reach this machine, press "Uninstall" for you.
//
// Reading (GET) is let through: all that changes something is never a GET, and
// another site cannot read the answer anyway. That also keeps a link to the
// dashboard, from a chat or an email, working.
//
// The same idea as headnode's D-22. It is not a login: anyone who can reach the
// port can still use the dashboard (README, "Security").
func setSecurityHeaders(w http.ResponseWriter, isAPI bool) {
	// Only our own files: no inline script, no other sites. There is no inline
	// code anywhere in web/static, which is what makes this possible.
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if isAPI {
		w.Header().Set("Cache-Control", "no-store")
	}
}

func Secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w, isAPIPath(r.URL.Path))

		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "Requests from other sites are not allowed.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return true
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin": // "" is a browser too old to say, or curl: Origin decides
	default:
		return false
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil &&
		strings.EqualFold(origin.Scheme, requestScheme(r)) &&
		origin.Host != "" &&
		strings.EqualFold(origin.Host, requestHost(r))
}

// requestScheme is the scheme the browser used to reach this dashboard: "https"
// when TLS is terminated here or by a local reverse proxy (Caddy on loopback)
// setting X-Forwarded-Proto: https, and "http" otherwise.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if fromLocalProxy(r) {
		if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
			first, _, _ := strings.Cut(proto, ",")
			if strings.EqualFold(strings.TrimSpace(first), "https") {
				return "https"
			}
		}
	}
	return "http"
}

// requestHost is the public host name the browser reached. Behind Caddy, Host
// is forwarded unchanged; if a loopback proxy sets X-Forwarded-Host, believe it
// only from loopback so external clients cannot spoof it.
func requestHost(r *http.Request) string {
	if fromLocalProxy(r) {
		if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			host, _, _ := strings.Cut(xfh, ",")
			return strings.TrimSpace(host)
		}
	}
	return r.Host
}
