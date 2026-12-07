package k3s

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Install, upgrade, uninstall and the two tuning switches. Each takes a writer
// and writes what it is doing to it, line by line: the browser shows that text
// live in the log window of the task.

// versionPattern is what k3s releases look like: v1.28.10+k3s1, v1.30.2-rc1+k3s1.
// The version goes into an environment variable of the installer, so it is
// checked rather than trusted.
var versionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-rc[0-9]+)?(\+k3s[0-9]+)?$`)

func validateVersion(version string) error {
	if !versionPattern.MatchString(version) {
		return errors.New(`the version must look like "v1.28.10+k3s1"`)
	}
	return nil
}

// Validate checks the dialog's answers before anything is written or run.
func (o InstallOptions) Validate() error {
	if o.ControlPlaneIP != "" && net.ParseIP(o.ControlPlaneIP) == nil {
		return errors.New("the control plane address is not a valid IP address")
	}
	if o.ExternalIP != "" && net.ParseIP(o.ExternalIP) == nil {
		return errors.New("the public IP address is not a valid IP address")
	}
	if o.PublicServer && o.ControlPlaneIP == "" && o.ExternalIP == "" {
		return errors.New("a public server install needs the public IP address")
	}
	if o.Domain != "" {
		d := strings.ToLower(strings.TrimSpace(o.Domain))
		if net.ParseIP(d) != nil || !strings.Contains(d, ".") || !ValidName(d) {
			return errors.New("the domain must be a valid DNS name (for example k3s.example.com)")
		}
	}
	if o.Version != "" {
		if err := validateVersion(o.Version); err != nil {
			return err
		}
	}
	for _, cidr := range []string{o.ClusterCIDR, o.ServiceCIDR} {
		if cidr == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return fmt.Errorf("%q is not a valid network (CIDR)", cidr)
		}
	}
	return nil
}

// buildInstallConfig renders /etc/rancher/k3s/config.yaml for a fresh install.
func buildInstallConfig(opts InstallOptions) string {
	var cfg strings.Builder
	// 0600: the kubeconfig is the key to the whole cluster. This dashboard runs as
	// root and does not need others to read it.
	cfg.WriteString("write-kubeconfig-mode: \"0600\"\n")

	if opts.ControlPlaneIP != "" {
		// node-ip lives in the file, not in the installer's arguments, so that a later
		// upgrade (which runs the installer again) keeps it.
		fmt.Fprintf(&cfg, "node-ip: %q\n", opts.ControlPlaneIP)
	}
	// On cloud NAT VMs (private NIC IP + separate public IP), ExternalIP carries
	// the public address while ControlPlaneIP stays the local NIC address.
	extIP := strings.TrimSpace(opts.ExternalIP)
	if extIP == "" && opts.PublicServer {
		extIP = opts.ControlPlaneIP
	}
	if extIP != "" {
		fmt.Fprintf(&cfg, "node-external-ip: %q\n", extIP)
		if opts.PublicServer && extIP != opts.ControlPlaneIP {
			// On cloud NAT VPSs where the NIC only holds a private VPC IP, k3s
			// otherwise advertises node-ip in endpoints/kubernetes and remotedialer,
			// causing external workers to time out dialing the private IP.
			fmt.Fprintf(&cfg, "advertise-address: %q\n", extIP)
		}
	}
	if opts.PublicServer {
		// Encrypted pod-to-pod traffic over a single UDP port (51820/udp) using
		// node-external-ip so workers behind NAT can peer over the public IP (OD-20).
		cfg.WriteString("flannel-backend: \"wireguard-native\"\n")
		cfg.WriteString("flannel-external-ip: true\n")
	}

	var sans []string
	addSAN := func(s string) {
		if s == "" {
			return
		}
		for _, have := range sans {
			if have == s {
				return
			}
		}
		sans = append(sans, s)
	}
	addSAN(opts.ControlPlaneIP)
	addSAN(extIP)
	addSAN(strings.ToLower(strings.TrimSpace(opts.Domain)))
	if len(sans) > 0 {
		cfg.WriteString("tls-san:\n")
		for _, san := range sans {
			fmt.Fprintf(&cfg, "  - %q\n", san)
		}
	}

	if opts.ClusterCIDR != "" {
		fmt.Fprintf(&cfg, "cluster-cidr: %q\n", opts.ClusterCIDR)
	}
	if opts.ServiceCIDR != "" {
		fmt.Fprintf(&cfg, "service-cidr: %q\n", opts.ServiceCIDR)
	}
	if opts.DisableTraefik || opts.PublicServer {
		cfg.WriteString("disable:\n  - \"traefik\"\n")
	}
	if opts.LXC && !opts.PublicServer {
		for _, key := range []string{"kube-apiserver-arg", "kube-controller-manager-arg", "kubelet-arg"} {
			fmt.Fprintf(&cfg, "%s:\n  - \"feature-gates=KubeletInUserNamespace=true\"\n", key)
		}
	}
	return cfg.String()
}

// downloadInstaller fetches the official install script. It is run with
// `sh -s -` and the script on stdin, so there is no shell command line that
// contains anything we did not write. (`curl | sh` also hides a failed
// download: sh runs an empty script and reports success.)
func downloadInstaller() ([]byte, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get("https://get.k3s.io")
	if err != nil {
		return nil, fmt.Errorf("cannot download the k3s installer: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cannot download the k3s installer: HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// runInstaller runs the k3s install script with these environment variables and
// arguments, and sends what it prints to w.
func runInstaller(w io.Writer, env []string, args ...string) error {
	// The program downloads the script itself (see downloadInstaller), but the log
	// shows the one line a person would type to do the same.
	fmt.Fprintln(w, "$ curl -sfL https://get.k3s.io | "+strings.Join(append(append([]string{}, env...), commandLine("sh", append([]string{"-s", "-"}, args...))), " "))
	script, err := downloadInstaller()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), streamTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", append([]string{"-s", "-"}, args...)...)
	cmd.Stdin = bytes.NewReader(script)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = w
	cmd.Stderr = w
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return errors.New("installer timed out")
		}
		return err
	}
	return nil
}

// run runs one fixed command with a bounded timeout and sends its output to w.
func run(w io.Writer, name string, args ...string) error {
	fmt.Fprintln(w, "$ "+commandLine(name, args))
	ctx, cancel := context.WithTimeout(context.Background(), streamTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = w
	cmd.Stderr = w
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("%s timed out", name)
		}
		return err
	}
	return nil
}

// updateConfig reads config.yaml, lets change rewrite it, and writes it back.
func updateConfig(change func(string) string) error {
	if err := os.MkdirAll(ConfigDir, 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(ConfigFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(ConfigFile, []byte(change(string(data))), 0o644)
}

// Install writes config.yaml and runs the official installer to make this machine
// a k3s server.
func (m *Manager) Install(opts InstallOptions, w io.Writer) error {
	if err := m.requireLocal(); err != nil {
		return err
	}
	if err := opts.Validate(); err != nil {
		return err
	}
	if runtime.GOOS != "linux" {
		return errors.New("k3s can only be installed on Linux")
	}
	if k3sInstalled() {
		return errors.New("k3s is already installed: use Upgrade, or uninstall it first")
	}

	fmt.Fprintln(w, ">>> [1/4] Writing "+ConfigFile)
	if err := os.MkdirAll(ConfigDir, 0o755); err != nil {
		return err
	}
	if opts.LXC && !opts.PublicServer {
		fmt.Fprintln(w, ">>> Proxmox container mode: enabling KubeletInUserNamespace and /dev/kmsg")
		// kubelet reads the kernel log from /dev/kmsg, which a container does not have.
		if _, err := os.Stat("/dev/kmsg"); err != nil {
			_ = os.Symlink("/dev/console", "/dev/kmsg")
		}
	}
	if err := os.WriteFile(ConfigFile, []byte(buildInstallConfig(opts)), 0o644); err != nil {
		return err
	}

	version := opts.Version
	if version == "" {
		fmt.Fprintln(w, ">>> [2/4] Downloading and installing k3s (newest stable)")
	} else {
		fmt.Fprintln(w, ">>> [2/4] Downloading and installing k3s "+version)
	}
	var env []string
	if version != "" {
		env = append(env, "INSTALL_K3S_VERSION="+version)
	}
	if err := runInstaller(w, env); err != nil {
		return fmt.Errorf("the installer failed: %w", err)
	}

	fmt.Fprintln(w, ">>> [3/4] Checking the service")
	time.Sleep(2 * time.Second)
	_ = run(w, "systemctl", "status", "k3s", "--no-pager")

	fmt.Fprintln(w, ">>> [4/4] Asking the cluster")
	time.Sleep(3 * time.Second)
	_ = m.kubectlStream(w, "cluster-info")

	fmt.Fprintln(w, ">>> Done. The node needs a short moment to become Ready.")
	return nil
}

var nodeIPFlag = regexp.MustCompile(`--node-ip[= ]'?([0-9a-fA-F.:]+)`)

