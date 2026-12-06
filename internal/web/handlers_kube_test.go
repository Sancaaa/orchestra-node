package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"orchestra-node/internal/k3s/kubetest"
	"orchestra-node/internal/store"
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

	a := newTestApp(t)
	_, viewer := a.user("viewer", store.RoleViewer)
	_, operator := a.user("operator", store.RoleOperator)
	_, admin := a.user("admin", store.RoleAdmin)

	// Consolidated GET /api/overview works for viewer and returns nodes + commands.
	ovRec := a.do(http.MethodGet, "/api/overview", viewer, nil)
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
	podsRec := a.do(http.MethodGet, "/api/pods?namespace=all", viewer, nil)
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
	delRec := a.do(http.MethodDelete, "/api/pods/default/missing", operator, nil)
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
	if rec := a.do(http.MethodPost, "/api/workloads/default/deployment/web/scale", operator, map[string]int{"replicas": 3}); rec.Code != http.StatusOK {
		t.Fatalf("operator scale: got %d (%s)", rec.Code, rec.Body.String())
	}
	execRec := a.do(http.MethodPost, "/api/pods/default/web-1/exec", operator, map[string]string{"command": "false"})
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
	if rec := a.do(http.MethodPost, "/api/nodes/n1/cordon", viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer cordon: got %d, want 403", rec.Code)
	}
	if rec := a.do(http.MethodPost, "/api/nodes/n1/cordon", operator, nil); rec.Code != http.StatusOK {
		t.Fatalf("operator cordon: got %d, want 200", rec.Code)
	}
	if rec := a.do(http.MethodDelete, "/api/nodes/n1", operator, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator delete node: got %d, want 403", rec.Code)
	}
	if rec := a.do(http.MethodDelete, "/api/nodes/n1", admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin delete node: got %d, want 200", rec.Code)
	}
}

func TestSingleTaskLockReturns409Conflict(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"drain", "n1"}, Stdout: "node/n1 drained\n", DelayMs: 350},
	})
	a := newTestApp(t)
	_, operator := a.user("operator", store.RoleOperator)

	var wg sync.WaitGroup
	wg.Add(1)
	firstCode := 0
	go func() {
		defer wg.Done()
		rec := a.do(http.MethodPost, "/api/nodes/n1/drain", operator, nil)
		firstCode = rec.Code
	}()

	// Wait briefly until the first task acquires the lock.
	deadline := time.Now().Add(2 * time.Second)
	for a.s.running() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.s.running() == "" {
		t.Fatal("first task never acquired the lock")
	}

	// Second concurrent task must be refused with 409 Conflict.
	second := a.do(http.MethodPost, "/api/nodes/n1/drain", operator, nil)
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

func TestDeployGuardrailsDiffAndCronJobWithStub(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"diff", "-f", "-"}, Stdout: "--- live\n+++ proposed\n+ image: nginx:latest\n", ExitCode: 1},
		{Match: []string{"apply", "-f", "-"}, Stdout: "deployment.apps/risky configured\n"},
		{Match: []string{"create", "job"}, Stdout: "job.batch/nightly-manual-1 created\n"},
		{Match: []string{"delete", "job/done-job"}, Stdout: "job.batch \"done-job\" deleted\n"},
	})
	a := newTestApp(t)
	_, viewer := a.user("viewer", store.RoleViewer)
	_, operator := a.user("operator", store.RoleOperator)

	riskyYAML := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: risky
spec:
  template:
    spec:
      hostNetwork: true
      containers:
      - name: web
        image: nginx:latest
        securityContext:
          privileged: true
