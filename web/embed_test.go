package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The files are compiled into the program, so a wrong script path in index.html
// (or a file left out of web/static) only shows up as a blank page on the VPS.
func TestStaticServesThePageAndItsFiles(t *testing.T) {
	handler, err := Static()
	if err != nil {
		t.Fatal(err)
	}

	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest("GET", "/", nil))
	if page.Code != 200 ||
		!strings.Contains(page.Body.String(), `src="/app.js"`) ||
		!strings.Contains(page.Body.String(), `src="/deploy.js"`) ||
		!strings.Contains(page.Body.String(), `src="/cluster.js"`) ||
		!strings.Contains(page.Body.String(), `src="/helm.js"`) ||
		!strings.Contains(page.Body.String(), `src="/topology.js"`) ||
		!strings.Contains(page.Body.String(), `src="/vendor/xterm.js"`) {
		t.Fatalf("the page: code %d, body %q", page.Code, page.Body.String())
	}

	post := httptest.NewRecorder()
	handler.ServeHTTP(post, httptest.NewRequest("POST", "/", nil))
	if post.Code != 405 {
		t.Errorf("a POST to the page: code %d, want 405", post.Code)
	}

	for _, path := range []string{
		"/app.js",
		"/deploy.js",
		"/cluster.js",
		"/helm.js",
		"/topology.js",
		"/vendor/xterm.js",
		"/vendor/xterm.css",
		"/vendor/addon-fit.js",
		"/style.css",
		"/orchestra-node-mark.svg",
		"/headnode-mark.svg",
		"/infra-node-sole.svg",
		"/factory-node-sole.svg",
		"/sadaharu.jpg",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("%s: code %d, %d bytes", path, rec.Code, rec.Body.Len())
		}
	}
}
