# orchestra-node — Roadmap

Each milestone is a **vertical slice**: it ends with a demo that runs end to end. Work through them in order, and don't start the next milestone until every done criterion of the current one is checked. This is the same way of working as headnode's `docs/roadmap.md`, but it is `orchestra-node`'s own roadmap: its decisions are `OD-xx` in [`otherDashboard/decisions.md`](../../decisions.md), never headnode's.

**K0 through K10 are done (including live VPS verification of K1–K6, K8 rename/cleanup, K9 Deploy guardrails/diff/Jobs, and K10 streaming logs, interactive pod shell, and Resource Topology). Next: K11 — Cluster operations: Helm Releases, `etcd-snapshot` & Multi-Context `kubeconfig` (OD-48).**

The one fact behind K2 to K5: the dashboard runs `kubectl`, `systemctl` and the k3s installer **on the machine it runs on**. Deployed on a VPS, the VPS is the k3s control plane, and the dashboard is a web page on the internet that is cluster-admin of it. Nothing of that may be reachable without a login and HTTPS.

---

## K0 — Rebuild in headnode's style (OD-01)
- [x] Go module of its own in `otherDashboard/k3s-manager/`, the web files embedded
- [x] headnode's look: tokens, sidebar, tables without boxes, `<dialog>`s, light and dark, headnode's logo
- [x] `kubectl` with separate arguments only, names checked; no `sh -c` with request data
- [x] Pages: Overview, Nodes, Workloads, Pods, Network, Namespaces, Deploy, Cluster
- [x] Tasks streamed as POST (install, upgrade, uninstall, drain, switches, SSH join), one at a time
- [x] Cross-site POST and DELETE refused, strict CSP
- [x] No kubeconfig: say so, instead of letting kubectl ask `localhost:8080`

**Done when:** on a k3s control node, every page shows the cluster; install, upgrade and uninstall work from the Cluster page; a worker joins by pasted command and by SSH.

## K1 — Show-command mode and the roadmap's days 24 to 26 (OD-02)
- [x] By hand / Will run / Ran on every page, dialog and result; `$ command` lines in task logs; the Commands switch
- [x] Rollout history, undo, change image (followed by `rollout status`)
- [x] Config page: ConfigMaps, Secrets (key names only)
- [x] Storage page: claims and volumes
- [x] Run a command in a pod
- [x] Deploy: envFrom, resources, a local-path volume

**Done when:** `go test ./...` passes; with Commands on, every confirm dialog shows the command before it runs and the result shows the same text after; a task log reads like a terminal; on a real k3s an image is changed and undone, a ConfigMap and a Secret are created and used by a deployment, a volume keeps its data across deleting the pod, and `nslookup kubernetes.default` answers from a pod; no answer ever contains the join token, a Secret's value or an SSH password (browser's network tab).

---

