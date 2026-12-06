package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"orchestra-node/internal/k3s"
	"orchestra-node/internal/store"
)

// Server holds what every request needs. Only one long task (install, upgrade,
// drain, ...) runs at a time: two of them editing config.yaml or restarting k3s
// together would leave it in a state nobody chose.
type Server struct {
	// Version and started fill the line under the tool's name in the sidebar
	// (OD-33). main sets Version; started is when this process began.
	Version string
	started time.Time

	mgr        *k3s.Manager
	db         *sql.DB
	loginLimit *loginLimiter
	clock      func() time.Time // time source for TOTP and sessions; tests may override
	// checks limits how many passwords are being checked at once. bcrypt is slow
	// on purpose, so a flood of logins would keep every CPU busy; the others wait
	// their turn, and give up if it takes too long.
	checks chan struct{}
	anon   *eventCap

	mu   sync.Mutex
	task string // what is running now, "" when idle
}

func NewServer(mgr *k3s.Manager, db *sql.DB) *Server {
	return &Server{
		started:    time.Now(),
		mgr:        mgr,
		db:         db,
		loginLimit: newLoginLimiter(),
		clock:      time.Now,
		checks:     make(chan struct{}, 4),
		anon:       &eventCap{now: time.Now},
	}
}

func (s *Server) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// handler is what a route does once the person is known and allowed.
type handler func(w http.ResponseWriter, r *http.Request, me store.User)

// route is one line of the API. The table in routes() is the whole API, so a
// route cannot be added without saying who may use it, and a test can walk it.
type route struct {
	pattern string
	action  Action
	public  bool // only login: no session needed
	handle  handler
}

