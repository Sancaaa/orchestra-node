# orchestra-node

Self-hosted web dashboard for managing a **k3s** cluster directly from its control-plane node. Built as a single static `CGO_ENABLED=0` Go binary with pure-Go SQLite and an embedded zero-build web UI, wrapping `kubectl`, `k3s`, `systemctl`, and `/etc/rancher/k3s`—with **Show-command mode** surfacing the exact `kubectl` and system commands behind every view and action.

> **Roadmap status:** K0–K10 are complete (including live VPS verification of K1–K6, K8 `orchestra-node` rename/cleanup, K9 Deploy guardrails/diff/Jobs, and K10 streaming logs, interactive `xterm.js` pod shell, and Resource Topology). Next is **K11** (Helm releases, `etcd-snapshot`, and multi-context `kubeconfig`). See [docs/roadmap.md](docs/roadmap.md).

```
Browser ──HTTPS + POST SSE──► Caddy ──HTTP──► orchestra-node (SQLite) ──► kubectl / k3s / systemctl
                                                      └── Go SSH (TOFU) ──► Worker Nodes
```

The systemd service and binary are named `orchestra-node` (without `k3s` in the process name) so k3s's own `k3s-uninstall.sh` and `k3s-killall.sh` scripts do not terminate the dashboard during an uninstall initiated from the UI.

## Features

| Page | Capabilities |
|---|---|
| **Overview** | Consolidated `GET /api/overview` summary (nodes ready, healthy pods, up-to-date workloads, warnings), node CPU/memory bars, pods needing attention, and recent cluster events. |
| **Nodes** | Node status, WireGuard link state (from Flannel annotations), internal/external IPs, version, CPU/RAM usage, describe, cordon/uncordon, streaming drain, delete, and **Add worker node** (pasteable join script supporting NAT-ed workers, plus TCP-probed SSH join). |
| **Workloads** | Deployments, StatefulSets, and DaemonSets with namespace filter: describe, scale, rolling restart, rollout history, live streaming **change image** and **undo** (`kubectl rollout status`), and delete. |
| **Pods** | Container readiness, status (`CrashLoopBackOff`, `ImagePullBackOff`, etc.), restarts, CPU/RAM, direct `hostPort` links, container logs (100/500/2000 lines + `--previous`), describe, non-interactive `kubectl exec` with quote-aware argument splitting, and delete. |
| **Config** | ConfigMaps (key listing, on-demand value view, create/delete) and Secrets (names, types, and key names only—values never leave the cluster). |
| **Storage** | PersistentVolumeClaims (status, access modes, size, class, bound PV, referencing pods, delete) and cluster-wide PersistentVolumes. |
| **Network & Namespaces** | Read-only Services and Ingresses tables; Namespace list, create, and delete (system namespaces protected). |
| **Deploy** | Form + live YAML editor generating Deployments with optional `local-path` PVC, Services (`NodePort` with Caddy snippet, `hostPort`, `LoadBalancer`, `ClusterIP`), Ingress + Traefik retry/transport CRDs, `envFrom` (ConfigMap/Secret), resource requests/limits, affinity, probes, and tolerations. Supports server-side dry-run validation (`--dry-run=server`) and custom YAML apply. |
| **Cluster** | Start/stop/restart k3s service, streaming install/upgrade/uninstall (including **Install for a public server** with `wireguard-native`, `node-external-ip`, `tls-san`, and Traefik disabled for Caddy), Traefik & fast-node-monitor toggles, `config.yaml` viewer, join token, and kubeconfig download. |
| **History, Users & Profile** | **History** of every change, task start/end, login and refusal, with the sanitized commands that ran; admin **Users** management (including OTP reset); and self-service **Profile** (password change, TOTP authenticator reset, signing out the other sessions). These pages and their back end are the shared kit's (OD-40). |

### Show-command mode

Toggle **Show commands** under **Settings → Interface** to show or hide the CLI commands behind the UI:
- **By hand**: commands that populate the current page and related commands to know.
- **Will run**: live command preview inside confirmation and form dialogs before execution.
- **Ran**: exact normalized `kubectl` commands reported back by the server (and `$ <command>` lines in SSE task logs).

Secrets, join tokens, and SSH passwords are never placed in command lines or History.

## Roles

| Role | Permissions |
|---|---|
| **viewer** | Read-only access to Overview, Nodes, Workloads, Pods (including describe & logs), Network, Config (without Secret values), Storage, Namespaces, and History. |
| **operator** | All `viewer` permissions plus daily cluster operations: scale, restart, rollout image/undo, delete pod, `kubectl exec`, apply/Deploy, ConfigMap/Secret/PVC/Namespace create & delete, and node cordon/drain. |
| **admin** | All `operator` permissions plus host/cluster-root operations (`install`/`upgrade`/`uninstall`, `systemctl` start/stop/restart, Traefik & fast-node-monitor toggles, join token, kubeconfig download, worker join script, SSH join, delete node) and Users management. |

