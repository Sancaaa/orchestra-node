package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"orchestra-node/internal/k3s/kubetest"
	"orchestra-node/internal/store"
)

// A k3s POST or DELETE writes one line of History (audited): the action is
// "METHOD /path", the detail is the sentence of a failure and then one line
// "$ command" for each command that ran. The stub kubectl makes the results
// the same on every machine.
func TestHistoryRecordsK3sActionsAndHidesSecrets(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"cordon", "n1"}, Stdout: "node/n1 cordoned\n"},
		{Match: []string{"delete", "pod", "missing"}, Stderr: "pods \"missing\" not found\n", ExitCode: 1},
		{Match: []string{"create", "-f"}, Stdout: "secret/db-creds created\n"},
	})
	a := newTestApp(t)
	_, admin := a.user("alice", store.RoleAdmin)

	// An action that works: result ok, and the command that ran.
	want(t, a.do(http.MethodPost, "/api/nodes/n1/cordon", admin, nil), http.StatusOK)
	e, ok := a.find("POST /api/nodes/n1/cordon")
	if !ok || e.Result != store.ResultOK || e.Username != "alice" || e.Detail != "$ kubectl cordon n1" {
		t.Errorf("cordon line: %+v (found %v)", e, ok)
	}

	// An action kubectl refuses: result failed, the sentence first, then the command.
	want(t, a.do(http.MethodDelete, "/api/pods/default/missing", admin, nil), http.StatusBadRequest)
	e, ok = a.find("DELETE /api/pods/default/missing")
	if !ok || e.Result != store.ResultFailed {
		t.Fatalf("delete pod line: %+v (found %v)", e, ok)
	}
	if !strings.HasPrefix(e.Detail, `pods "missing" not found`+"\n$ kubectl delete pod missing") {
		t.Errorf("delete pod detail = %q, want the error sentence, then the command", e.Detail)
	}

	// A Secret: the line shows the command with <value> in place of the value,
	// and the value is nowhere in History.
	const secretVal = "TOP_SECRET_VALUE_987654"
	want(t, a.do(http.MethodPost, "/api/secrets", admin, map[string]any{
		"namespace": "default",
		"name":      "db-creds",
		"data":      map[string]string{"DB_PASS": secretVal},
	}), http.StatusOK)
	e, ok = a.find("POST /api/secrets")
	if !ok || e.Result != store.ResultOK || !strings.Contains(e.Detail, "$ kubectl create secret generic db-creds") {
		t.Errorf("secret line: %+v (found %v)", e, ok)
	}

	// A refused re-authentication is a refused line, with the sentence and
	// without the password that was typed.
	const wrongPassword = "WRONG_REAUTH_PASSWORD"
	want(t, a.do(http.MethodPost, "/api/cluster/token", admin, map[string]string{"password": wrongPassword}), http.StatusForbidden)
	e, ok = a.find("POST /api/cluster/token")
	if !ok || e.Result != store.ResultRefused || e.Detail != "Wrong password." {
		t.Errorf("token line: %+v (found %v)", e, ok)
	}

	// Reading is not written down, and every line above is the only one so far.
	want(t, a.do(http.MethodGet, "/api/me", admin, nil), http.StatusOK)
	if got := len(a.events()); got != 4 {
		t.Errorf("%d lines in History, want 4 (one for each POST and DELETE): %+v", got, a.events())
	}

	for _, e := range a.events() {
		blob := e.Action + e.Target + e.Username + e.Detail
		for _, secret := range []string{secretVal, wrongPassword, testPassword} {
			if strings.Contains(blob, secret) {
				t.Errorf("History leaked %q: %+v", secret, e)
			}
		}
	}
	// And History as the page reads it.
	rec := a.do(http.MethodGet, "/api/history", admin, nil)
	want(t, rec, http.StatusOK)
	for _, secret := range []string{secretVal, wrongPassword, testPassword} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("GET /api/history leaked %q:\n%s", secret, rec.Body.String())
		}
	}
}

// A long task writes its own two lines, "(start)" and "(end)", and the commands
// it printed as "$ command" are under the end line. The handler says so with
// auditHandled, so audited() does not write a third line.
func TestStreamTaskWritesStartAndEndLinesToHistory(t *testing.T) {
	a := newTestApp(t)
	alice, _ := a.user("alice", store.RoleAdmin)

	newRequest := func() *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/api/nodes/worker-1/drain", nil)
		return req.WithContext(context.WithValue(req.Context(), userContextKey{}, alice))
	}

	// A task that works.
	rec := httptest.NewRecorder()
	aw := &auditWriter{ResponseWriter: rec, status: http.StatusOK}
	a.s.stream(aw, newRequest(), "draining worker-1", func(out io.Writer) error {
		fmt.Fprintln(out, "$ kubectl drain worker-1 --ignore-daemonsets")
		fmt.Fprintln(out, "node/worker-1 drained")
		return nil
	})
	if !aw.handled {
		t.Error("stream did not say that it wrote its own lines")
	}
	if !strings.Contains(rec.Body.String(), "event: done") {
		t.Errorf("the stream has no done event:\n%s", rec.Body.String())
	}

	events := a.events() // newest first
	if len(events) != 2 {
		t.Fatalf("%d lines in History, want 2: %+v", len(events), events)
	}
	end, start := events[0], events[1]
	if start.Action != "POST /api/nodes/worker-1/drain (start)" || start.Result != store.ResultOK || start.Username != "alice" || start.Detail != "draining worker-1" {
		t.Errorf("start line: %+v", start)
	}
	if end.Action != "POST /api/nodes/worker-1/drain (end)" || end.Result != store.ResultOK || end.Username != "alice" {
		t.Errorf("end line: %+v", end)
	}
	if want := "draining worker-1\n$ kubectl drain worker-1 --ignore-daemonsets"; end.Detail != want {
		t.Errorf("end detail = %q, want %q", end.Detail, want)
	}

	// A task that fails: the end line is failed, with the reason.
	rec = httptest.NewRecorder()
	a.s.stream(&auditWriter{ResponseWriter: rec, status: http.StatusOK}, newRequest(), "draining worker-1", func(out io.Writer) error {
		fmt.Fprintln(out, "$ kubectl drain worker-1")
		return errors.New("exit status 1")
	})
	events = a.events()
	if len(events) != 4 {
		t.Fatalf("%d lines in History, want 4: %+v", len(events), events)
	}
	if end := events[0]; end.Result != store.ResultFailed || end.Detail != "draining worker-1: exit status 1\n$ kubectl drain worker-1" {
		t.Errorf("failed end line: %+v", end)
	}
	if !strings.Contains(rec.Body.String(), "event: error") {
		t.Errorf("the stream has no error event:\n%s", rec.Body.String())
	}
}
