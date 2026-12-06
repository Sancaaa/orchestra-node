package k3s

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	// DefaultVersion is the k3s the Install dialog suggests. v1.28 is the one
	// that is known to run in an unprivileged Proxmox container.
	DefaultVersion = "v1.28.10+k3s1"

	TokenPath       = "/var/lib/rancher/k3s/server/node-token"
	ConfigDir       = "/etc/rancher/k3s"
	ConfigFile      = "/etc/rancher/k3s/config.yaml"
	UninstallScript = "/usr/local/bin/k3s-uninstall.sh"
	ServiceUnit     = "/etc/systemd/system/k3s.service"
	KnownHostsFile  = "known_hosts"
)

// Manager runs k3s and kubectl on this machine. Aside from the SSH known_hosts
// path inside the dashboard data directory, it holds no state: the cluster and
// the files in /etc/rancher are the state.
type Manager struct {
	dataDir        string
	knownHostsPath string
	knownHostsMu   sync.Mutex

	ctxMu         sync.RWMutex
	activeID      string
	activeKCPath  string
	activeContext string
}

func NewManager(dataDir string) *Manager {
	var khPath string
	if dataDir != "" {
		khPath = filepath.Join(dataDir, KnownHostsFile)
	}
	m := &Manager{dataDir: dataDir, knownHostsPath: khPath}
	m.loadActiveContext()
	return m
}

// skippedInterfaces are the virtual interfaces k3s and Docker add. Their
// addresses are only reachable from inside the node, so none of them can be the
// address other machines use to join the cluster.
var skippedInterfaces = []string{"cni", "flannel", "docker", "veth", "br-", "kube", "cali"}

// HostIPs lists the IPv4 addresses of this machine that other machines can reach.
func (m *Manager) HostIPs() []string {
	ips := []string{}
	interfaces, err := net.Interfaces()
	if err != nil {
		return ips
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		skip := false
		for _, prefix := range skippedInterfaces {
			if strings.HasPrefix(iface.Name, prefix) {
				skip = true
			}
		}
		if skip {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if network, ok := addr.(*net.IPNet); ok {
				if ip := network.IP.To4(); ip != nil && !ip.IsLoopback() {
					ips = append(ips, ip.String())
				}
			}
		}
	}
	return ips
}

func k3sInstalled() bool {
	if _, err := exec.LookPath("k3s"); err == nil {
		return true
	}
	_, err := os.Stat("/usr/local/bin/k3s")
	return err == nil
}

// parseK3sVersion extracts the release tag (e.g. "v1.30.4+k3s1") from the
// output of `k3s --version`.
func parseK3sVersion(out string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	for _, field := range strings.Fields(first) {
		if versionPattern.MatchString(field) {
			return field
		}
	}
	return ""
}

// k3sVersion returns the installed k3s release tag, or "" if k3s is not installed.
func (m *Manager) k3sVersion() string {
	if !k3sInstalled() {
		return ""
	}
	out, err := exec.Command("k3s", "--version").Output()
	if err != nil {
		return ""
	}
	return parseK3sVersion(string(out))
}

func caddyActive() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	return exec.Command("systemctl", "is-active", "--quiet", "caddy").Run() == nil
}