Permissions are defined in one table (`internal/web/permissions.go`) and verified across every `/api/*` route by automated tests.

## Security Model

- **Root service protected by auth & RBAC**: `orchestra-node.service` runs as `root` (required for `systemctl`, `/etc/rancher/k3s`, and the k3s installer) with `PrivateTmp`, `NoNewPrivileges`, and `ProtectKernelTunables`. Listen on `127.0.0.1:8085` (default) behind Caddy with HTTPS.
- **Default-deny auth, mandatory TOTP & SQLite sessions**: Every `/api/*` route except `POST /api/login` requires a valid session cookie (`HttpOnly`, `Secure`, `SameSite=Strict`, 7-day absolute lifetime, 256-bit token stored as SHA-256). Passwords use `bcrypt` (10–72 bytes) and **all users must authenticate with RFC 6238 TOTP** (6-digit HMAC-SHA1, 30s period, ±1 step window, atomic per-step replay protection). First login enrolls a Base32 secret / `otpauth://` URI before issuing a session cookie. Failed password and OTP attempts share bounded per-IP exponential backoff; secrets and codes are never logged or returned in user listings.
- **Password re-authentication**: Revealing the cluster join token, downloading `kubeconfig`, generating a worker join script, and uninstalling k3s require re-entering the current admin's password.
- **SSH join hardening**: Allowed only over HTTPS (or direct loopback) and verifies worker host keys via Trust-On-First-Use (`<data>/known_hosts`, mode `0600`), refusing connections if a host key changes.
- **CSRF, CSP & caching**: State-changing endpoints require `POST`/`DELETE` with same-origin `Sec-Fetch-Site` and matching `Origin` (host and scheme). All `/api/*` responses set `Cache-Control: no-store`. Embedded UI uses strict DOM construction (no `innerHTML`) and a strict `Content-Security-Policy`.
- **No shell injection**: Kubernetes names and options are validated before invoking `kubectl` with discrete argv slices; manifests for ConfigMaps and Secrets are piped over stdin. `config.yaml` sets `write-kubeconfig-mode: "0600"`.

## Quick Start

### Local development

Requirements: Go 1.27+ (`CGO_ENABLED=0` supported). On a machine without k3s installed, the UI runs normally and reports missing kubeconfig inline.

```sh
go vet ./...
go test ./...
go run ./cmd/orchestra-node user create --admin -data ./data admin
go run ./cmd/orchestra-node -data ./data -addr 127.0.0.1:8085
```

Open `http://127.0.0.1:8085` and sign in (browsers accept `Secure` cookies on `127.0.0.1` and `localhost`).

### CLI & service commands

```sh
./scripts/build.sh                                      # build linux/amd64, linux/arm64, darwin binaries
orchestra-node user create --admin [-data DIR] <name>   # create initial admin (default data: /var/lib/orchestra-node)
orchestra-node user passwd|totp-reset|disable|enable|list [-data DIR] [name]
orchestra-node -service install [-addr 127.0.0.1:8085]  # install systemd unit (Linux, root)
orchestra-node -service status|restart|stop|uninstall
```

### VPS deployment

Deploy on a Linux control-plane VPS behind Caddy using `start.sh` (`sudo sh start.sh`, `sudo sh start.sh admin`, `sudo sh start.sh caddy k3s.example.com`). See [docs/deploy.md](docs/deploy.md) for sizing, firewall ports (including NAT-ed WireGuard workers), and upgrades.

### Upgrading from `cplane-manager`

- `orchestra-node -service install` stops and removes the legacy `cplane-manager.service` (and `k3s-manager.service`), migrates `/var/lib/cplane-manager` to `/var/lib/orchestra-node`, and renames `k3s-manager.db` to `orchestra-node.db` before running pending migrations.

## Project Layout & Stack

```
cmd/orchestra-node/ CLI entrypoint, slog logging, graceful shutdown, user subcommands
internal/store/     SQLite persistence (orchestra-node.db: users, sessions, history, auth.json import)
internal/k3s/       kubectl/helm/k3s wrappers, multi-context kubeconfigs, etcd-snapshot, guardrails, kubetest/ stub harness
internal/web/       HTTP route table, RBAC permissions, auth, History, rate limiter, POST SSE, WebSocket PTY, security middleware
internal/service/   Linux systemd unit installer (orchestra-node.service)
web/static/         Embedded vanilla JS/CSS SPA (app.js, deploy.js, cluster.js, helm.js, topology.js, vendor/xterm.*)
deploy/             Caddyfile template
scripts/            Cross-compilation build script
docs/               Deployment guide (docs/deploy.md) and roadmap (docs/roadmap.md)
```

**Tech stack**: Go standard library first, `golang.org/x/crypto` (SSH + `knownhosts` + bcrypt), `modernc.org/sqlite` (pure-Go SQLite, WAL mode), and zero-build vanilla JS/CSS embedded via `//go:embed`.
