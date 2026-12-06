# Deploying orchestra-node on a VPS

`orchestra-node` runs on the Linux VPS that is your k3s control plane, behind Caddy for HTTPS. It listens on `127.0.0.1:8085` only (avoiding collision with `headnode` on `:8080` and `infra-node` on `:8095`), so Caddy is the one door in from the internet.

**Why it runs as root:** unlike `headnode` and `infra-node`, `orchestra-node` runs `systemctl` on `k3s`, writes `/etc/rancher/k3s/config.yaml`, reads `/etc/rancher/k3s/k3s.yaml`, and runs the k3s installer. Its systemd unit sets `PrivateTmp=true`, `NoNewPrivileges=true` and `ProtectKernelTunables=true`. **The login and 3-tier RBAC (`viewer < operator < admin`) protect root on the VPS** — use strong passwords, give day-to-day users `viewer` or `operator`, and keep port `8085` closed from outside.

## Requirements

- **VPS size:** at least **2 GB RAM** (4 GB recommended once you run workloads alongside the k3s server) and 20 GB disk. Debian or Ubuntu with systemd.
- **DNS:** point an `A` (and optionally `AAAA`) record such as `k3s.example.com` at the VPS's public IP address before setting up Caddy.
- **Firewall:** open only the ports in the table below.

## Firewall

| Port | Open to | For |
|---|---|---|
| `22/tcp` | you | SSH |
| `80, 443/tcp` | everyone | Caddy: the dashboard, and apps it routes to NodePorts |
| `30000–32767/tcp` | nobody, or only what you publish | NodePorts: Caddy reaches them on `127.0.0.1` on the same machine |
| `6443/tcp` | workers (and your laptop for `kubectl`) | Kubernetes API: workers join and talk to it |
| `51820/udp` | workers only | WireGuard between nodes (K5) |
| `8085/tcp` | **nobody** | the dashboard itself, only Caddy on `127.0.0.1` |
| `10250/tcp` | **nobody** from outside | kubelet; k3s reaches it through its own agent tunnel |

Example with `ufw` (replace `<your-ip>` and `<worker-ip>` as needed):

```sh
sudo ufw default deny incoming
sudo ufw allow 22/tcp
sudo ufw allow 80,443/tcp
sudo ufw allow from <worker-ip> to any port 6443 proto tcp
sudo ufw allow from <worker-ip> to any port 51820 proto udp
sudo ufw enable
```

## 1. Quick setup with `start.sh`

Clone the repository on the VPS, enter `otherDashboard/orchestra-node`, and run:

```sh
sudo sh start.sh                          # installs Go if needed, builds, installs systemd unit on 127.0.0.1:8085
sudo sh start.sh admin                    # creates the first admin (default name: admin; asks for password twice)
sudo sh start.sh caddy k3s.example.com    # installs Caddy, configures HTTPS + HSTS, reloads
```

Check that it is listening on loopback only:

```sh
sh start.sh status
ss -ltn | grep 8085                       # 127.0.0.1:8085, not 0.0.0.0
ls -ld /var/lib/orchestra-node            # drwx------ root root
```

If another dashboard (such as `headnode` or `infra-node`) already uses Caddy on the same VPS, `start.sh caddy` backs up `/etc/caddy/Caddyfile` and appends a new block for `k3s.example.com` without touching existing sites.

### Manual install (without Go on the VPS)

Build on your computer and copy the single binary over:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o bin/orchestra-node ./cmd/orchestra-node
scp bin/orchestra-node root@<vps>:/tmp/orchestra-node
```

On the VPS:

```sh
chmod +x /tmp/orchestra-node
sudo /tmp/orchestra-node -service install -addr 127.0.0.1:8085
sudo /usr/local/bin/orchestra-node user create --admin admin
```

Then copy `deploy/Caddyfile` into `/etc/caddy/Caddyfile` (replacing `k3s.example.com`) and run `sudo systemctl reload caddy`.

## 2. Install k3s on the VPS

1. Open `https://k3s.example.com` and log in.
2. Go to **Cluster → Install k3s**.
3. Leave **Install for a public server (VPS behind Caddy)** ticked, confirm the VPS public IP and domain (`k3s.example.com`), and press **Install**.

This writes `/etc/rancher/k3s/config.yaml` with:
- `write-kubeconfig-mode: "0600"`
- `node-ip` and `node-external-ip` set to the VPS public IP
- `flannel-backend: "wireguard-native"` (encrypted pod traffic over `51820/udp`, so workers behind NAT can dial out)
- `tls-san` containing both the public IP and your domain name
- `disable: ["traefik"]` (keeps ports 80 and 443 free for Caddy)
- Proxmox container (`LXC`) mode turned off

**Caddy or Traefik, not both:** Caddy already holds ports 80 and 443 for the dashboard's HTTPS certificate. To expose a Kubernetes app on its own domain, deploy it as a **NodePort** service (on the **Deploy** page) and add a reverse-proxy block in `/etc/caddy/Caddyfile`:

```
app.example.com {
	reverse_proxy 127.0.0.1:30080
}
```

Then run `sudo systemctl reload caddy`.