func (s *Server) routes() []route {
	return []route{
		{pattern: "POST /api/login", public: true},

		// Own account and sessions (any logged-in role).
		{pattern: "POST /api/logout", action: ActionSelf, handle: s.logout},
		{pattern: "GET /api/me", action: ActionSelf, handle: s.me},
		{pattern: "POST /api/me/password", action: ActionSelf, handle: s.changePassword},
		{pattern: "POST /api/me/totp/reset", action: ActionSelf, handle: s.resetMyTOTP},
		{pattern: "GET /api/me/sessions", action: ActionSelf, handle: s.mySessions},
		{pattern: "POST /api/me/sessions/revoke-others", action: ActionSelf, handle: s.revokeOtherSessions},

		// User management (admin only).
		{pattern: "GET /api/users", action: ActionManageUsers, handle: s.listUsers},
		{pattern: "POST /api/users", action: ActionManageUsers, handle: s.createUser},
		{pattern: "POST /api/users/{id}/role", action: ActionManageUsers, handle: s.setUserRole},
		{pattern: "POST /api/users/{id}/password", action: ActionManageUsers, handle: s.resetUserPassword},
		{pattern: "POST /api/users/{id}/totp-reset", action: ActionManageUsers, handle: s.resetUserTOTP},
		{pattern: "POST /api/users/{id}/disable", action: ActionManageUsers, handle: s.disableUser},
		{pattern: "POST /api/users/{id}/enable", action: ActionManageUsers, handle: s.enableUser},

		// Settings (admin only): the addresses of the other dashboards (OD-34).
		{pattern: "POST /api/settings/links", action: ActionSettings, handle: s.saveLinks},

		{pattern: "GET /api/history", action: ActionView, handle: s.history},



		// Cluster status/config (viewer) and root host/cluster lifecycle (admin).
		{pattern: "GET /api/overview", action: ActionView, handle: s.audited(s.Overview)},
		{pattern: "GET /api/status", action: ActionView, handle: s.audited(s.Status)},
		{pattern: "GET /api/cluster/config", action: ActionView, handle: s.audited(s.Config)},
		{pattern: "POST /api/cluster/token", action: ActionClusterRoot, handle: s.audited(s.Token)},
		{pattern: "POST /api/cluster/kubeconfig", action: ActionClusterRoot, handle: s.audited(s.Kubeconfig)},
		{pattern: "POST /api/cluster/service", action: ActionClusterRoot, handle: s.audited(s.ControlService)},
		{pattern: "POST /api/cluster/install", action: ActionClusterRoot, handle: s.audited(s.Install)},
		{pattern: "POST /api/cluster/upgrade", action: ActionClusterRoot, handle: s.audited(s.Upgrade)},
		{pattern: "POST /api/cluster/uninstall", action: ActionClusterRoot, handle: s.audited(s.Uninstall)},
		{pattern: "POST /api/cluster/traefik", action: ActionClusterRoot, handle: s.audited(s.SetTraefik)},
		{pattern: "POST /api/cluster/fast-node-monitor", action: ActionClusterRoot, handle: s.audited(s.SetFastNodeMonitor)},
		{pattern: "POST /api/workers/script", action: ActionClusterRoot, handle: s.audited(s.WorkerScript)},
		{pattern: "GET /api/workers/reachable", action: ActionClusterRoot, handle: s.audited(s.WorkerReachable)},
		{pattern: "POST /api/workers/ssh-join", action: ActionClusterRoot, handle: s.audited(s.JoinOverSSH)},
		{pattern: "GET /api/cluster/contexts", action: ActionView, handle: s.audited(s.Contexts)},
		{pattern: "POST /api/cluster/contexts", action: ActionClusterRoot, handle: s.audited(s.AddContext)},
		{pattern: "POST /api/cluster/contexts/select", action: ActionClusterRoot, handle: s.audited(s.SelectContext)},
		{pattern: "DELETE /api/cluster/contexts/{id}", action: ActionClusterRoot, handle: s.audited(s.DeleteContext)},
		{pattern: "GET /api/cluster/snapshots", action: ActionView, handle: s.audited(s.EtcdSnapshots)},
		{pattern: "POST /api/cluster/snapshots", action: ActionClusterRoot, handle: s.audited(s.CreateEtcdSnapshot)},
		{pattern: "DELETE /api/cluster/snapshots/{name}", action: ActionClusterRoot, handle: s.audited(s.DeleteEtcdSnapshot)},

		// Nodes (view for viewer, cordon/drain for operator, delete for admin).
		{pattern: "GET /api/nodes", action: ActionView, handle: s.audited(s.Nodes)},
		{pattern: "GET /api/nodes/{name}/describe", action: ActionView, handle: s.audited(s.DescribeNode)},
		{pattern: "POST /api/nodes/{name}/cordon", action: ActionOperate, handle: s.audited(s.CordonNode)},
		{pattern: "POST /api/nodes/{name}/uncordon", action: ActionOperate, handle: s.audited(s.UncordonNode)},
		{pattern: "POST /api/nodes/{name}/drain", action: ActionOperate, handle: s.audited(s.DrainNode)},
		{pattern: "DELETE /api/nodes/{name}", action: ActionClusterRoot, handle: s.audited(s.DeleteNode)},

		// Namespaces.
		{pattern: "GET /api/namespaces", action: ActionView, handle: s.audited(s.Namespaces)},
		{pattern: "POST /api/namespaces", action: ActionOperate, handle: s.audited(s.CreateNamespace)},
		{pattern: "DELETE /api/namespaces/{name}", action: ActionOperate, handle: s.audited(s.DeleteNamespace)},

		// Workloads & Deploy.
		{pattern: "GET /api/workloads", action: ActionView, handle: s.audited(s.Workloads)},
		{pattern: "GET /api/workloads/{namespace}/{kind}/{name}/describe", action: ActionView, handle: s.audited(s.DescribeWorkload)},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/scale", action: ActionOperate, handle: s.audited(s.ScaleWorkload)},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/restart", action: ActionOperate, handle: s.audited(s.RestartWorkload)},
		{pattern: "DELETE /api/workloads/{namespace}/{kind}/{name}", action: ActionOperate, handle: s.audited(s.DeleteWorkload)},
		{pattern: "GET /api/workloads/{namespace}/{kind}/{name}/history", action: ActionView, handle: s.audited(s.WorkloadHistory)},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/undo", action: ActionOperate, handle: s.audited(s.UndoWorkload)},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/image", action: ActionOperate, handle: s.audited(s.SetImage)},
		{pattern: "POST /api/workloads/{namespace}/cronjob/{name}/trigger", action: ActionOperate, handle: s.audited(s.TriggerCronJob)},
		{pattern: "POST /api/apply", action: ActionOperate, handle: s.audited(s.Apply)},

		// Pods.
		{pattern: "GET /api/pods", action: ActionView, handle: s.audited(s.Pods)},
		{pattern: "GET /api/pods/{namespace}/{name}/describe", action: ActionView, handle: s.audited(s.DescribePod)},
		{pattern: "GET /api/pods/{namespace}/{name}/logs", action: ActionView, handle: s.audited(s.PodLogs)},
		{pattern: "POST /api/pods/{namespace}/{name}/logs/stream", action: ActionView, handle: s.audited(s.PodLogsStream)},
		{pattern: "GET /api/pods/{namespace}/{name}/shell", action: ActionOperate, handle: s.ShellPod},
		{pattern: "DELETE /api/pods/{namespace}/{name}", action: ActionOperate, handle: s.audited(s.DeletePod)},
		{pattern: "POST /api/pods/{namespace}/{name}/exec", action: ActionOperate, handle: s.audited(s.ExecPod)},

		// ConfigMaps & Secrets.
		{pattern: "GET /api/configmaps", action: ActionView, handle: s.audited(s.ConfigMaps)},
		{pattern: "GET /api/configmaps/{namespace}/{name}", action: ActionView, handle: s.audited(s.ConfigMapData)},
		{pattern: "POST /api/configmaps", action: ActionOperate, handle: s.audited(s.CreateConfigMap)},
		{pattern: "DELETE /api/configmaps/{namespace}/{name}", action: ActionOperate, handle: s.audited(s.DeleteConfigMap)},
		{pattern: "GET /api/secrets", action: ActionView, handle: s.audited(s.Secrets)},
		{pattern: "POST /api/secrets", action: ActionOperate, handle: s.audited(s.CreateSecret)},
		{pattern: "DELETE /api/secrets/{namespace}/{name}", action: ActionOperate, handle: s.audited(s.DeleteSecret)},

		// Network, Storage, Topology, Events.
		{pattern: "GET /api/services", action: ActionView, handle: s.audited(s.Services)},
		{pattern: "GET /api/ingresses", action: ActionView, handle: s.audited(s.Ingresses)},
		{pattern: "GET /api/storage", action: ActionView, handle: s.audited(s.Storage)},
		{pattern: "DELETE /api/storage/{namespace}/{name}", action: ActionOperate, handle: s.audited(s.DeleteClaim)},
		{pattern: "GET /api/topology", action: ActionView, handle: s.audited(s.Topology)},
		{pattern: "GET /api/events", action: ActionView, handle: s.audited(s.Events)},

		// Helm releases.
		{pattern: "GET /api/helm", action: ActionView, handle: s.audited(s.HelmReleases)},
		{pattern: "GET /api/helm/{namespace}/{name}/history", action: ActionView, handle: s.audited(s.HelmHistory)},
		{pattern: "GET /api/helm/{namespace}/{name}/values", action: ActionOperate, handle: s.audited(s.HelmValues)},
		{pattern: "GET /api/helm/{namespace}/{name}/manifest", action: ActionOperate, handle: s.audited(s.HelmManifest)},
		{pattern: "POST /api/helm/{namespace}/{name}/rollback", action: ActionOperate, handle: s.audited(s.HelmRollback)},
		{pattern: "POST /api/helm/{namespace}/{name}/upgrade", action: ActionOperate, handle: s.audited(s.HelmUpgrade)},

		// Everything else under /api: a person who is not logged in gets the same
		// 401 as for a real route (nothing about the API is learned without a
		// login), and a logged-in one gets a plain 404.
		{pattern: "/api/", action: ActionSelf, handle: notFound},
	}
}