// pinNodeIP makes sure config.yaml has node-ip. A k3s installed by an older
// version of this dashboard has it only as a flag in the systemd unit, and the
// installer rewrites that unit: without this step an upgrade would drop it and
// the node could come back with another address.
func pinNodeIP(w io.Writer) error {
	config, _ := os.ReadFile(ConfigFile)
	for _, line := range strings.Split(string(config), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "node-ip:") {
			return nil
		}
	}
	unit, err := os.ReadFile(ServiceUnit)
	if err != nil {
		return nil // no unit to read from: nothing to keep
	}
	match := nodeIPFlag.FindSubmatch(unit)
	if match == nil || net.ParseIP(string(match[1])) == nil {
		return nil
	}
	fmt.Fprintf(w, ">>> Keeping node-ip %s by writing it to config.yaml\n", match[1])
	return updateConfig(func(text string) string {
		return strings.TrimSpace(text+"\n"+fmt.Sprintf("node-ip: %q", match[1])) + "\n"
	})
}

// Upgrade runs the installer again with another version. The installer keeps the
// data and the config, replaces the binary and restarts the service. Running
// pods are not stopped: they are containers, k3s only supervises them.
func (m *Manager) Upgrade(version string, w io.Writer) error {
	if err := m.requireLocal(); err != nil {
		return err
	}
	if err := validateVersion(version); err != nil {
		return err
	}
	if !k3sInstalled() {
		return errors.New("k3s is not installed here")
	}
	fmt.Fprintln(w, ">>> [1/3] Checking config.yaml")
	if err := pinNodeIP(w); err != nil {
		return err
	}
	fmt.Fprintln(w, ">>> [2/3] Installing k3s "+version)
	if err := runInstaller(w, []string{"INSTALL_K3S_VERSION=" + version}); err != nil {
		return fmt.Errorf("the installer failed: %w", err)
	}
	fmt.Fprintln(w, ">>> [3/3] Checking the service")
	time.Sleep(3 * time.Second)
	_ = run(w, "systemctl", "status", "k3s", "--no-pager")
	fmt.Fprintln(w, ">>> Done. Upgrade the worker nodes next: run their join command again with the same version.")
	return nil
}

