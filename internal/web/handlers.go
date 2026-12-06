package web

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"orchestra-node/internal/k3s"
	"orchestra-node/internal/store"
)

// commandsOf turns the commands of a request into JSON: always a list, never null.
func commandsOf(cmds k3s.Commands) []string {
	if cmds == nil {
		return []string{}
	}
	return cmds
}

// writeList answers a list, with the commands that filled it (show-command mode,
// OD-02). When kubectl fails (k3s is stopped, say) the answer is still 200, with
// an empty list and the reason: that is a normal state of a machine whose cluster
// is being installed, not an error of the dashboard, and the page shows the
// reason in place of the table.
func writeList(w http.ResponseWriter, items any, cmds k3s.Commands, err error) {
	body := map[string]any{"items": items, "commands": commandsOf(cmds)}
	if err != nil {
		body["items"] = []any{}
		body["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, body)
}

// writeResult answers an action: {"output": "...", "commands": [...]}, with what
// kubectl said and what was run. A failure is 400 with "error", and with the
// commands too: seeing the command that failed is half of understanding why.
func writeResult(w http.ResponseWriter, output string, cmds k3s.Commands, err error) {
	auditCommands(w, cmds)
	if err != nil {
		auditDetail(w, err.Error())
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "commands": commandsOf(cmds)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"output": output, "commands": commandsOf(cmds)})
}

// readBody decodes the JSON of a request, up to 1 MB (a manifest can be long, but
// nothing here needs more).
func readBody(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "The request is not valid JSON.")
		return false
	}
	return true
}

// ------------------------------------------------------------- long tasks

func (s *Server) acquire(task string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.task != "" {
		return false
	}
	s.task = task
	return true
}

func (s *Server) release() {
	s.mu.Lock()
	s.task = ""
	s.mu.Unlock()
}

func (s *Server) running() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.task
}

// stream runs a task and sends what it prints to the browser as it happens. It
// is a POST: a task changes the machine, and a GET (which an image tag on any
// page could make) must never do that. The commands of a task are not collected:
// each one is printed in the log as "$ command", right before its output.
//
// The task is not tied to the request. If the person closes the window the task
// goes on, because a half-finished install is worse than a finished one.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, task string, run func(out io.Writer) error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming is not supported here.")
		return
	}
	if !s.acquire(task) {
		writeError(w, http.StatusConflict, "Another task is running: "+s.running()+". Wait for it to finish.")
		return
	}
	defer s.release()
	auditHandled(w)

	me, _ := userFromContext(r)
	s.record(r, me, "POST "+r.URL.Path+" (start)", "", store.ResultOK, task)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	out := &sseWriter{w: w, flusher: flusher}
	err := run(out)
	out.finish(err)

	result, detail := store.ResultOK, task
	if err != nil {
		result = store.ResultFailed
		detail = task + ": " + err.Error()
	}
	s.record(r, me, "POST "+r.URL.Path+" (end)", "", result, historyDetail(detail, out.commands))
}

// ------------------------------------------------------------- cluster

func (s *Server) Status(w http.ResponseWriter, r *http.Request) {
	status := s.mgr.Status()
	writeJSON(w, http.StatusOK, status)
}