`

	// Blocked manifest is refused before kubectl runs.
	badRec := a.do(http.MethodPost, "/api/apply", operator, map[string]any{
		"yaml":    "metadata:\n  name: missing-kind\n",
		"dry_run": false,
	})
	want(t, badRec, http.StatusBadRequest)
	var badBody struct {
		Guardrails struct {
			Status string   `json:"status"`
			Items  []string `json:"items"`
		} `json:"guardrails"`
	}
	if err := json.Unmarshal(badRec.Body.Bytes(), &badBody); err != nil || badBody.Guardrails.Status != "blocked" {
		t.Fatalf("expected blocked guardrails, got %s (%v)", badRec.Body.String(), err)
	}

	// Diff preview returns kubectl diff output plus structured guardrail warnings.
	diffRec := a.do(http.MethodPost, "/api/apply", operator, map[string]any{
		"yaml": riskyYAML,
		"diff": true,
	})
	want(t, diffRec, http.StatusOK)
	var diffBody struct {
		Output     string   `json:"output"`
		HasChanges bool     `json:"has_changes"`
		Commands   []string `json:"commands"`
		Guardrails struct {
			Status string   `json:"status"`
			Items  []string `json:"items"`
		} `json:"guardrails"`
	}
	if err := json.Unmarshal(diffRec.Body.Bytes(), &diffBody); err != nil {
		t.Fatal(err)
	}
	if !diffBody.HasChanges || !strings.Contains(diffBody.Output, "+ image: nginx:latest") || diffBody.Guardrails.Status != "warning" {
		t.Fatalf("unexpected diff response: %+v", diffBody)
	}

	// Applying without acknowledging guardrail warnings is refused with 400 and warning items.
	unacked := a.do(http.MethodPost, "/api/apply", operator, map[string]any{
		"yaml":    riskyYAML,
		"dry_run": false,
	})
	want(t, unacked, http.StatusBadRequest)
	var warnBody struct {
		Guardrails struct {
			Status string   `json:"status"`
			Items  []string `json:"items"`
		} `json:"guardrails"`
	}
	if err := json.Unmarshal(unacked.Body.Bytes(), &warnBody); err != nil || warnBody.Guardrails.Status != "warning" || len(warnBody.Guardrails.Items) == 0 {
		t.Fatalf("expected warning guardrails, got %s (%v)", unacked.Body.String(), err)
	}

	// Applying with acknowledged_warnings succeeds and records acknowledged warnings in History.
	acked := a.do(http.MethodPost, "/api/apply", operator, map[string]any{
		"yaml":                  riskyYAML,
		"dry_run":               false,
		"acknowledged_warnings": warnBody.Guardrails.Items,
	})
	want(t, acked, http.StatusOK)
	ev, ok := a.find("POST /api/apply")
	if !ok || ev.Result != store.ResultOK || !strings.Contains(ev.Detail, "acknowledged warnings:") || !strings.Contains(ev.Detail, "$ kubectl apply -f -") {
		t.Fatalf("History line missing acknowledged warnings or command: %+v (found=%v)", ev, ok)
	}

	// CronJob trigger respects RBAC and runs create job --from=cronjob/...
	want(t, a.do(http.MethodPost, "/api/workloads/default/cronjob/nightly/trigger", viewer, nil), http.StatusForbidden)
	trigRec := a.do(http.MethodPost, "/api/workloads/default/cronjob/nightly/trigger", operator, nil)
	want(t, trigRec, http.StatusOK)
	if !strings.Contains(trigRec.Body.String(), "nightly-manual-1 created") {
		t.Fatalf("unexpected trigger response: %s", trigRec.Body.String())
	}

	// Deleting a completed/failed Job works for operator.
	want(t, a.do(http.MethodDelete, "/api/workloads/default/job/done-job", operator, nil), http.StatusOK)
}

func TestStreamingLogsPodShellAuthAndTopologyWithStub(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"logs", "web-1"}, Stdout: "booting\nready\n"},
		{Match: []string{"get", "ingresses,services,endpoints,deployments,statefulsets,daemonsets,pods,pvc"}, Stdout: `{"items":[
			{"kind":"Service","metadata":{"name":"web-svc","namespace":"default"},"spec":{"type":"ClusterIP","ports":[{"port":80}]}},
			{"kind":"Pod","metadata":{"name":"web-1","namespace":"default"},"spec":{"nodeName":"n1","containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"ready":true}]}}
		]}`},
	})
	a := newTestApp(t)
	_, viewer := a.user("viewer", store.RoleViewer)
	_, operator := a.user("operator", store.RoleOperator)

	// Streaming pod logs via POST SSE returns text/event-stream, X-Accel-Buffering: no, and log lines.
	streamRec := a.do(http.MethodPost, "/api/pods/default/web-1/logs/stream", viewer, map[string]any{
		"tail":     100,
		"follow":   true,
		"previous": false,
	})
	want(t, streamRec, http.StatusOK)
	if ct := streamRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if buf := streamRec.Header().Get("X-Accel-Buffering"); buf != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", buf)
	}
	body := streamRec.Body.String()
	if !strings.Contains(body, "data: booting") || !strings.Contains(body, "event: done") {
		t.Fatalf("unexpected SSE stream body:\n%s", body)
	}

	// Pod shell RBAC & Origin enforcement: viewer gets 403, cross-origin operator gets 403 + History refusal.
	want(t, a.do(http.MethodGet, "/api/pods/default/web-1/shell", viewer, nil), http.StatusForbidden)
	req := httptest.NewRequest(http.MethodGet, "/api/pods/default/web-1/shell", nil)
	req.Host = testHost
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(operator)
	wsRec := httptest.NewRecorder()
	a.handler.ServeHTTP(wsRec, req)
	want(t, wsRec, http.StatusForbidden)
	if !a.has("pod_shell_refused", store.ResultRefused) {
		t.Error("expected cross-origin shell attempt to be recorded in History")
	}

	// Topology endpoint works for viewer and returns structured topology + commands.
	topoRec := a.do(http.MethodGet, "/api/topology?namespace=default", viewer, nil)
	want(t, topoRec, http.StatusOK)
	var topoResp struct {
		Topology struct {
			Services []map[string]any `json:"services"`
			Pods     []map[string]any `json:"pods"`
		} `json:"topology"`
		Commands []string `json:"commands"`
	}
	if err := json.Unmarshal(topoRec.Body.Bytes(), &topoResp); err != nil {
		t.Fatal(err)
	}
	if len(topoResp.Topology.Services) != 1 || len(topoResp.Topology.Pods) != 1 || len(topoResp.Commands) != 1 {
		t.Fatalf("unexpected topology response: %+v", topoResp)
	}
}

func TestK11ContextsEtcdHelmHTTPAndHistory(t *testing.T) {
	kubetest.InstallTools(t, []string{"kubectl", "helm", "k3s"}, []kubetest.Rule{
		{Match: []string{"--kubeconfig"}, Stdout: `{"items":[]}`},
		{Match: []string{"etcd-snapshot", "ls"}, Stdout: `[{"name":"snap-1","size":2048,"createdTime":"2026-12-06T12:00:00Z"}]`},
		{Match: []string{"etcd-snapshot", "save"}, Stdout: "saved snap-2\n"},
		{Match: []string{"etcd-snapshot", "delete", "snap-1"}, Stdout: "deleted snap-1\n"},
		{Match: []string{"list", "-o", "json"}, Stdout: `[{"name":"web","namespace":"default","revision":"1","status":"deployed","chart":"web-1.0.0"}]`},
		{Match: []string{"history", "web"}, Stdout: `[{"revision":1,"status":"deployed","chart":"web-1.0.0","description":"Install complete"}]`},
		{Match: []string{"get", "values", "web"}, Stdout: "replicas: 1\n"},
		{Match: []string{"get", "manifest", "web"}, Stdout: "kind: Service\n"},
		{Match: []string{"rollback", "web"}, Stdout: "rolled back\n"},
		{Match: []string{"upgrade", "web"}, Stdout: "upgraded\n"},
	})

	a := newTestApp(t)
	_, viewer := a.user("viewer", store.RoleViewer)
	_, operator := a.user("operator", store.RoleOperator)
	_, admin := a.user("admin", store.RoleAdmin)

	// Helm viewer + operator flows.
	if rec := a.do(http.MethodGet, "/api/helm", viewer, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"installed":true`) {
		t.Fatalf("GET /api/helm: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodGet, "/api/helm/default/web/history", viewer, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Install complete"`) {
		t.Fatalf("GET /api/helm/default/web/history: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodGet, "/api/helm/default/web/values", viewer, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer GET values: got %d, want 403", rec.Code)
	}
	if rec := a.do(http.MethodGet, "/api/helm/default/web/values", operator, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "replicas: 1") {
		t.Fatalf("operator GET values: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodPost, "/api/helm/default/web/upgrade", operator, map[string]any{"chart": "repo/web", "values_yaml": "replicas: 2\n"}); rec.Code != http.StatusOK {
		t.Fatalf("operator upgrade: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodPost, "/api/helm/default/web/rollback", operator, map[string]any{"revision": 1}); rec.Code != http.StatusOK {
		t.Fatalf("operator rollback: %d %s", rec.Code, rec.Body.String())
	}

	// etcd snapshots: viewer list, admin create & delete.
	if rec := a.do(http.MethodGet, "/api/cluster/snapshots", viewer, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"supported":true`) {
		t.Fatalf("GET /api/cluster/snapshots: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodPost, "/api/cluster/snapshots", operator, map[string]any{"name": "snap-2"}); rec.Code != http.StatusForbidden {
		t.Fatalf("operator create snapshot: got %d, want 403", rec.Code)
	}
	if rec := a.do(http.MethodPost, "/api/cluster/snapshots", admin, map[string]any{"name": "snap-2"}); rec.Code != http.StatusOK {
		t.Fatalf("admin create snapshot: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodDelete, "/api/cluster/snapshots/snap-1", admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin delete snapshot: %d %s", rec.Code, rec.Body.String())
	}

	// Remote kubeconfig context: add, select, verify local endpoints reject, and audit omits raw token.
	kc := "apiVersion: v1\nkind: Config\ncurrent-context: ext\nclusters:\n  - name: c\n    cluster:\n      server: https://203.0.113.50:6443\ncontexts:\n  - name: ext\n    context:\n      cluster: c\n      user: u\nusers:\n  - name: u\n    user:\n      token: TOP_SECRET_KUBE_TOKEN\n"
	addRec := a.do(http.MethodPost, "/api/cluster/contexts", admin, map[string]any{"name": "External", "kubeconfig": kc})
	if addRec.Code != http.StatusOK || strings.Contains(addRec.Body.String(), "TOP_SECRET_KUBE_TOKEN") {
		t.Fatalf("POST /api/cluster/contexts: %d %s", addRec.Code, addRec.Body.String())
	}
	var addResp struct {
		Context struct {
			ID string `json:"id"`
		} `json:"context"`
	}
	if err := json.Unmarshal(addRec.Body.Bytes(), &addResp); err != nil {
		t.Fatal(err)
	}
	if rec := a.do(http.MethodPost, "/api/cluster/contexts/select", admin, map[string]any{"id": addResp.Context.ID}); rec.Code != http.StatusOK {
		t.Fatalf("POST /api/cluster/contexts/select: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodGet, "/api/status", viewer, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"remote":true`) {
		t.Fatalf("GET /api/status in remote mode: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.do(http.MethodPost, "/api/cluster/service", admin, map[string]any{"action": "restart"}); rec.Code == http.StatusOK {
		t.Fatalf("expected remote /api/cluster/service failure, got 200")
	}
	if rec := a.do(http.MethodDelete, "/api/cluster/contexts/"+addResp.Context.ID, admin, nil); rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/cluster/contexts: %d %s", rec.Code, rec.Body.String())
	}

	// History captures mutations without leaking secret tokens.
	histRec := a.do(http.MethodGet, "/api/history", admin, nil)
	if histRec.Code != http.StatusOK {
		t.Fatalf("GET /api/history: %d", histRec.Code)
	}
	histBody := histRec.Body.String()
	if strings.Contains(histBody, "TOP_SECRET_KUBE_TOKEN") {
		t.Fatal("History leaked kubeconfig token!")
	}
	if !strings.Contains(histBody, "added remote kubeconfig context External") || !strings.Contains(histBody, "helm rollback web 1 -n default") {
		t.Fatalf("expected K11 actions in History, got: %s", histBody)
	}
}
