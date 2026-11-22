package web

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"k3s-manager/internal/k3s"
	"k3s-manager/internal/store"
)

// Handler holds what every request needs. Only one long task (install, upgrade,
// drain, ...) runs at a time: two of them editing config.yaml or restarting k3s
// together would leave it in a state nobody chose.
type Handler struct {
	mgr        *k3s.Manager
	db         *sql.DB
	loginLimit *loginLimiter
	checks     chan struct{}
	now        func() time.Time
	mu         sync.Mutex
	task       string // what is running now, "" when idle
}

func NewHandler(mgr *k3s.Manager, db *sql.DB) *Handler {
	return &Handler{
		mgr:        mgr,
		db:         db,
		loginLimit: newLoginLimiter(),
		checks:     make(chan struct{}, 4),
		now:        time.Now,
	}
}

// ------------------------------------------------------------- answers

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError answers {"error": "..."}, the shape the page reads in errorText().
func writeError(w http.ResponseWriter, status int, message string) {
	if status >= 400 {
		auditDetail(w, message)
	}
	writeJSON(w, status, map[string]string{"error": message})
}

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

func (h *Handler) acquire(task string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.task != "" {
		return false
	}
	h.task = task
	return true
}

func (h *Handler) release() {
	h.mu.Lock()
	h.task = ""
	h.mu.Unlock()
}

func (h *Handler) running() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.task
}

// stream runs a task and sends what it prints to the browser as it happens. It
// is a POST: a task changes the machine, and a GET (which an image tag on any
// page could make) must never do that. The commands of a task are not collected:
// each one is printed in the log as "$ command", right before its output.
//
// The task is not tied to the request. If the person closes the window the task
// goes on, because a half-finished install is worse than a finished one.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request, task string, run func(out io.Writer) error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming is not supported here.")
		return
	}
	if !h.acquire(task) {
		writeError(w, http.StatusConflict, "Another task is running: "+h.running()+". Wait for it to finish.")
		return
	}
	defer h.release()
	auditHandled(w)

	user := ""
	if u, ok := userFromContext(r); ok {
		user = u.Username
	}
	ip := clientIP(r)
	h.writeAudit(store.AuditEntry{
		User:   user,
		IP:     ip,
		Action: "POST " + r.URL.Path + " (start)",
		Status: "ok",
		Detail: task,
	})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	out := &sseWriter{w: w, flusher: flusher}
	err := run(out)
	out.finish(err)

	endStatus, detail := "ok", task
	if err != nil {
		endStatus = "error"
		detail = task + ": " + err.Error()
	}
	h.writeAudit(store.AuditEntry{
		User:     user,
		IP:       ip,
		Action:   "POST " + r.URL.Path + " (end)",
		Status:   endStatus,
		Detail:   detail,
		Commands: out.commands,
	})
}

// ------------------------------------------------------------- cluster

func (h *Handler) Status(w http.ResponseWriter, r *http.Request) {
	status := h.mgr.Status()
	writeJSON(w, http.StatusOK, status)
}

// Token and Kubeconfig never carry commands (what they would show is the secret),
// and both require the current user's password again (K2).
func (h *Handler) Token(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !h.confirmPassword(w, r, req.Password) {
		return
	}
	token, err := h.mgr.Token()
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": token})
}

func (h *Handler) Kubeconfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Server   string `json:"server"`
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !h.confirmPassword(w, r, req.Password) {
		return
	}
	config, err := h.mgr.Kubeconfig(req.Server)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="k3s-kubeconfig.yaml"`)
	_, _ = io.WriteString(w, config)
}

func (h *Handler) Config(w http.ResponseWriter, r *http.Request) {
	config, err := h.mgr.Config()
	// Read with os.ReadFile, but `cat` is how a person looks at it.
	writeResult(w, config, k3s.Commands{"cat " + k3s.ConfigFile}, err)
}

func (h *Handler) ControlService(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if !readBody(w, r, &req) {
		return
	}
	var cmds k3s.Commands
	out, err := h.mgr.ControlService(&cmds, req.Action)
	writeResult(w, out, cmds, err)
}

func (h *Handler) Install(w http.ResponseWriter, r *http.Request) {
	var opts k3s.InstallOptions
	if !readBody(w, r, &opts) {
		return
	}
	if err := opts.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.stream(w, r, "installing k3s", func(out io.Writer) error { return h.mgr.Install(opts, out) })
}

func (h *Handler) Upgrade(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Version string `json:"version"`
	}
	if !readBody(w, r, &req) {
		return
	}
	h.stream(w, r, "upgrading k3s", func(out io.Writer) error { return h.mgr.Upgrade(req.Version, out) })
}

func (h *Handler) Uninstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !h.confirmPassword(w, r, req.Password) {
		return
	}
	h.stream(w, r, "uninstalling k3s", h.mgr.Uninstall)
}

func (h *Handler) SetTraefik(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enable bool `json:"enable"`
	}
	if !readBody(w, r, &req) {
		return
	}
	h.stream(w, r, "changing Traefik", func(out io.Writer) error { return h.mgr.SetTraefik(req.Enable, out) })
}

func (h *Handler) SetFastNodeMonitor(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enable bool `json:"enable"`
	}
	if !readBody(w, r, &req) {
		return
	}
	h.stream(w, r, "changing node detection", func(out io.Writer) error { return h.mgr.SetFastNodeMonitor(req.Enable, out) })
}

// WorkerScript answers the join script itself, token included: that is what the
// person asked for, to paste on the worker. Because the script contains the
// raw cluster join token, it requires the current user's password again.
func (h *Handler) WorkerScript(w http.ResponseWriter, r *http.Request) {
	var req struct {
		k3s.WorkerScriptOptions
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !h.confirmPassword(w, r, req.Password) {
		return
	}
	script, err := h.mgr.WorkerScript(req.WorkerScriptOptions)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"script": script})
}

func (h *Handler) WorkerReachable(w http.ResponseWriter, r *http.Request) {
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
	ok, err := h.mgr.CheckSSHReachable(q.Get("host"), port)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reachable": ok})
}

func (h *Handler) JoinOverSSH(w http.ResponseWriter, r *http.Request) {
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
	h.stream(w, r, "joining a worker", func(out io.Writer) error { return h.mgr.JoinOverSSH(opts, out) })
}
