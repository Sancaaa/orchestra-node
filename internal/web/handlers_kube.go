package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"orchestra-node/internal/k3s"
	"orchestra-node/internal/store"
)

// The handlers for what is inside the cluster. Each one reads the URL, calls the
// manager with a fresh k3s.Commands to collect what it runs, and answers. The
// names in the URL are checked by the manager, which is the one that passes them
// to kubectl.

// ------------------------------------------------------------- overview

func (s *Server) Overview(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	ov, err := s.mgr.Overview(&cmds)
	body := map[string]any{
		"status":     ov.Status,
		"nodes":      ov.Nodes,
		"pods":       ov.Pods,
		"workloads":  ov.Workloads,
		"namespaces": ov.Namespaces,
		"events":     ov.Events,
		"commands":   commandsOf(cmds),
	}
	if err != nil {
		body["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, body)
}

// ------------------------------------------------------------- nodes

func (s *Server) Nodes(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	nodes, err := s.mgr.Nodes(&cmds)
	writeList(w, nodes, cmds, err)
}

func (s *Server) DescribeNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DescribeNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) CordonNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.CordonNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) UncordonNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.UncordonNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) DrainNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !k3s.ValidName(name) {
		writeError(w, http.StatusBadRequest, "invalid node name")
		return
	}
	s.stream(w, r, "draining "+name, func(out io.Writer) error { return s.mgr.DrainNode(name, out) })
}

func (s *Server) DeleteNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- namespaces

func (s *Server) Namespaces(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	namespaces, err := s.mgr.Namespaces(&cmds)
	writeList(w, namespaces, cmds, err)
}

func (s *Server) CreateNamespace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.CreateNamespace(&cmds, req.Name)
	writeResult(w, out, cmds, err)
}

func (s *Server) DeleteNamespace(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteNamespace(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- workloads

func (s *Server) Workloads(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	workloads, err := s.mgr.Workloads(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, workloads, cmds, err)
}

func (s *Server) DescribeWorkload(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DescribeWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) ScaleWorkload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Replicas int `json:"replicas"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.ScaleWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"), req.Replicas)
	writeResult(w, out, cmds, err)
}

func (s *Server) RestartWorkload(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.RestartWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) DeleteWorkload(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) WorkloadHistory(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.WorkloadHistory(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// UndoWorkload and SetImage are tasks: the change, then `kubectl rollout status`
// until the new pods are ready. The names are checked first, so a bad request is
// a 400 and not a task that fails at once.
func (s *Server) UndoWorkload(w http.ResponseWriter, r *http.Request) {
	ns, kind, name := r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name")
	if err := k3s.CheckWorkload(ns, kind, name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.stream(w, r, "rolling back "+name, func(out io.Writer) error { return s.mgr.UndoWorkload(ns, kind, name, out) })
}

func (s *Server) SetImage(w http.ResponseWriter, r *http.Request) {
	ns, kind, name := r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name")
	var req struct {
		Container string `json:"container"`
		Image     string `json:"image"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if err := k3s.CheckWorkload(ns, kind, name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !k3s.ValidName(req.Container) || !k3s.ValidImage(req.Image) {
		writeError(w, http.StatusBadRequest, "the container name or the image is not valid")
		return
	}
	s.stream(w, r, "updating "+name, func(out io.Writer) error {
		return s.mgr.SetImage(ns, kind, name, req.Container, req.Image, out)
	})
}

func (s *Server) TriggerCronJob(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.TriggerCronJob(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func allWarningsAcked(want, got []string) bool {
	if len(want) == 0 {
		return true
	}
	seen := make(map[string]bool, len(got))
	for _, w := range got {
		seen[w] = true
	}
	for _, item := range want {
		if !seen[item] {
			return false
		}
	}
	return true
}

// Apply handles manifest validation (--dry-run=server), diff preview (kubectl diff),
// and applying with Manifest Guardrails confirmation and History auditing (K9).
func (s *Server) Apply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		YAML                 string   `json:"yaml"`
		DryRun               bool     `json:"dry_run"`
		Diff                 bool     `json:"diff"`
		AcknowledgedWarnings []string `json:"acknowledged_warnings"`
	}
	if !readBody(w, r, &req) {
		return
	}

	check := k3s.CheckManifest(req.YAML)
	if check.Status == k3s.GuardrailBlocked {
		msg := strings.Join(check.Items, " ")
		auditDetail(w, msg)
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":      msg,
			"guardrails": check,
			"commands":   []string{},
		})
		return
	}

	var cmds k3s.Commands
	if req.Diff {
		out, changed, err := s.mgr.Diff(&cmds, req.YAML)
		auditCommands(w, cmds)
		if err != nil {
			auditDetail(w, err.Error())
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":      err.Error(),
				"commands":   commandsOf(cmds),
				"guardrails": check,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"output":      out,
			"has_changes": changed,
			"commands":    commandsOf(cmds),
			"guardrails":  check,
		})
		return
	}

	if !req.DryRun && check.Status == k3s.GuardrailWarning && !allWarningsAcked(check.Items, req.AcknowledgedWarnings) {
		msg := "Confirm the guardrail warnings before deploying this manifest."
		auditDetail(w, msg)
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":      msg,
			"guardrails": check,
			"commands":   []string{},
		})
		return
	}

	out, err := s.mgr.Apply(&cmds, req.YAML, req.DryRun)
	auditCommands(w, cmds)
	if err != nil {
		auditDetail(w, err.Error())
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":      err.Error(),
			"commands":   commandsOf(cmds),
			"guardrails": check,
		})
		return
	}
	if !req.DryRun && check.Status == k3s.GuardrailWarning {
		auditDetail(w, "acknowledged warnings: "+strings.Join(check.Items, "; "))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"output":     out,
		"commands":   commandsOf(cmds),
		"guardrails": check,
	})
}