// Routes registers the API.
func (s *Server) Routes(mux *http.ServeMux) {
	for _, rt := range s.routes() {
		switch {
		case rt.public:
			mux.HandleFunc(rt.pattern, s.login)
		default:
			mux.HandleFunc(rt.pattern, s.api(rt.action, rt.handle))
		}
	}
}

// api wraps every route except login: it finds the person behind the session
// cookie (401 if there is none), asks can() whether their role allows the
// action (403 if not), and only then runs the handler. A change from another
// website is already refused before this, by Secure.
//
// A refusal is written to History, so it can be seen who tried what.
func (s *Server) api(action Action, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		me, err := s.sessionUser(r)
		if errors.Is(err, store.ErrNotFound) {
			s.recordCapped(r, store.User{}, "unauthenticated", store.ResultRefused, r.Method+" "+r.URL.Path)
			writeError(w, http.StatusUnauthorized, "Log in first.")
			return
		}
		if err != nil {
			serverError(w, "check the session", err)
			return
		}
		if !can(me, action) {
			s.record(r, me, string(action), "", store.ResultRefused, r.Method+" "+r.URL.Path)
			writeError(w, http.StatusForbidden, "Your role is not allowed to do that.")
			return
		}
		h(w, r, me)
	}
}

func notFound(w http.ResponseWriter, r *http.Request, me store.User) {
	writeError(w, http.StatusNotFound, "There is nothing at that address.")
}