// Uninstall removes k3s from this machine, with its data. It uses the script the
// installer left; if that is gone it does the same steps by hand.
func (m *Manager) Uninstall(w io.Writer) error {
	if err := m.requireLocal(); err != nil {
		return err
	}
	if _, err := os.Stat(UninstallScript); err == nil {
		fmt.Fprintln(w, ">>> [1/2] Running "+UninstallScript)
		if err := run(w, UninstallScript); err != nil {
			fmt.Fprintf(w, "warning: the script ended with: %v\n", err)
		}
	} else {
		fmt.Fprintln(w, ">>> [1/2] "+UninstallScript+" not found, removing by hand")
		_ = run(w, "systemctl", "stop", "k3s")
		_ = run(w, "systemctl", "disable", "k3s")
		_ = os.Remove(ServiceUnit)
		_ = run(w, "systemctl", "daemon-reload")
		_ = os.RemoveAll("/var/lib/kubelet")
		for _, binary := range []string{"k3s", "kubectl", "crictl", "ctr"} {
			_ = os.Remove("/usr/local/bin/" + binary)
		}
	}
	fmt.Fprintln(w, ">>> [2/2] Removing "+ConfigDir+" and /var/lib/rancher/k3s")
	_ = os.RemoveAll(ConfigDir)
	_ = os.RemoveAll("/var/lib/rancher/k3s")
	fmt.Fprintln(w, ">>> Done.")
	return nil
}

