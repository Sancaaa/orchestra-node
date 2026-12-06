package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"orchestra-node/internal/store"
)

// meLinks asks /api/me for the links the page would show.
func meLinks(t *testing.T, a *testApp, cookie *http.Cookie) map[string]string {
	t.Helper()
	rec := a.do("GET", "/api/me", cookie, nil)
	want(t, rec, http.StatusOK)
	var got struct {
		Links map[string]string `json:"links"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode /api/me: %v (%s)", err, rec.Body.String())
	}
	if got.Links == nil {
		t.Fatalf("/api/me has no links object: %s", rec.Body.String())
	}
	return got.Links
}

func TestSaveLinks(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("root", store.RoleAdmin)

	if links := meLinks(t, a, admin); len(links) != 0 {
		t.Fatalf("new database: got %v, want no links", links)
	}

	rec := a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url": "https://head.example.com/",
		"infra_url":    "",
		"factory_url":  "https://factory.example.com",
	})
	want(t, rec, http.StatusOK)

	links := meLinks(t, a, admin)
	if len(links) != 2 || links["headnode_url"] != "https://head.example.com" || links["factory_url"] != "https://factory.example.com" {
		t.Errorf("links in /api/me = %v, want the two that were set", links)
	}
	if !a.has("settings.links", store.ResultOK) {
		t.Error("History has no settings.links line")
	}
}

func TestSaveLinksRefusesHTTP(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("root", store.RoleAdmin)

	rec := a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url": "http://head.example.com",
		"infra_url":    "",
		"factory_url":  "",
	})
	want(t, rec, http.StatusBadRequest)
	if links := meLinks(t, a, admin); len(links) != 0 {
		t.Errorf("links saved after a refusal: %v", links)
	}
}

func TestSaveLinksNeedsEveryKey(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("root", store.RoleAdmin)

	// A body without one key must not erase or change the others.
	rec := a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url": "https://head.example.com",
		"infra_url":    "",
	})
	want(t, rec, http.StatusBadRequest)
	if links := meLinks(t, a, admin); len(links) != 0 {
		t.Errorf("links saved after a refusal: %v", links)
	}
}

func TestSaveLinksOperatorRefused(t *testing.T) {
	a := newTestApp(t)
	_, op := a.user("ops", store.RoleOperator)

	rec := a.do("POST", "/api/settings/links", op, map[string]string{
		"headnode_url": "",
		"infra_url":    "",
		"factory_url":  "",
	})
	want(t, rec, http.StatusForbidden)
}