## K2 — Login (needed before anything is public)
The idea: today anyone who reaches the port is cluster-admin (OD-01). Add the smallest login that is still right: users created from the command line, one role (everyone logged in may do everything), cookie sessions. **Infra manager already has this** (`otherDashboard/infra-manager/internal/web/auth.go`, `ratelimit.go`, `cmd/infra-manager/user.go`, decision OD-08): copy its code and its choices, the same way k3s manager copied its UI helpers, rather than share a module.
- [x] `cplane-manager user create <name>`: asks for the password twice without echo, stores a bcrypt hash (`golang.org/x/crypto/bcrypt`, a module already in `go.mod`); `user passwd`, `user disable`, `user list`. Stored in a small JSON file in the data folder (`-data`, default `/var/lib/cplane-manager`, mode `0700`), written to a temporary file and renamed: infra manager uses SQLite, which would be a new dependency here, and a handful of users and sessions do not need a database. If the owner prefers SQLite for this and K3's audit log, that is the decision to write instead.
- [x] `POST /api/login`, `POST /api/logout`, `GET /api/me`; a random 256-bit session token, only its SHA-256 kept; cookie `HttpOnly`, `Secure` always and `SameSite=Strict`, like infra manager (OD-08: behind Caddy the program sees plain HTTP, so "Secure when HTTPS" would mean trusting one more header); sessions end after 7 days and when the password changes
- [x] Every `/api/*` route except login answers `401` without a session: default-deny in one middleware, not a check per handler
- [x] Login page (centered form, like headnode's) and Log out in the sidebar; the page goes back to the login form on any `401`
- [x] A growing delay after failed logins, per address
- [x] The kubeconfig download and the token dialog ask for the password again (they give full control of the cluster)
- [x] A decision entry (the next free OD number) and tests: the middleware refuses every route without a cookie, the delay, the hash check

**Done when:** without logging in, every `/api/*` answers `401` (try them with curl, including the tasks); a wrong password three times is slower each time; logging out ends the session; changing the password logs out the other browser; the dashboard still works as before once logged in.

## K3 — Audit log
The idea: on a public machine, "who uninstalled the cluster at 3 am" must have an answer.
- [x] Every POST and DELETE, and every task's start and end, is written with the time, the user, the address and the commands it ran (the `commands` K1 already collects), to `audit.log` in the data folder, one JSON object per line
- [x] Secrets never reach the log: the same rules as the commands (no Secret values, no token, no SSH password)
- [x] **Audit** page: the newest entries, a filter box; Login and failed login are entries too
- [x] The file is rotated by size (keep the last few), so it cannot fill the disk

**Done when:** scaling, deleting a pod, starting a drain and a failed login each appear on the Audit page with the user and the command; the log file has no Secret value after creating a Secret.

## K4 — Deploy on a VPS behind HTTPS
The idea: the same as headnode's and infra manager's `docs/deploy.md`. The program listens on `127.0.0.1` only, Caddy in front of it does HTTPS, and one script sets it up. Copy infra manager's `start.sh` (`sudo sh start.sh`, `start.sh admin`, `start.sh caddy DOMAIN`) and its `docs/deploy.md`, and change what differs below.
- [x] `-addr` flag, default `127.0.0.1:8080` (it is `0.0.0.0` today); `-service install` writes it into the unit
- [x] Behind Caddy: believe `X-Forwarded-For` only from `127.0.0.1` (the login delay must count the real address, not Caddy's); the Origin check compares with the public host name
- [x] `deploy/Caddyfile` (reverse proxy, HSTS) and `start.sh`: install Go if missing, build, install `/usr/local/bin/cplane-manager`, the service, the first user, Caddy for a given domain
- [x] **The service runs as root**, unlike headnode's and infra manager's: it runs `systemctl` on k3s, writes `/etc/rancher/k3s` and runs the installer. So it gets only the systemd hardening that does not break that (`PrivateTmp`, `NoNewPrivileges`, `ProtectKernelTunables`), and the README says plainly that the login is what protects root on the VPS
- [x] **Ports 80 and 443: Caddy or Traefik, not both.** k3s's Traefik takes 80 and 443 on every node, and Caddy needs them for the dashboard's certificate. On the VPS the Install for a public server choice turns Traefik off, and Caddy is the one entry: the dashboard, and a domain per app routed by Caddy to a NodePort. (The other way, the dashboard behind Traefik as an Ingress, needs a Service without a selector pointing at the host, and a certificate manager in the cluster: more to explain, not now.) The Deploy page's Ingress mode then says that Traefik is off and offers NodePort instead
- [x] The k3s install on a VPS: an **Install for a public server** choice that writes `tls-san` with the domain and the public address, `node-external-ip`, `disable: traefik`, and turns off the Proxmox container option; the Install dialog says which ports to open
- [x] The kubeconfig download offers the domain as the server address
- [x] `docs/deploy.md`: the VPS size (k3s needs at least 2 GB of memory for a server with workloads), DNS, the firewall table below, updating, removing
- [x] The SSH join only over HTTPS (it carries a password); refused, with the reason, over plain HTTP from anywhere but `127.0.0.1`

| Port | Open to | For |
|---|---|---|
| 22/tcp | you | ssh |
| 80, 443/tcp | everyone | Caddy: the dashboard, and the apps it routes to NodePorts |
| 30000–32767/tcp | nobody, or only what you publish | NodePorts: Caddy reaches them on the same machine |
| 6443/tcp | the workers only | the Kubernetes API: workers join and talk to it |
| 51820/udp | the workers only | WireGuard between nodes (K5) |
| 8080/tcp | **nobody** | the dashboard itself, only Caddy on the same machine |
| 10250/tcp | **nobody** from outside | kubelet; k3s reaches it through its own agent tunnel |

**Done when:** on a fresh VPS, `start.sh` and one domain give `https://k3s.example.com` with a login; `http://<vps-ip>:8085` (or `:8080` before K6) does not answer from outside; k3s installed from the Cluster page has the domain in its certificate, and `kubectl --kubeconfig <downloaded file> get nodes` works from the laptop over the internet.

## K5 — Workers behind NAT (home and Proxmox) joining a VPS
The idea: the owner's workers are Proxmox containers at home, behind a router; the control plane is now on the internet. A worker can always reach the VPS, but not the other way round, so the cluster's network must go in that direction.
- [x] Install for a public server uses `flannel-backend: wireguard-native` (pod traffic between nodes encrypted and over one UDP port) and `node-external-ip`; a decision entry (the next free OD number) on why not VXLAN over the internet (it is unencrypted, and needs UDP 8472 open both ways), and why not a separate VPN such as Tailscale (one more thing to install on every node)
- [x] The join command gets `--node-external-ip` when the worker has a public address, and a note when it has none (it is behind NAT: fine, it dials out)
- [x] Nodes page: each node's internal and external address, and whether the WireGuard link is up (from the node's annotations)
- [x] Add worker: the SSH join is offered only when the worker can be reached from the VPS (a quick TCP check on its SSH port); otherwise only the command to paste
- [x] `docs/deploy.md`: a section for a home worker (outbound 6443/tcp and 51820/udp are enough), and the limits: pods on two NAT-ed sites cannot reach each other directly

**Done when:** a Proxmox container at home joins the VPS cluster with the pasted command; a pod scheduled on it is Running; Logs and Run a command work on that pod from the dashboard (through the k3s agent tunnel); a Service on the VPS reaches the pod on the home worker.

---

## K6 — Operational standards: SQLite, RBAC, Users and ecosystem parity (OD-21)
The idea: raise `k3s-manager` to the same operational standard as `infra-manager` without unnecessary complexity. Move auth and audit out of flat JSON/JSONL files into SQLite, introduce global 3-tier roles (`viewer < operator < admin`) so day-to-day users are not root on the VPS, add Users and Profile pages in the web UI, and align runtime conventions (Go `1.27.4`, `log/slog`, graceful shutdown, and a non-colliding default port `127.0.0.1:8085`).
- [x] **SQLite storage (`modernc.org/sqlite`, approved in OD-21):** replace `auth.json` and rotated `audit.log` with `<data>/k3s-manager.db` (mode `0600`, `WAL`, `busy_timeout(5000)`, `foreign_keys(1)`, `SetMaxOpenConns(1)`), with numbered migrations for `users`, `sessions`, and `audit_log` (cursor/offset pagination + search filter, no 1 MB scanner limit or 20 MB rotation cap). Support one-time import of existing `auth.json` users on first start if present.
- [x] **Keep `User=root` on `cplane-manager.service`, enforce 3-tier global RBAC (`viewer < operator < admin`):**
  - One central permission map (`internal/web/permissions.go`) mapping every `/api/*` route to its minimum role, verified by a route-walker test:
    - **`viewer`**: read-only views (Overview, Nodes, Workloads, Pods including logs/describe, Network, Config without Secret values, Storage, Namespaces, Audit).
    - **`operator`**: everything `viewer` can do plus daily cluster operations (scale, restart, rollout image/undo, delete pod, `kubectl exec`, apply/Deploy, ConfigMap/Secret/PVC create/delete, namespace create/delete, node cordon/drain).
    - **`admin`**: everything `operator` can do plus host/cluster-root actions (`install`/`upgrade`/`uninstall`, `systemctl` start/stop/restart, Traefik and fast-node-monitor toggles, `token`, `kubeconfig`, `worker script`, `ssh-join`, delete node) and user management.
  - Keep password re-authentication for cluster credentials (`token`, `kubeconfig`, `worker script`) and add it to destructive `uninstall`.
- [x] **Web UI for Users & Profile (same pattern as `infra-manager`):**
  - **Users** page (admin only): list users, create user, change role, reset password, reset OTP, enable/disable, with an atomic SQL last-admin guard preventing self-lockout or disabling the last active admin.
  - **Profile** page (any logged-in user): change own password (revokes other sessions), reset own TOTP authenticator (requires current password + valid one-time code, revokes all sessions), view active sessions, revoke individual or all other sessions.
  - **Mandatory RFC 6238 TOTP for all users:** first login prompts Base32 secret / `otpauth://` URI enrollment before issuing a session cookie; subsequent logins require a fresh 6-digit code with atomic per-step replay protection and shared rate limiting.
  - Keep CLI `user create --admin <name>` (and `passwd`/`totp-reset`/`disable`/`enable`/`list`) for initial VPS bootstrap and lockout recovery.
- [x] **Ecosystem parity (`k3s-manager` only):**
  - Bump `go.mod` to Go `1.27.4`.
  - Replace stdlib `log.Printf` with structured `log/slog`.
  - Add graceful shutdown (`SIGINT`/`SIGTERM` via `signal.NotifyContext` + `srv.Shutdown` with timeout + `db.Close()`).
  - Change default `-addr` from `127.0.0.1:8080` to **`127.0.0.1:8085`** (avoiding port collision with `headnode` on `:8080`, alongside `infra-manager` on `:8095`) and update `deploy/Caddyfile`, `start.sh`, `internal/service/service.go`, `docs/deploy.md`, and `README.md`.

**Done when:** `go test -count=1 ./...` and `go vet ./...` pass; the route-walker test verifies `401` (unauthenticated) and `403` (wrong role) on every `/api/*` route; a `viewer` cannot scale/exec/install, an `operator` can scale/exec/deploy but cannot access Cluster root actions or Users, and an `admin` manages users and cluster lifecycle from the UI; CLI and server share SQLite cleanly without lost updates; the server listens on `127.0.0.1:8085` by default and shuts down cleanly on `SIGTERM`.

## K7 — Polling efficiency, `kubectl` test harness and live VPS verification (OD-21)
The idea: keep `kubectl` CLI (never add `client-go`, so Show-Command mode remains exact and dependency footprint stays tiny), eliminate wasted subprocesses during UI polling, raise backend test coverage with a fake `kubectl` harness, and complete live VPS verification across K1–K6.
- [x] **Reduce Overview subprocess storm (YAGNI, no `client-go`):**
  - Add a consolidated `GET /api/overview` (or reuse fetched data within a single handler call) and tune UI auto-refresh cadence to a calmer interval (e.g., 10–15s like `infra-manager`) so one browser tab does not spawn 10 OS subprocesses every 5 seconds.
  - Avoid pulling full Secret values on every Config poll where unnecessary (e.g., `-o custom-columns` or metadata-only listing if clean and compatible with Show-Command mode).
- [x] **Fake/stub `kubectl` test harness (same pattern as `infra-manager`):**
  - Add unit/integration tests using a lightweight stub `kubectl` executable covering `internal/k3s` JSON parsers (`nodes`, `workloads`, `pods`, `network`, `storage`, `configmaps`, `events`) and `internal/web/handlers_kube.go` (including error envelopes, RBAC enforcement, and `409 Conflict` single-task lock).
- [x] **Live VPS verification (K1–K6):**
  - Run through the end-to-end "Done when" checks for K1 through K6 on a real VPS + NAT-ed worker (verified working on live VPS).
  - Verify whether `ProtectKernelTunables=true` in `cplane-manager.service` interferes with `get.k3s.io` / `sysctl` during live k3s install, and adjust the unit file + `docs/deploy.md` if needed.

**Done when:** `go test -count=1 ./...` covers `internal/k3s` parsers and `handlers_kube.go` via the stub harness with zero skipped core logic; Overview polling triggers a single lightweight request on a 10–15s cadence; and K1–K6 are verified end-to-end on a live VPS and checked off in this roadmap.

---

## K8 — Tech debt cleanup, `orchestra-node` rename & UX parity (OD-48)
The idea: pay down accumulated naming and UI debt **first** before adding new Kubernetes features, aligning `orchestra-node` with `infra-node` and `headnode`.

- [x] **Backend & service rename (`k3s-manager` / `cplane-manager` → `orchestra-node`):**
  - Rename Go module in `go.mod` (`k3s-manager` → `orchestra-node`) and update all internal imports (`internal/*`, `cmd/*`).
  - Move `cmd/server/` to `cmd/orchestra-node/` and update `otherDashboard/kit/kit.json` (`"module": "orchestra-node"`, `cmd/orchestra-node/password*.go`), verifying `kitcheck` stays at `0 to fix`.
  - Rename binary, systemd unit, system paths, and DB filename: `/usr/local/bin/orchestra-node`, `orchestra-node.service`, `/var/lib/orchestra-node`, `orchestra-node.db`. Note: `orchestra-node` contains no `"k3s"` substring, so `k3s-killall.sh` / `k3s-uninstall.sh` will not terminate it.
  - Provide safe upgrade compatibility in `service install` and `store`: detect/stop legacy `cplane-manager.service` and migrate/reuse existing `/var/lib/cplane-manager/k3s-manager.db` cleanly so live VPS upgrades do not lose users or history.
  - Drop dead legacy code/tables left over from OD-40 once verified (`audit_log` migration drop + removing unused `audit_test` remnants, keeping `audit.go`'s `audited()` adapter if still used by `server.go`), and update `start.sh`, `deploy/Caddyfile`, `README.md`, and `docs/deploy.md`.
- [x] **Move `Show commands` toggle from sidebar to `Settings`:**
  - Remove the **Show commands** toggle from `#sidebar-foot` (leaving `userBlock()` cleanly at the bottom of the sidebar, matching `infra-node`).
  - Add an **Interface** section in **Settings** (`renderSettings`) housing **Show commands** (`localStorage` key `orchestra-node-commands` with one-time fallback read from `k3s-manager.show-commands`), keeping **By hand / Will run / Ran** working when enabled. Make it available/clear per browser preference (or under Profile/Settings consistently).
- [x] **Structured, collapsible sidebar (matching `headnode` & `infra-node`):**
  - Replace the flat 8-item list + `Tools` section with a clean, niche-focused Kubernetes navigation hierarchy:
    - Primary top views: `Overview`, `Nodes`
    - Collapsible sidebar groups (dropdowns, keeping the sidebar compact):
      - **Workloads**: `Workloads`, `Pods`, `Deploy`
      - **Resources**: `Network`, `Config`, `Storage`, `Namespaces`
    - `Other dashboards` (positioned *before* `Admin`, matching `headnode` & `infra-node`)
    - `Admin` (`.nav-label`): `Cluster`, `History`, `Users`, `Settings` (preserving RBAC visibility so `viewer`/`operator` still see `History` without exposing admin-only routes).
- [x] **Frontend modularization (zero build step):**
  - Split large sections (`Deploy`, `Cluster`) out of monolithic `web/static/app.js` into deferred `<script defer>` modules (`web/static/deploy.js`, etc.) verified by `web/embed_test.go` and `kitcheck`, keeping `app.js` maintainable before adding K9–K11 UI.

**Done when:** `go vet ./...`, `go test -count=1 ./...`, `node --check web/static/*.js`, and `kitcheck` all pass; zero stale `k3s-manager` / `cplane-manager` names remain outside explicit legacy-migration paths; the sidebar uses structured collapsible groups with `Other dashboards` before `Admin`; and **Show commands** lives in **Settings** instead of the sidebar footer.

---

## K9 — Deploy safety: Manifest Guardrails, `kubectl diff` & Jobs/CronJobs (OD-48)
The idea: bring `infra-node`-grade safety guardrails and preview diffs to Kubernetes manifests, and cover batch workloads.

- [x] **Manifest Guardrails engine (`internal/k3s` + `Deploy` UI):**
  - Parse YAML manifests server-side (stdlib YAML/JSON multi-document parser in `internal/k3s/guardrails.go`, zero new dependencies) before `Apply` to emit structured **Pass / Warning / Blocked** findings: warn/confirm on `privileged: true`, `hostNetwork` / `hostPID` / `hostPath`, `:latest` image tags (and untagged images), running as UID `0`, and missing CPU/memory requests & limits; audit acknowledged warnings in `History`.
- [x] **Real `kubectl diff` preview (`Deploy`):**
  - Add a **Diff preview** step (`kubectl diff -f -`) alongside `--dry-run=server` so operators see exact field-level changes before applying updates to existing resources.
- [x] **Jobs & CronJobs (`Workloads`):**
  - Extend `Workloads` (`internal/k3s/workloads.go` + UI) to list `Job` and `CronJob` resources, inspect completions/schedule/last-run, trigger a manual run (`kubectl create job --from=cronjob/<name>`), and delete completed/failed jobs.

**Done when:** `Deploy` flags risky manifest specs with explicit confirmation recorded in `History`, shows `kubectl diff` output on updates, and `Workloads` supports viewing, triggering, and deleting `Job`/`CronJob` resources with `kubetest` coverage.

---

## K10 — Live observability: Streaming Logs, Interactive Pod Shell & Resource Topology (OD-48)
The idea: remove the friction of manual terminal checks for pod debugging and visualize Kubernetes resource wiring.

- [x] **Live streaming pod logs (`kubectl logs -f`):**
  - Stream container logs over POST SSE (reusing `internal/web/sse.go` and bounded timeouts) with pause/auto-scroll and `--previous` support.
- [x] **Interactive pod shell (`xterm.js`, admin/operator audited):**
  - Optional interactive WebSocket PTY terminal into a pod (`kubectl exec -it`) using vendored `xterm.js` (matching `headnode`), audited on session start/end, keeping existing non-interactive one-shot `exec` as a lightweight fallback.
- [x] **Read-only Resource Topology view:**
  - Visualize `Ingress → Service → Workload / Pod → PVC` relationships per namespace so routing/endpoint issues (like 502s or unbound PVCs) are visible at a glance.

**Done when:** streaming logs work cleanly over Caddy without buffering stalls, interactive pod exec respects RBAC and audits sessions, and Topology renders live relationships from cluster resources.

---

## K11 — Cluster operations: Helm Releases, `etcd-snapshot` & Multi-Context `kubeconfig` (OD-48)
The idea: complete real-world k3s cluster operations while staying strictly within the Kubernetes domain.

- [ ] **Helm releases viewer & safe upgrades:**
  - Read-only listing of Helm releases (`helm list -A -o json`) with status, chart/app version, and values/manifest inspection; optional upgrade/rollback when `helm` binary is present (graceful degradation if `helm` is not installed).
- [ ] **Cluster backups (`k3s etcd-snapshot`):**
  - List, create, and manage `k3s etcd-snapshot` snapshots from the **Cluster** page (for HA/embedded-etcd or supported k3s setups, with clear capability notice on SQLite single-node installs).
- [ ] **Multi-context / Remote `kubeconfig` switcher (optional):**
  - Allow managing additional Kubernetes clusters via explicit `kubeconfig` contexts (`--kubeconfig` / `--context`, encrypted/stored with `0600` in `<data>`) so `orchestra-node` can inspect/operate remote clusters without requiring local `systemctl`.

**Done when:** Helm releases (when `helm` is installed) and `etcd-snapshot` actions work end-to-end with `History` auditing, and remote `kubeconfig` contexts degrade `Cluster` systemd controls cleanly to read-only/remote mode.

---

## After the MVP (not scheduled)
To be chosen later by the owner:
- **Namespace-scoped RBAC:** viewer or operator permissions scoped to specific namespaces (matching group-scoped RBAC in `headnode`).
- **Non-Kubernetes orchestrators (Docker Swarm, Nomad, etc.) — explicitly NOT planned:** single-host Docker/Compose belongs in `headnode`, VM/LXC + Ansible/Terraform belongs in `infra-node`, and CI/CD belongs in `factory-node`. `orchestra-node` stays focused on k3s / Kubernetes.
