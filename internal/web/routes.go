package web

import "net/http"

type route struct {
	pattern string
	action  Action
	public  bool // only POST /api/login
	handle  http.HandlerFunc
}

func (h *Handler) apiRoutes() []route {
	return []route{
		{pattern: "POST /api/login", public: true, handle: h.Login},

		// Own account & sessions (any logged-in role).
		{pattern: "POST /api/logout", action: ActionSelf, handle: h.Logout},
		{pattern: "GET /api/me", action: ActionSelf, handle: h.Me},
		{pattern: "POST /api/me/password", action: ActionSelf, handle: h.ChangeOwnPassword},
		{pattern: "POST /api/me/totp/reset", action: ActionSelf, handle: h.ResetOwnTOTP},
		{pattern: "GET /api/me/sessions", action: ActionSelf, handle: h.MySessions},
		{pattern: "DELETE /api/me/sessions/{id}", action: ActionSelf, handle: h.RevokeSession},
		{pattern: "POST /api/me/sessions/revoke-others", action: ActionSelf, handle: h.RevokeOtherSessions},

		// User management (admin only).
		{pattern: "GET /api/users", action: ActionManageUsers, handle: h.ListUsers},
		{pattern: "POST /api/users", action: ActionManageUsers, handle: h.CreateUser},
		{pattern: "POST /api/users/{id}/role", action: ActionManageUsers, handle: h.SetUserRole},
		{pattern: "POST /api/users/{id}/password", action: ActionManageUsers, handle: h.ResetUserPassword},
		{pattern: "POST /api/users/{id}/totp-reset", action: ActionManageUsers, handle: h.ResetUserTOTP},
		{pattern: "POST /api/users/{id}/disable", action: ActionManageUsers, handle: h.DisableUser},
		{pattern: "POST /api/users/{id}/enable", action: ActionManageUsers, handle: h.EnableUser},

		// Cluster status/config (viewer) and root host/cluster lifecycle (admin).
		{pattern: "GET /api/overview", action: ActionView, handle: h.Overview},
		{pattern: "GET /api/status", action: ActionView, handle: h.Status},
		{pattern: "GET /api/cluster/config", action: ActionView, handle: h.Config},
		{pattern: "POST /api/cluster/token", action: ActionClusterRoot, handle: h.Token},
		{pattern: "POST /api/cluster/kubeconfig", action: ActionClusterRoot, handle: h.Kubeconfig},
		{pattern: "POST /api/cluster/service", action: ActionClusterRoot, handle: h.ControlService},
		{pattern: "POST /api/cluster/install", action: ActionClusterRoot, handle: h.Install},
		{pattern: "POST /api/cluster/upgrade", action: ActionClusterRoot, handle: h.Upgrade},
		{pattern: "POST /api/cluster/uninstall", action: ActionClusterRoot, handle: h.Uninstall},
		{pattern: "POST /api/cluster/traefik", action: ActionClusterRoot, handle: h.SetTraefik},
		{pattern: "POST /api/cluster/fast-node-monitor", action: ActionClusterRoot, handle: h.SetFastNodeMonitor},
		{pattern: "POST /api/workers/script", action: ActionClusterRoot, handle: h.WorkerScript},
		{pattern: "GET /api/workers/reachable", action: ActionClusterRoot, handle: h.WorkerReachable},
		{pattern: "POST /api/workers/ssh-join", action: ActionClusterRoot, handle: h.JoinOverSSH},

		// Nodes (view for viewer, cordon/drain for operator, delete for admin).
		{pattern: "GET /api/nodes", action: ActionView, handle: h.Nodes},
		{pattern: "GET /api/nodes/{name}/describe", action: ActionView, handle: h.DescribeNode},
		{pattern: "POST /api/nodes/{name}/cordon", action: ActionOperate, handle: h.CordonNode},
		{pattern: "POST /api/nodes/{name}/uncordon", action: ActionOperate, handle: h.UncordonNode},
		{pattern: "POST /api/nodes/{name}/drain", action: ActionOperate, handle: h.DrainNode},
		{pattern: "DELETE /api/nodes/{name}", action: ActionClusterRoot, handle: h.DeleteNode},

		// Namespaces.
		{pattern: "GET /api/namespaces", action: ActionView, handle: h.Namespaces},
		{pattern: "POST /api/namespaces", action: ActionOperate, handle: h.CreateNamespace},
		{pattern: "DELETE /api/namespaces/{name}", action: ActionOperate, handle: h.DeleteNamespace},

		// Workloads & Deploy.
		{pattern: "GET /api/workloads", action: ActionView, handle: h.Workloads},
		{pattern: "GET /api/workloads/{namespace}/{kind}/{name}/describe", action: ActionView, handle: h.DescribeWorkload},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/scale", action: ActionOperate, handle: h.ScaleWorkload},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/restart", action: ActionOperate, handle: h.RestartWorkload},
		{pattern: "DELETE /api/workloads/{namespace}/{kind}/{name}", action: ActionOperate, handle: h.DeleteWorkload},
		{pattern: "GET /api/workloads/{namespace}/{kind}/{name}/history", action: ActionView, handle: h.WorkloadHistory},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/undo", action: ActionOperate, handle: h.UndoWorkload},
		{pattern: "POST /api/workloads/{namespace}/{kind}/{name}/image", action: ActionOperate, handle: h.SetImage},
		{pattern: "POST /api/apply", action: ActionOperate, handle: h.Apply},

		// Pods.
		{pattern: "GET /api/pods", action: ActionView, handle: h.Pods},
		{pattern: "GET /api/pods/{namespace}/{name}/describe", action: ActionView, handle: h.DescribePod},
		{pattern: "GET /api/pods/{namespace}/{name}/logs", action: ActionView, handle: h.PodLogs},
		{pattern: "DELETE /api/pods/{namespace}/{name}", action: ActionOperate, handle: h.DeletePod},
		{pattern: "POST /api/pods/{namespace}/{name}/exec", action: ActionOperate, handle: h.ExecPod},

		// ConfigMaps & Secrets.
		{pattern: "GET /api/configmaps", action: ActionView, handle: h.ConfigMaps},
		{pattern: "GET /api/configmaps/{namespace}/{name}", action: ActionView, handle: h.ConfigMapData},
		{pattern: "POST /api/configmaps", action: ActionOperate, handle: h.CreateConfigMap},
		{pattern: "DELETE /api/configmaps/{namespace}/{name}", action: ActionOperate, handle: h.DeleteConfigMap},
		{pattern: "GET /api/secrets", action: ActionView, handle: h.Secrets},
		{pattern: "POST /api/secrets", action: ActionOperate, handle: h.CreateSecret},
		{pattern: "DELETE /api/secrets/{namespace}/{name}", action: ActionOperate, handle: h.DeleteSecret},

		// Network, Storage, Events, Audit.
		{pattern: "GET /api/services", action: ActionView, handle: h.Services},
		{pattern: "GET /api/ingresses", action: ActionView, handle: h.Ingresses},
		{pattern: "GET /api/storage", action: ActionView, handle: h.Storage},
		{pattern: "DELETE /api/storage/{namespace}/{name}", action: ActionOperate, handle: h.DeleteClaim},
		{pattern: "GET /api/events", action: ActionView, handle: h.Events},
		{pattern: "GET /api/audit", action: ActionView, handle: h.Audit},
	}
}

// Routes wires all API and static routes behind RequireAuth (default-deny for
// /api/* except POST /api/login), Secure (CSP and same-origin checks),
// AuditMiddleware (logs every POST and DELETE), and per-route RBAC checks.
func (h *Handler) Routes(static http.Handler) http.Handler {
	mux := http.NewServeMux()
	if static != nil {
		mux.Handle("GET /", static)
	}
	for _, rt := range h.apiRoutes() {
		if rt.public {
			mux.HandleFunc(rt.pattern, rt.handle)
		} else {
			mux.HandleFunc(rt.pattern, h.requireAction(rt.action, rt.handle))
		}
	}
	return h.RequireAuth(Secure(h.AuditMiddleware(mux)))
}
