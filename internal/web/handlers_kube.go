package web

import (
	"io"
	"net/http"
	"strconv"

	"orchestra-node/internal/k3s"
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

// Apply is `kubectl apply` for a manifest from the Deploy page. dry_run asks the
// cluster to check it without changing anything.
func (s *Server) Apply(w http.ResponseWriter, r *http.Request) {
	var req struct {
		YAML   string `json:"yaml"`
		DryRun bool   `json:"dry_run"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.Apply(&cmds, req.YAML, req.DryRun)
	writeResult(w, out, cmds, err)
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