// Status looks at this machine only: the binary, the systemd unit and the
// config file. It asks the cluster one thing, whether Traefik is deployed.
func (m *Manager) Status() ClusterStatus {
	if ctx, ok := m.ActiveKubeContext(); ok {
		return ClusterStatus{
			AvailableIPs:   m.HostIPs(),
			DefaultVersion: DefaultVersion,
			Installed:      k3sInstalled(),
			Running:        true,
			Remote:         true,
			ActiveContext:  ctx.Name,
			ActiveServer:   ctx.Server,
		}
	}

	status := ClusterStatus{
		AvailableIPs:   m.HostIPs(),
		DefaultVersion: DefaultVersion,
		Installed:      k3sInstalled(),
		CaddyRunning:   caddyActive(),
	}
	if len(status.AvailableIPs) > 0 {
		status.ControlPlaneIP = status.AvailableIPs[0]
	}

	if status.Installed {
		status.Running = exec.Command("systemctl", "is-active", "--quiet", "k3s").Run() == nil
		if out, err := exec.Command("k3s", "--version").Output(); err == nil {
			status.Version, _, _ = strings.Cut(strings.TrimSpace(string(out)), "\n")
		}
	}
	if _, err := os.Stat(TokenPath); err == nil {
		status.HasToken = true
	}

	config, _ := os.ReadFile(ConfigFile)
	status.PublicDomain = publicDomainFromConfig(string(config))
	status.FastNodeMonitor = configHasPrefix(string(config), "kube-controller-manager-arg", "node-monitor-grace-period")
	// Traefik is on unless config.yaml turns it off. The deployment check covers
	// the other ways to turn it off (a flag in the systemd unit) and the minute
	// right after a start, before Traefik exists.
	if status.Running && !configHasItem(string(config), "disable", "traefik") {
		_, err := m.kubectl(nil, "-n", "kube-system", "get", "deployment", "traefik")
		status.TraefikEnabled = err == nil
	}
	return status
}

// publicDomainFromConfig returns the first DNS name (non-IP entry) in tls-san
// from config.yaml, so kubeconfig download can offer the cluster's domain.
func publicDomainFromConfig(config string) string {
	for _, item := range listItems(config, "tls-san") {
		if item != "" && net.ParseIP(item) == nil {
			return item
		}
	}
	return ""
}

func (m *Manager) requireLocal() error {
	if m.IsRemote() {
		return errors.New("this action only works on the local k3s control plane (switch back to Local cluster)")
	}
	return nil
}

// Token is the secret a new node needs to join. It is never part of Status, so
// it is not sent every few seconds with the poll: the page asks for it when the
// person presses the button.
func (m *Manager) Token() (string, error) {
	if err := m.requireLocal(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(TokenPath)
	if err != nil {
		return "", errors.New("k3s has not created a token yet: is the server installed and started?")
	}
	return strings.TrimSpace(string(data)), nil
}

// Kubeconfig is the file kubectl on another machine needs. k3s writes it with the
// address 127.0.0.1, which only works on the server itself, so it is replaced by
// the address the person will use.
func (m *Manager) Kubeconfig(server string) (string, error) {
	if err := m.requireLocal(); err != nil {
		return "", err
	}
	if server == "" {
		if ips := m.HostIPs(); len(ips) > 0 {
			server = ips[0]
		}
	}
	if net.ParseIP(server) == nil && !ValidName(server) {
		return "", errors.New("the server must be an IP address or a host name")
	}
	data, err := os.ReadFile(kubeconfigPath)
	if err != nil {
		return "", errors.New("the kubeconfig does not exist yet: is the server installed and started?")
	}
	if ip := net.ParseIP(server); ip != nil && ip.To4() == nil {
		server = "[" + server + "]" // an IPv6 address needs brackets in a URL
	}
	return strings.ReplaceAll(string(data), "https://127.0.0.1:6443", "https://"+server+":6443"), nil
}

// Config returns /etc/rancher/k3s/config.yaml for display.
func (m *Manager) Config() (string, error) {
	if err := m.requireLocal(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(ConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		return "# " + ConfigFile + " does not exist: k3s runs with its defaults.\n", nil
	}
	return string(data), err
}

// ControlService starts, stops or restarts the k3s unit. Stopping it does not
// stop this dashboard: that one is separate unit, on purpose (see README).
func (m *Manager) ControlService(cmds *Commands, action string) (string, error) {
	if err := m.requireLocal(); err != nil {
		return "", err
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return "", errors.New("the action must be start, stop or restart")
	}
	cmds.add(commandLine("systemctl", []string{action, "k3s"}))
	out, err := exec.Command("systemctl", action, "k3s").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return "", errors.New(text)
	}
	return text, nil
}
