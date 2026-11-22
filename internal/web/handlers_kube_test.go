package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"k3s-manager/internal/k3s/kubetest"
	"k3s-manager/internal/store"
)

func TestHandlersKubeWithStubAndErrorEnvelopes(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"get", "nodes,pods,deployments,statefulsets,daemonsets,namespaces,events"}, Stdout: `{"items":[
			{"kind":"Node","metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.1"}]}},
			{"kind":"Namespace","metadata":{"name":"default"},"status":{"phase":"Active"}}
		]}`},
		{Match: []string{"get", "nodes"}, Stdout: `{"items":[{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.1"}]}}]}`},
		{Match: []string{"top", "nodes"}, Stdout: "n1 100m 10% 256Mi 20%\n"},
		{Match: []string{"cordon", "n1"}, Stdout: "node/n1 cordoned\n"},
		{Match: []string{"scale", "deployment/web"}, Stdout: "deployment.apps/web scaled\n"},
		{Match: []string{"delete", "node", "n1"}, Stdout: "node \"n1\" deleted\n"},
		{Match: []string{"exec", "web-1"}, Stdout: "command failed\n", ExitCode: 2},
		{Match: []string{"get", "pods"}, Stderr: "connection refused\n", ExitCode: 1},
		{Match: []string{"delete", "pod", "missing"}, Stderr: "pods \"missing\" not found\n", ExitCode: 1},
	})

	env := newTestEnv(t)
	_, viewer := env.createUser("viewer", store.RoleViewer)
	_, operator := env.createUser("operator", store.RoleOperator)
	_, admin := env.createUser("admin", store.RoleAdmin)

	// Consolidated GET /api/overview works for viewer and returns nodes + commands.
	ovRec := env.do(http.MethodGet, "/api/overview", viewer, nil, true)
	if ovRec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview: got %d (%s)", ovRec.Code, ovRec.Body.String())
	}
	var ov struct {
		Nodes    []map[string]any `json:"nodes"`
		Commands []string         `json:"commands"`
	}
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.Nodes) != 1 || len(ov.Commands) != 2 {
		t.Fatalf("unexpected overview payload: %+v", ov)
	}

	// List error envelope: kubectl failure on GET /api/pods returns 200 with empty items + error.
	podsRec := env.do(http.MethodGet, "/api/pods?namespace=all", viewer, nil, true)
	if podsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/pods on error: got %d, want 200", podsRec.Code)
	}
	var listErr struct {
		Items []any  `json:"items"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(podsRec.Body.Bytes(), &listErr); err != nil {
		t.Fatal(err)
	}
	if len(listErr.Items) != 0 || !strings.Contains(listErr.Error, "connection refused") {
		t.Fatalf("unexpected list error envelope: %+v", listErr)
	}

	// Action error envelope: kubectl failure on DELETE pod returns 400 with error + commands.
	delRec := env.do(http.MethodDelete, "/api/pods/default/missing", operator, nil, true)
	if delRec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE missing pod: got %d, want 400", delRec.Code)
	}
	var actErr struct {
		Error    string   `json:"error"`
		Commands []string `json:"commands"`
	}
	if err := json.Unmarshal(delRec.Body.Bytes(), &actErr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(actErr.Error, "not found") || len(actErr.Commands) == 0 {
		t.Fatalf("unexpected action error envelope: %+v", actErr)
	}

	// Operator can scale and exec (non-zero pod exit code still answers 200 with exit_code).
	if rec := env.do(http.MethodPost, "/api/workloads/default/deployment/web/scale", operator, map[string]int{"replicas": 3}, true); rec.Code != http.StatusOK {
		t.Fatalf("operator scale: got %d (%s)", rec.Code, rec.Body.String())
	}
	execRec := env.do(http.MethodPost, "/api/pods/default/web-1/exec", operator, map[string]string{"command": "false"}, true)
	if execRec.Code != http.StatusOK {
		t.Fatalf("operator exec: got %d (%s)", execRec.Code, execRec.Body.String())
	}
	var execBody struct {
		Output   string `json:"output"`
		ExitCode int    `json:"exit_code"`
	}
	if err := json.Unmarshal(execRec.Body.Bytes(), &execBody); err != nil || execBody.ExitCode != 2 {
		t.Fatalf("unexpected exec response: %+v err=%v", execBody, err)
	}

	// RBAC check with real stub: viewer cannot cordon (403), operator can cordon (200)
	// but cannot delete node (403), admin can delete node (200).
	if rec := env.do(http.MethodPost, "/api/nodes/n1/cordon", viewer, nil, true); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer cordon: got %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/nodes/n1/cordon", operator, nil, true); rec.Code != http.StatusOK {
		t.Fatalf("operator cordon: got %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/api/nodes/n1", operator, nil, true); rec.Code != http.StatusForbidden {
		t.Fatalf("operator delete node: got %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodDelete, "/api/nodes/n1", admin, nil, true); rec.Code != http.StatusOK {
		t.Fatalf("admin delete node: got %d, want 200", rec.Code)
	}
}

func TestSingleTaskLockReturns409Conflict(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"drain", "n1"}, Stdout: "node/n1 drained\n", DelayMs: 350},
	})
	env := newTestEnv(t)
	_, operator := env.createUser("operator", store.RoleOperator)

	var wg sync.WaitGroup
	wg.Add(1)
	firstCode := 0
	go func() {
		defer wg.Done()
		rec := env.do(http.MethodPost, "/api/nodes/n1/drain", operator, nil, true)
		firstCode = rec.Code
	}()

	// Wait briefly until the first task acquires the lock.
	deadline := time.Now().Add(2 * time.Second)
	for env.h.running() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if env.h.running() == "" {
		t.Fatal("first task never acquired the lock")
	}

	// Second concurrent task must be refused with 409 Conflict.
	second := env.do(http.MethodPost, "/api/nodes/n1/drain", operator, nil, true)
	if second.Code != http.StatusConflict {
		t.Fatalf("concurrent task: got %d, want 409 (%s)", second.Code, second.Body.String())
	}
	if !strings.Contains(second.Body.String(), "Another task is running") {
		t.Fatalf("unexpected 409 body: %s", second.Body.String())
	}

	wg.Wait()
	if firstCode != http.StatusOK {
		t.Fatalf("first task status: got %d, want 200", firstCode)
	}
}