func restartK3s(w io.Writer) {
	fmt.Fprintln(w, ">>> Restarting k3s to apply the change")
	if err := run(w, "systemctl", "restart", "k3s"); err != nil {
		fmt.Fprintf(w, "warning: could not restart k3s: %v\n", err)
	}
}

// SetTraefik turns the bundled Traefik ingress controller on or off. Off frees
// ports 80 and 443 on every node, which is what a Deployment with a hostPort of
// 80 needs.
func (m *Manager) SetTraefik(enable bool, w io.Writer) error {
	if err := m.requireLocal(); err != nil {
		return err
	}
	if enable {
		fmt.Fprintln(w, ">>> [1/2] Removing 'traefik' from the disable list in "+ConfigFile)
	} else {
		fmt.Fprintln(w, ">>> [1/2] Adding 'traefik' to the disable list in "+ConfigFile)
	}
	err := updateConfig(func(config string) string {
		var add []string
		if !enable {
			add = []string{"traefik"}
		}
		return setConfigList(config, "disable", func(item string) bool { return item == "traefik" }, add)
	})
	if err != nil {
		return err
	}

	if !enable {
		// k3s does not remove what it already deployed when the flag changes.
		fmt.Fprintln(w, ">>> Removing the Traefik that is running")
		for _, args := range [][]string{
			{"-n", "kube-system", "delete", "helmcharts.helm.cattle.io", "traefik", "traefik-crd", "--ignore-not-found"},
			{"-n", "kube-system", "delete", "deployment,daemonset,service", "-l", "app.kubernetes.io/name=traefik", "--ignore-not-found"},
		} {
			if err := m.kubectlStream(w, args...); err != nil {
				fmt.Fprintf(w, "warning: %v\n", err)
			}
		}
	}
	fmt.Fprintln(w, ">>> [2/2] Applying")
	restartK3s(w)
	return nil
}

// SetFastNodeMonitor makes the cluster notice a dead node after about 16 seconds
// instead of 40. The pods on it are moved later, after their own toleration
// seconds (see the Deploy page).
func (m *Manager) SetFastNodeMonitor(enable bool, w io.Writer) error {
	if err := m.requireLocal(); err != nil {
		return err
	}
	owned := func(item string) bool {
		return strings.HasPrefix(item, "node-monitor-grace-period") || strings.HasPrefix(item, "node-monitor-period")
	}
	var add []string
	if enable {
		fmt.Fprintln(w, ">>> [1/2] Writing node-monitor-grace-period=16s to "+ConfigFile)
		add = []string{"node-monitor-grace-period=16s", "node-monitor-period=4s"}
	} else {
		fmt.Fprintln(w, ">>> [1/2] Removing the node monitor settings from "+ConfigFile)
	}
	if err := updateConfig(func(config string) string {
		return setConfigList(config, "kube-controller-manager-arg", owned, add)
	}); err != nil {
		return err
	}
	fmt.Fprintln(w, ">>> [2/2] Applying")
	restartK3s(w)
	return nil
}