// Token and Kubeconfig never carry commands (what they would show is the secret),
// and both require the current user's password again (K2).
func (s *Server) Token(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	token, err := s.mgr.Token()
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (s *Server) Kubeconfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Server   string `json:"server"`
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	config, err := s.mgr.Kubeconfig(req.Server)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="k3s-kubeconfig.yaml"`)
	_, _ = io.WriteString(w, config)
}

func (s *Server) Config(w http.ResponseWriter, r *http.Request) {
	config, err := s.mgr.Config()
	// Read with os.ReadFile, but `cat` is how a person looks at it.
	writeResult(w, config, k3s.Commands{"cat " + k3s.ConfigFile}, err)
}

func (s *Server) ControlService(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.ControlService(&cmds, req.Action)
	writeResult(w, out, cmds, err)
}

func (s *Server) Install(w http.ResponseWriter, r *http.Request) {
	var opts k3s.InstallOptions
	if !readBody(w, r, &opts) {
		return
	}
	if err := opts.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.stream(w, r, "installing k3s", func(out io.Writer) error { return s.mgr.Install(opts, out) })
}

func (s *Server) Upgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if !readBody(w, r, &req) {
		return
	}
	s.stream(w, r, "upgrading k3s", func(out io.Writer) error { return s.mgr.Upgrade(req.Version, out) })
}

func (s *Server) Uninstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	s.stream(w, r, "uninstalling k3s", s.mgr.Uninstall)
}

func (s *Server) SetTraefik(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enable bool `json:"enable"`
	}
	if !readBody(w, r, &req) {
		return
	}
	s.stream(w, r, "changing Traefik", func(out io.Writer) error { return s.mgr.SetTraefik(req.Enable, out) })
}

func (s *Server) SetFastNodeMonitor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enable bool `json:"enable"`
	}
	if !readBody(w, r, &req) {
		return
	}
	s.stream(w, r, "changing node detection", func(out io.Writer) error { return s.mgr.SetFastNodeMonitor(req.Enable, out) })
}

// WorkerScript answers the join script itself, token included: that is what the
// person asked for, to paste on the worker. Because the script contains the
// raw cluster join token, it requires the current user's password again.
func (s *Server) WorkerScript(w http.ResponseWriter, r *http.Request) {
	var req struct {
		k3s.WorkerScriptOptions
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !s.confirmPassword(w, r, req.Password) {
		return
	}
	script, err := s.mgr.WorkerScript(req.WorkerScriptOptions)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"script": script})
}

func (s *Server) WorkerReachable(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	port := 22
	if text := q.Get("port"); text != "" {
		n, err := strconv.Atoi(text)
		if err != nil {
			writeError(w, http.StatusBadRequest, "port must be a number")
			return
		}
		port = n
	}
	ok, err := s.mgr.CheckSSHReachable(q.Get("host"), port)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reachable": ok})
}

func (s *Server) JoinOverSSH(w http.ResponseWriter, r *http.Request) {
	if !isSecureOrLocal(r) {
		writeError(w, http.StatusForbidden, "SSH join carries a password and is only allowed over HTTPS (or from 127.0.0.1).")
		return
	}
	var opts k3s.SSHJoinOptions
	if !readBody(w, r, &opts) {
		return
	}
	if err := opts.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.stream(w, r, "joining a worker", func(out io.Writer) error { return s.mgr.JoinOverSSH(opts, out) })
}

// ------------------------------------------------------------- cluster contexts & etcd snapshots

func (s *Server) Contexts(w http.ResponseWriter, r *http.Request) {
	items, err := s.mgr.ListContexts()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	activeID := ""
	activeName := ""
	if active, ok := s.mgr.ActiveKubeContext(); ok {
		activeID = active.ID
		activeName = active.Name
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"active_id":   activeID,
		"active_name": activeName,
		"remote":      s.mgr.IsRemote(),
	})
}

func (s *Server) AddContext(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name       string `json:"name"`
		Kubeconfig string `json:"kubeconfig"`
		Context    string `json:"context"`
	}
	if !readBody(w, r, &req) {
		return
	}
	ctx, err := s.mgr.AddContext(req.Name, req.Kubeconfig, req.Context)
	if err != nil {
		auditDetail(w, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	auditDetail(w, "added remote kubeconfig context "+ctx.Name)
	writeJSON(w, http.StatusOK, map[string]any{"context": ctx})
}

func (s *Server) SelectContext(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.mgr.SelectContext(req.ID); err != nil {
		auditDetail(w, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	label := "local"
	if active, ok := s.mgr.ActiveKubeContext(); ok {
		label = active.Name
	}
	auditDetail(w, "switched cluster context to "+label)
	writeJSON(w, http.StatusOK, map[string]any{
		"active": label,
		"remote": s.mgr.IsRemote(),
	})
}

func (s *Server) DeleteContext(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.mgr.DeleteContext(id); err != nil {
		auditDetail(w, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	auditDetail(w, "deleted remote kubeconfig context "+id)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) EtcdSnapshots(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	res, err := s.mgr.EtcdSnapshots(&cmds)
	body := map[string]any{
		"supported": res.Supported,
		"reason":    res.Reason,
		"snapshots": res.Snapshots,
		"commands":  commandsOf(cmds),
	}
	if err != nil {
		body["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) CreateEtcdSnapshot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := s.mgr.CreateEtcdSnapshot(&cmds, req.Name)
	writeResult(w, out, cmds, err)
}

func (s *Server) DeleteEtcdSnapshot(w http.ResponseWriter, r *http.Request) {
	var cmds k3s.Commands
	out, err := s.mgr.DeleteEtcdSnapshot(&cmds, r.PathValue("name"))
	writeResult(w, out, cmds, err)
}