// ------------------------------------------------------------- pods

func (s *Server) Pods(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	pods, err := s.mgr.Pods(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, pods, cmds, err)
}

func (s *Server) DescribePod(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DescribePod(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) PodLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tail := 200
	if text := q.Get("tail"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil {
			writeError(w, http.StatusBadRequest, "tail must be a number")
			return
		}
		tail = n
	}
	var cmds k3s.Commands
	out, err := s.mgr.PodLogs(&cmds, r.PathValue("namespace"), r.PathValue("name"), q.Get("container"), tail, q.Get("previous") == "true")
	writeResult(w, out, cmds, err)
}

const logStreamTimeout = 15 * time.Minute

// PodLogsStream streams `kubectl logs -f` over POST SSE with bounded timeout
// and periodic keepalive comments so Caddy never stalls or drops idle logs.
func (s *Server) PodLogsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming is not supported here.")
		return
	}
	var req struct {
		Container string `json:"container"`
		Tail      int    `json:"tail"`
		Follow    bool   `json:"follow"`
		Previous  bool   `json:"previous"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if req.Tail == 0 {
		req.Tail = 200
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !k3s.ValidName(ns) || !k3s.ValidName(name) || (req.Container != "" && !k3s.ValidName(req.Container)) {
		writeError(w, http.StatusBadRequest, "invalid pod or container name")
		return
	}
	if req.Tail < 1 || req.Tail > 5000 {
		writeError(w, http.StatusBadRequest, "tail must be between 1 and 5000 lines")
		return
	}

	auditHandled(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx, cancel := context.WithTimeout(r.Context(), logStreamTimeout)
	defer cancel()

	out := &sseWriter{w: w, flusher: flusher}
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				out.comment("keepalive")
			}
		}
	}()

	err := s.mgr.StreamPodLogs(ctx, ns, name, req.Container, req.Tail, req.Follow, req.Previous, out)
	close(done)
	if ctx.Err() == context.Canceled {
		return
	}
	out.finish(err)
}

// ShellPod upgrades to a WebSocket and attaches an interactive `kubectl exec -it`
// PTY session (admin/operator only, audited on session start and end).
func (s *Server) ShellPod(w http.ResponseWriter, r *http.Request, me store.User) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !checkWSOrigin(r) {
		s.record(r, me, "pod_shell_refused", ns+"/"+name, store.ResultRefused, "cross-origin WebSocket")
		writeError(w, http.StatusForbidden, "Requests from other sites are not allowed.")
		return
	}

	q := r.URL.Query()
	container := q.Get("container")
	if !k3s.ValidName(ns) || !k3s.ValidName(name) || (container != "" && !k3s.ValidName(container)) {
		writeError(w, http.StatusBadRequest, "invalid pod or container name")
		return
	}
	cols, _ := strconv.Atoi(q.Get("cols"))
	rows, _ := strconv.Atoi(q.Get("rows"))
	cols, rows = k3s.ClampTermSize(cols, rows)

	ws, err := acceptWS(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	target := ns + "/" + name
	if container != "" {
		target += " (" + container + ")"
	}
	shell, err := s.mgr.StartPodShell(ctx, ns, name, container, cols, rows)
	if err != nil {
		s.record(r, me, "pod_shell_start", target, store.ResultFailed, err.Error())
		ws.Close(1011, err.Error())
		return
	}

	started := time.Now()
	s.record(r, me, "pod_shell_start", target, store.ResultOK, "$ "+shell.Cmd)

	var wg sync.WaitGroup
	wg.Add(2)

	// PTY stdout -> browser binary frames.
	go func() {
		defer wg.Done()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := shell.Read(buf)
			if n > 0 {
				if werr := ws.WriteBinary(buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				ws.Close(1000, "shell exited")
				return
			}
		}
	}()

	// Periodic ping keepalive so idle interactive shells stay open behind proxies.
	pingStop := make(chan struct{})
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pingStop:
				return
			case <-ticker.C:
				if err := ws.WritePing(); err != nil {
					ws.Close(1001, "ping failed")
					return
				}
			}
		}
	}()

	// Browser input (binary) & resize JSON (text) -> PTY.
	for {
		op, data, rerr := ws.ReadMessage()
		if rerr != nil {
			break
		}
		switch op {
		case wsOpBinary:
			_, _ = shell.Write(data)
		case wsOpText:
			var msg struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(data, &msg) == nil && msg.Type == "resize" {
				_ = shell.Resize(msg.Cols, msg.Rows)
			}
		}
	}

	close(pingStop)
	ws.Close(1000, "")
	shell.Close()
	cancel()
	wg.Wait()

	s.record(r, me, "pod_shell_end", target, store.ResultOK,
		fmt.Sprintf("duration=%s", time.Since(started).Round(time.Second)))
}

func (s *Server) DeletePod(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeletePod(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ExecPod answers {"output", "exit_code", "commands"}. A command that fails inside
// the pod is still a 200: its output is the answer the person asked for.
func (s *Server) ExecPod(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Container string `json:"container"`
		Command   string `json:"command"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	result, err := s.mgr.Exec(&cmds, r.PathValue("namespace"), r.PathValue("name"), req.Container, req.Command)
	if err != nil {
		writeResult(w, "", cmds, err)
		return
	}
	auditCommands(w, cmds)
	writeJSON(w, http.StatusOK, map[string]any{"output": result.Output, "exit_code": result.ExitCode, "commands": commandsOf(cmds)})
}

