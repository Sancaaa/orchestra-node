package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k3s-manager/internal/store"
)

func TestAuditRecordsLoginActionsTasksAndHidesSecrets(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	// Failed login: recorded as refused, never leaks the typed username/password.
	env.login("accidental-secret-typed-in-user", "wrong-secret-pass")

	// Successful login.
	rec, cookie := env.login("alice", testPass)
	if rec.Code != http.StatusOK || cookie == nil {
		t.Fatalf("login failed: %d", rec.Code)
	}

	// Creating a Secret: secret value must never appear in audit_log.
	const secretVal = "TOP_SECRET_VALUE_987654"
	env.do(http.MethodPost, "/api/secrets", cookie, map[string]any{
		"namespace": "default",
		"name":      "db-creds",
		"data":      map[string]string{"DB_PASS": secretVal},
	}, true)

	// DELETE pod action.
	env.do(http.MethodDelete, "/api/pods/default/web-1", cookie, nil, true)

	// Drain task writes start + end.
	env.do(http.MethodPost, "/api/nodes/worker-1/drain", cookie, nil, true)

	// Re-auth password failure on token recorded as refused without password.
	env.do(http.MethodPost, "/api/cluster/token", cookie, map[string]string{
		"password": "WRONG_REAUTH_PASSWORD",
	}, true)

	// Verify GET /api/audit returns entries newest-first and contains no secrets.
	apiRec := env.do(http.MethodGet, "/api/audit", cookie, nil, true)
	if apiRec.Code != http.StatusOK {
		t.Fatalf("GET /api/audit: got %d", apiRec.Code)
	}
	rawBody := apiRec.Body.String()
	for _, forbidden := range []string{secretVal, "accidental-secret-typed-in-user", "wrong-secret-pass", "WRONG_REAUTH_PASSWORD", testPass} {
		if strings.Contains(rawBody, forbidden) {
			t.Errorf("audit response leaked %q:\n%s", forbidden, rawBody)
		}
	}

	var resp struct {
		Items []store.AuditEntry `json:"items"`
		Total int                `json:"total"`
	}
	if err := json.Unmarshal(apiRec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Total != len(resp.Items) || resp.Total < 5 {
		t.Fatalf("unexpected total=%d items=%d", resp.Total, len(resp.Items))
	}

	hasAction := func(action, status, user string) bool {
		for _, e := range resp.Items {
			if e.Action == action && e.Status == status && e.User == user {
				return true
			}
		}
		return false
	}
	if !hasAction("login", "refused", "") {
		t.Errorf("missing refused login entry in %+v", resp.Items)
	}
	if !hasAction("login", "ok", "alice") {
		t.Errorf("missing ok login entry in %+v", resp.Items)
	}
	if !hasAction("POST /api/nodes/worker-1/drain (start)", "ok", "alice") {
		t.Errorf("missing drain start entry in %+v", resp.Items)
	}
	if !hasAction("POST /api/cluster/token", "refused", "alice") {
		t.Errorf("missing refused token entry in %+v", resp.Items)
	}

	// Filter query + pagination work.
	qRec := env.do(http.MethodGet, "/api/audit?q=worker-1&limit=1&offset=0", cookie, nil, true)
	var qResp struct {
		Items []store.AuditEntry `json:"items"`
		Total int                `json:"total"`
	}
	if err := json.Unmarshal(qRec.Body.Bytes(), &qResp); err != nil {
		t.Fatal(err)
	}
	if qResp.Total != 2 || len(qResp.Items) != 1 {
		t.Fatalf("filter+page q=worker-1: total=%d len=%d, want 2 and 1", qResp.Total, len(qResp.Items))
	}
}

func TestStreamTaskCapturesDollarCommandsInAudit(t *testing.T) {
	env := newTestEnv(t)
	if _, err := store.CreateUser(env.db, "alice", testPass, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8085/api/nodes/worker-1/drain", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	rec := httptest.NewRecorder()
	aw := &auditWriter{ResponseWriter: rec, status: http.StatusOK}

	env.h.stream(aw, req, "draining worker-1", func(out io.Writer) error {
		fmt.Fprintln(out, "$ kubectl drain worker-1 --ignore-daemonsets")
		fmt.Fprintln(out, "node/worker-1 drained")
		return nil
	})

	entries, total, err := store.ListAudit(env.db, 10, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(entries) != 2 {
		t.Fatalf("got total=%d len=%d, want 2: %+v", total, len(entries), entries)
	}
	end, start := entries[0], entries[1]
	if start.Action != "POST /api/nodes/worker-1/drain (start)" || start.Status != "ok" {
		t.Fatalf("unexpected start entry: %+v", start)
	}
	if end.Action != "POST /api/nodes/worker-1/drain (end)" || end.Status != "ok" {
		t.Fatalf("unexpected end entry: %+v", end)
	}
	if len(end.Commands) != 1 || end.Commands[0] != "kubectl drain worker-1 --ignore-daemonsets" {
		t.Fatalf("end commands = %v, want [kubectl drain worker-1 --ignore-daemonsets]", end.Commands)
	}
}