// tokenPattern is the shape of a k3s join token, such as K10abc...::server:def...
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9:._-]+$`)

// Validate checks a worker's description. Its parts end up in a shell script.
func (o WorkerScriptOptions) Validate() error {
	if net.ParseIP(o.WorkerIP) == nil {
		return errors.New("the worker address is not a valid IP address")
	}
	if o.ExternalIP != "" && net.ParseIP(o.ExternalIP) == nil {
		return errors.New("the worker public address is not a valid IP address")
	}
	if o.ControlPlaneIP != "" && net.ParseIP(o.ControlPlaneIP) == nil && !ValidName(strings.ToLower(o.ControlPlaneIP)) {
		return errors.New("the control plane address must be an IP address or a host name")
	}
	if o.NodeName != "" && !ValidName(o.NodeName) {
		return errors.New("the node name may only have lower-case letters, digits, '-' and '.'")
	}
	if o.Version != "" {
		return validateVersion(o.Version)
	}
	return nil
}

// WorkerScript builds the shell script that joins a machine to this cluster. It
// is shown to the person to run on the worker, or run there for them over SSH.
func (m *Manager) WorkerScript(opts WorkerScriptOptions) (string, error) {
	if err := opts.Validate(); err != nil {
		return "", err
	}
	token, err := m.Token()
	if err != nil {
		return "", err
	}
	if !tokenPattern.MatchString(token) {
		return "", errors.New("the token has an unexpected shape")
	}
	version := opts.Version
	if version == "" {
		if v := m.k3sVersion(); v != "" {
			version = v
		} else {
			version = DefaultVersion
		}
	}
	server := opts.ControlPlaneIP
	if server == "" {
		ips := m.HostIPs()
		if len(ips) == 0 {
			return "", errors.New("this machine has no network address to give to the worker")
		}
		server = ips[0]
	}
	return formatWorkerScript(opts, server, version, token), nil
}

func formatWorkerScript(opts WorkerScriptOptions, server, version, token string) string {
	endpoint := net.JoinHostPort(server, "6443")
	var s strings.Builder
	s.WriteString("#!/usr/bin/env bash\n")
	s.WriteString("# Join this machine to the k3s cluster at https://" + endpoint + "\n")
	if opts.ExternalIP == "" {
		s.WriteString("# No public address given (behind NAT): fine, this worker dials out over 6443/tcp and 51820/udp.\n")
	}
	s.WriteString("set -e\n\n")
	if opts.LXC {
		s.WriteString("# Proxmox container: kubelet needs /dev/kmsg and the user-namespace feature gate\n")
		s.WriteString("test -e /dev/kmsg || ln -s /dev/console /dev/kmsg\n")
		s.WriteString("mkdir -p /etc/rancher/k3s\n")
		s.WriteString("cat > /etc/rancher/k3s/config.yaml <<'EOF'\n")
		s.WriteString("kubelet-arg:\n  - \"feature-gates=KubeletInUserNamespace=true\"\n")
		s.WriteString("EOF\n\n")
	}
	s.WriteString("curl -sfL https://get.k3s.io | ")
	s.WriteString("INSTALL_K3S_VERSION='" + version + "' ")
	s.WriteString("K3S_URL='https://" + endpoint + "' ")
	s.WriteString("K3S_TOKEN='" + token + "' ")
	s.WriteString("sh -s - agent")
	s.WriteString(" --node-ip=" + opts.WorkerIP)
	if opts.ExternalIP != "" {
		s.WriteString(" --node-external-ip=" + opts.ExternalIP)
	}
	if opts.NodeName != "" {
		s.WriteString(" --node-name=" + opts.NodeName)
	}
	s.WriteString("\n\necho 'Done. On the control plane, run: kubectl get nodes'\n")
	return s.String()
}