// ------------------------------------------------------------- config

func (s *Server) ConfigMaps(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	maps, err := s.mgr.ConfigMaps(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, maps, cmds, err)
}

func (s *Server) ConfigMapData(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	data, err := s.mgr.ConfigMapData(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeResult(w, "", cmds, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "commands": commandsOf(cmds)})
}

func (s *Server) Secrets(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	secrets, err := s.mgr.Secrets(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, secrets, cmds, err)
}

type configRequest struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Data      map[string]string `json:"data"`
}

func (s *Server) CreateConfigMap(w http.ResponseWriter, r *http.Request) {
	var req configRequest
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.CreateConfigMap(&cmds, req.Namespace, req.Name, req.Data)
	writeResult(w, out, cmds, err)
}

func (s *Server) CreateSecret(w http.ResponseWriter, r *http.Request) {
	var req configRequest
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.CreateSecret(&cmds, req.Namespace, req.Name, req.Data)
	writeResult(w, out, cmds, err)
}

func (s *Server) DeleteConfigMap(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteConfigMap(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) DeleteSecret(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteSecret(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- network, storage, events

func (s *Server) Services(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	services, err := s.mgr.Services(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, services, cmds, err)
}

func (s *Server) Ingresses(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	ingresses, err := s.mgr.Ingresses(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, ingresses, cmds, err)
}

// Storage answers like a list, with {"claims", "volumes"} as its items.
func (s *Server) Storage(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	storage, err := s.mgr.Storage(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, storage, cmds, err)
}

func (s *Server) Events(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if text := q.Get("limit"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil {
			writeError(w, http.StatusBadRequest, "limit must be a number")
			return
		}
		limit = n
	}
	var cmds k3s.Commands
	events, err := s.mgr.Events(&cmds, q.Get("namespace"), limit)
	writeList(w, events, cmds, err)
}

func (s *Server) DeleteClaim(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteClaim(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) Topology(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	topo, err := s.mgr.Topology(&cmds, r.URL.Query().Get("namespace"))
	body := map[string]any{
		"topology": topo,
		"commands": commandsOf(cmds),
	}
	if err != nil {
		body["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, body)
}

// ------------------------------------------------------------- helm

func (s *Server) HelmReleases(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	res, err := s.mgr.HelmReleases(&cmds, r.URL.Query().Get("namespace"))
	body := map[string]any{
		"installed": res.Installed,
		"message":   res.Message,
		"releases":  res.Releases,
		"commands":  commandsOf(cmds),
	}
	if err != nil {
		body["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) HelmHistory(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	items, err := s.mgr.HelmHistory(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeList(w, items, cmds, err)
}

func (s *Server) HelmValues(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	all := r.URL.Query().Get("all") == "1" || r.URL.Query().Get("all") == "true"
	out, err := s.mgr.HelmValues(&cmds, r.PathValue("namespace"), r.PathValue("name"), all)
	writeResult(w, out, cmds, err)
}

func (s *Server) HelmManifest(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.HelmManifest(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (s *Server) HelmRollback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Revision int `json:"revision"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.HelmRollback(&cmds, r.PathValue("namespace"), r.PathValue("name"), req.Revision)
	writeResult(w, out, cmds, err)
}

func (s *Server) HelmUpgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Chart       string `json:"chart"`
		Version     string `json:"version"`
		ValuesYAML  string `json:"values_yaml"`
		ReuseValues bool   `json:"reuse_values"`
		ResetValues bool   `json:"reset_values"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.HelmUpgrade(&cmds, k3s.HelmUpgradeRequest{
		Namespace:   r.PathValue("namespace"),
		Name:        r.PathValue("name"),
		Chart:       req.Chart,
		Version:     req.Version,
		ValuesYAML:  req.ValuesYAML,
		ReuseValues: req.ReuseValues,
		ResetValues: req.ResetValues,
	})
	writeResult(w, out, cmds, err)
}
