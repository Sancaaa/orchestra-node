package web

import (
	"io"
	"net/http"
	"strconv"

	"k3s-manager/internal/k3s"
)

// The handlers for what is inside the cluster. Each one reads the URL, calls the
// manager with a fresh k3s.Commands to collect what it runs, and answers. The
// names in the URL are checked by the manager, which is the one that passes them
// to kubectl.

// ------------------------------------------------------------- overview

func (h *Handler) Overview(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	ov, err := h.mgr.Overview(&cmds)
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

func (h *Handler) Nodes(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	nodes, err := h.mgr.Nodes(&cmds)
	writeList(w, nodes, cmds, err)
}

func (h *Handler) DescribeNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DescribeNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) CordonNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.CordonNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) UncordonNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.UncordonNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) DrainNode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !k3s.ValidName(name) {
		writeError(w, http.StatusBadRequest, "invalid node name")
		return
	}
	h.stream(w, r, "draining "+name, func(out io.Writer) error { return h.mgr.DrainNode(name, out) })
}

func (h *Handler) DeleteNode(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeleteNode(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- namespaces

func (h *Handler) Namespaces(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	namespaces, err := h.mgr.Namespaces(&cmds)
	writeList(w, namespaces, cmds, err)
}

func (h *Handler) CreateNamespace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := h.mgr.CreateNamespace(&cmds, req.Name)
	writeResult(w, out, cmds, err)
}

func (h *Handler) DeleteNamespace(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeleteNamespace(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- workloads

func (h *Handler) Workloads(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	workloads, err := h.mgr.Workloads(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, workloads, cmds, err)
}

func (h *Handler) DescribeWorkload(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DescribeWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) ScaleWorkload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Replicas int `json:"replicas"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := h.mgr.ScaleWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"), req.Replicas)
	writeResult(w, out, cmds, err)
}

func (h *Handler) RestartWorkload(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.RestartWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) DeleteWorkload(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeleteWorkload(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) WorkloadHistory(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.WorkloadHistory(&cmds, r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// UndoWorkload and SetImage are tasks: the change, then `kubectl rollout status`
// until the new pods are ready. The names are checked first, so a bad request is
// a 400 and not a task that fails at once.
func (h *Handler) UndoWorkload(w http.ResponseWriter, r *http.Request) {
	ns, kind, name := r.PathValue("namespace"), r.PathValue("kind"), r.PathValue("name")
	if err := k3s.CheckWorkload(ns, kind, name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.stream(w, r, "rolling back "+name, func(out io.Writer) error { return h.mgr.UndoWorkload(ns, kind, name, out) })
}

func (h *Handler) SetImage(w http.ResponseWriter, r *http.Request) {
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
	h.stream(w, r, "updating "+name, func(out io.Writer) error {
		return h.mgr.SetImage(ns, kind, name, req.Container, req.Image, out)
	})
}

// Apply is `kubectl apply` for a manifest from the Deploy page. dry_run asks the
// cluster to check it without changing anything.
func (h *Handler) Apply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		YAML   string `json:"yaml"`
		DryRun bool   `json:"dry_run"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := h.mgr.Apply(&cmds, req.YAML, req.DryRun)
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- pods

func (h *Handler) Pods(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	pods, err := h.mgr.Pods(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, pods, cmds, err)
}

func (h *Handler) DescribePod(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DescribePod(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) PodLogs(w http.ResponseWriter, r *http.Request) {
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
	out, err := h.mgr.PodLogs(&cmds, r.PathValue("namespace"), r.PathValue("name"), q.Get("container"), tail, q.Get("previous") == "true")
	writeResult(w, out, cmds, err)
}

func (h *Handler) DeletePod(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeletePod(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ExecPod answers {"output", "exit_code", "commands"}. A command that fails inside
// the pod is still a 200: its output is the answer the person asked for.
func (h *Handler) ExecPod(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Container string `json:"container"`
		Command   string `json:"command"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	result, err := h.mgr.Exec(&cmds, r.PathValue("namespace"), r.PathValue("name"), req.Container, req.Command)
	if err != nil {
		writeResult(w, "", cmds, err)
		return
	}
	auditCommands(w, cmds)
	writeJSON(w, http.StatusOK, map[string]any{"output": result.Output, "exit_code": result.ExitCode, "commands": commandsOf(cmds)})
}

// ------------------------------------------------------------- config

func (h *Handler) ConfigMaps(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	maps, err := h.mgr.ConfigMaps(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, maps, cmds, err)
}

func (h *Handler) ConfigMapData(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	data, err := h.mgr.ConfigMapData(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		writeResult(w, "", cmds, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "commands": commandsOf(cmds)})
}

func (h *Handler) Secrets(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	secrets, err := h.mgr.Secrets(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, secrets, cmds, err)
}

type configRequest struct {
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	Data      map[string]string `json:"data"`
}

func (h *Handler) CreateConfigMap(w http.ResponseWriter, r *http.Request) {
	var req configRequest
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := h.mgr.CreateConfigMap(&cmds, req.Namespace, req.Name, req.Data)
	writeResult(w, out, cmds, err)
}

func (h *Handler) CreateSecret(w http.ResponseWriter, r *http.Request) {
	var req configRequest
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := h.mgr.CreateSecret(&cmds, req.Namespace, req.Name, req.Data)
	writeResult(w, out, cmds, err)
}

func (h *Handler) DeleteConfigMap(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeleteConfigMap(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

func (h *Handler) DeleteSecret(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeleteSecret(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}

// ------------------------------------------------------------- network, storage, events

func (h *Handler) Services(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	services, err := h.mgr.Services(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, services, cmds, err)
}

func (h *Handler) Ingresses(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	ingresses, err := h.mgr.Ingresses(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, ingresses, cmds, err)
}

// Storage answers like a list, with {"claims", "volumes"} as its items.
func (h *Handler) Storage(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	storage, err := h.mgr.Storage(&cmds, r.URL.Query().Get("namespace"))
	writeList(w, storage, cmds, err)
}

func (h *Handler) Events(w http.ResponseWriter, r *http.Request) {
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
	events, err := h.mgr.Events(&cmds, q.Get("namespace"), limit)
	writeList(w, events, cmds, err)
}

func (h *Handler) DeleteClaim(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := h.mgr.DeleteClaim(&cmds, r.PathValue("namespace"), r.PathValue("name"))
	writeResult(w, out, cmds, err)
}