// record writes one line of History. A failure to write is logged and
// otherwise ignored: the action it describes has already happened (or been
// refused), and failing the request now would not undo it.
func (s *Server) record(r *http.Request, who store.User, action, target, result, detail string) {
	if len(detail) > maxDetail {
		detail = detail[:maxDetail]
	}
	err := store.AddEvent(s.db, store.Event{
		UserID: who.ID, Username: who.Username,
		Action: action, Target: target, Result: result, Detail: detail,
		IP: clientIP(r),
	})
	if err != nil {
		slog.Error("write history", "err", err)
	}
}

// maxDetail is as long as a line of History may be. The commands of a task are
// written in full, so it is generous; it is still a limit, because the text
// comes from a request.
const maxDetail = 2000

// recordCapped is record for requests nobody is logged in for (who is the zero
// User, or the account a login was refused for), within the cap of eventCap.
func (s *Server) recordCapped(r *http.Request, who store.User, action, result, detail string) {
	if !s.anon.allow() {
		return
	}
	s.record(r, who, action, "", result, detail)
}

// ------------------------------------------------------------- requests

// readJSON reads a small JSON body. The cap stops anyone from making the
// server read a huge one. (readBody in handlers.go is the same for a manifest,
// which may be longer.)
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "The request is not valid JSON.")
		return false
	}
	return true
}

func serverError(w http.ResponseWriter, what string, err error) {
	slog.Error(what, "err", err)
	writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// fromLocalProxy: Caddy runs on this machine, so a request that came from
// loopback may carry X-Forwarded-For. From anywhere else the header is a
// client's own claim and is ignored.
func fromLocalProxy(r *http.Request) bool {
	ip := net.ParseIP(remoteIP(r))
	return ip != nil && ip.IsLoopback()
}

// clientIP is the address of the person, for the login limiter and History.
// Caddy puts the real address last in X-Forwarded-For; an empty last entry
// (a trailing comma) is skipped rather than recorded as "".
func clientIP(r *http.Request) string {
	if fromLocalProxy(r) {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			parts := strings.Split(forwarded, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	return remoteIP(r)
}

type userContextKey struct{}

// userFromContext is the person behind the request, put there by audited().
// The k3s handlers read it for the password check and for History.
func userFromContext(r *http.Request) (store.User, bool) {
	u, ok := r.Context().Value(userContextKey{}).(store.User)
	return u, ok
}

// isSecureOrLocal reports whether the request arrived over HTTPS (directly or
// through Caddy on loopback) or directly from 127.0.0.1 / ::1.
func isSecureOrLocal(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !fromLocalProxy(r) {
		return false
	}
	proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if proto != "" {
		return strings.EqualFold(proto, "https")
	}
	return r.Header.Get("X-Forwarded-For") == ""
}