## 3. Use `kubectl` from your laptop

On **Cluster → kubeconfig → Download…**:
- The **Server address** defaults to your public domain (`k3s.example.com`, read from `tls-san`).
- Re-enter your dashboard password to download `k3s-kubeconfig.yaml`.
- Open port `6443/tcp` to your laptop's IP, then test:

```sh
kubectl --kubeconfig k3s-kubeconfig.yaml get nodes
```

## 4. Joining a home / Proxmox worker behind NAT

Your worker nodes can live at home (for example Proxmox LXC containers behind your home router) without opening any inbound ports on your home network. **Outbound `6443/tcp` and `51820/udp` to the VPS are enough:**

- **On the VPS firewall**, allow `6443/tcp` and `51820/udp` from your home IP (or workers).
- **On the Proxmox host**, make sure the `wireguard` kernel module is loaded (`modprobe wireguard`; it is built into Linux 5.6+ kernels).
- In the dashboard, open **Nodes → Add worker node**:
  1. Enter the worker's LAN IP in **Worker address** (for example `192.168.4.29`).
  2. Leave **Public address** empty — the dashboard notes that the worker is behind NAT and omits `--node-external-ip`.
  3. Confirm **Control plane address** is your VPS domain or public IP, and tick **The worker is a Proxmox container** if it is an LXC container.
  4. The dashboard checks whether the VPS can reach the worker's SSH port; because it is behind NAT, **Join over SSH** is hidden automatically and only **Show join command** is offered.
  5. Copy the join command and paste it as `root` on the home worker.

Once joined:
- **Nodes** shows the VPS's internal and external IP, the home worker's internal IP, and **WireGuard up** once Flannel publishes each node's WireGuard key.
- **Logs** and **Run a command** work on pods running on the home worker through k3s's outbound agent tunnel on `6443/tcp`.
- Services on the VPS (and Caddy → NodePort) reach pods on the home worker over the WireGuard tunnel on `51820/udp`.

**Limits:**
- **Pods on two different NAT-ed sites cannot reach each other directly**, because neither site has a public UDP endpoint for the other to dial. Each NAT-ed worker reaches the VPS (and pods on the VPS) cleanly; if a worker *does* have its own public IP (a second VPS), fill in **Public address** so it gets `--node-external-ip` and peers directly.

## Updating

With `start.sh`:

```sh
git pull && sudo sh start.sh
```

Or with a pre-built binary, copy it to `/tmp/orchestra-node` and run `sudo /tmp/orchestra-node -service install -addr 127.0.0.1:8085`. The binary is replaced atomically and restarted; `/var/lib/orchestra-node` (`orchestra-node.db` and `known_hosts`) and k3s are untouched. (Upgrading from `cplane-manager` stops the legacy service and migrates `/var/lib/cplane-manager/k3s-manager.db` automatically.)

## Removing

```sh
sudo /usr/local/bin/orchestra-node -service uninstall
```

This stops and removes `/etc/systemd/system/orchestra-node.service`, leaving `/usr/local/bin/orchestra-node`, `/var/lib/orchestra-node`, Caddy and k3s in place until you decide to remove them.

## Checklist

- [ ] `systemctl status orchestra-node` is `active (running)`.
- [ ] `ss -ltn | grep 8085` shows `127.0.0.1:8085` only; `http://<vps-ip>:8085` does not answer from outside.
- [ ] `https://k3s.example.com` shows the login page; unauthenticated `curl -i https://k3s.example.com/api/status` returns `401`.
- [ ] Logging in works, and failed logins slow down per visitor IP (not Caddy's `127.0.0.1`).
- [ ] k3s installed via **Install for a public server** succeeds without `sysctl` errors under `ProtectKernelTunables=true`, and has `k3s.example.com` in `tls-san` with Traefik disabled.
- [ ] `kubectl --kubeconfig k3s-kubeconfig.yaml get nodes` succeeds from your laptop over the internet.
- [ ] **SSH join** works over `https://k3s.example.com` and is refused over plain HTTP from any non-loopback address.

## If something does not work

- **k3s install fails with a read-only `/proc/sys` or `sysctl` error:** `orchestra-node.service` sets `ProtectKernelTunables=true`. If `get.k3s.io` needs to write kernel tunables during install on your VPS, remove `ProtectKernelTunables=true` from `/etc/systemd/system/orchestra-node.service`, run `sudo systemctl daemon-reload && sudo systemctl restart orchestra-node`, and retry the install.
- **Login succeeds but immediately returns to the login form:** the session cookie is always `Secure`, so plain `http://` (except `127.0.0.1` / `localhost`) drops it. Open the `https://` URL.
- **Caddy cannot obtain a certificate:** verify the DNS record points at the VPS and ports `80/tcp` and `443/tcp` are open (and Traefik is not running on 80/443).
- **`kubectl` from your laptop says certificate is not valid for `<domain>`:** ensure the domain is in `tls-san` in `/etc/rancher/k3s/config.yaml` and restart `k3s`.
- **Forgot password:** run `sudo orchestra-node user passwd <name>` on the VPS; it updates the hash and signs out existing sessions immediately.
