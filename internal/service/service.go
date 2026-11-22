package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// The dashboard runs as its own systemd unit, never inside k3s's. The k3s
// uninstall and killall scripts kill every process with "k3s" in its name, which
// is why the unit and the program are called cplane-manager: the dashboard has
// to survive the very uninstall it starts.
const (
	ServiceName       = "cplane-manager"
	ServiceFile       = "/etc/systemd/system/cplane-manager.service"
	DestBinary        = "/usr/local/bin/cplane-manager"
	LegacyServiceName = "k3s-manager"
	LegacyServiceFile = "/etc/systemd/system/k3s-manager.service"
	LegacyBinary      = "/usr/local/bin/k3s-manager"
)

// HandleAction runs one of: install, uninstall, start, stop, restart, status.
func HandleAction(action, addr, dataDir string) error {
	switch strings.ToLower(action) {
	case "install":
		return installService(addr, dataDir)
	case "uninstall":
		return uninstallService()
	case "start", "stop", "restart", "status":
		return runSystemctl(strings.ToLower(action), ServiceName)
	default:
		return fmt.Errorf("unknown service action %q: use install, uninstall, start, stop, restart or status", action)
	}
}

func installService(addr, dataDir string) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("installing the service only works on Linux (this is %s)", runtime.GOOS)
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("this needs root: run it with sudo")
	}

	current, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot find this program: %w", err)
	}
	current, err = filepath.EvalSymlinks(current)
	if err != nil {
		return fmt.Errorf("cannot resolve the path of this program: %w", err)
	}

	// An older version of the dashboard was called k3s-manager. Remove it, or both
	// would fight for the same port.
	if _, err := os.Stat(LegacyServiceFile); err == nil {
		fmt.Println(">>> Removing the old k3s-manager service")
		_ = runCmd("systemctl", "stop", LegacyServiceName)
		_ = runCmd("systemctl", "disable", LegacyServiceName)
		_ = os.Remove(LegacyServiceFile)
		_ = os.Remove(LegacyBinary)
	}

	target := current
	if current != DestBinary {
		fmt.Printf(">>> Copying %s to %s\n", current, DestBinary)
		data, err := os.ReadFile(current)
		if err != nil {
			return fmt.Errorf("cannot read the program: %w", err)
		}
		// Write to a temporary file and rename so replacing a running binary
		// does not fail with "text file busy".
		tmp := DestBinary + ".new"
		if err := os.WriteFile(tmp, data, 0o755); err != nil {
			fmt.Printf("warning: cannot copy to %s (%v), using %s\n", DestBinary, err, current)
		} else if err := os.Rename(tmp, DestBinary); err != nil {
			_ = os.Remove(tmp)
			fmt.Printf("warning: cannot replace %s (%v), using %s\n", DestBinary, err, current)
		} else {
			target = DestBinary
		}
	}

	// Runs as root because it runs systemctl on k3s, writes /etc/rancher/k3s,
	// and runs the k3s installer; only hardening that does not break those is set.
	unit := fmt.Sprintf(`[Unit]
Description=K3s Manager (web dashboard for a k3s cluster)
After=network.target

[Service]
Type=simple
User=root
PrivateTmp=true
NoNewPrivileges=true
ProtectKernelTunables=true
WorkingDirectory=%s
ExecStart=%s --addr %s --data %s
Restart=always
RestartSec=5
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
`, filepath.Dir(target), target, addr, dataDir)

	fmt.Printf(">>> Writing %s\n", ServiceFile)
	if err := os.WriteFile(ServiceFile, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("cannot write %s: %w", ServiceFile, err)
	}
	if err := runCmd("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := runCmd("systemctl", "enable", "--now", ServiceName); err != nil {
		return err
	}
	// enable --now does nothing to a service that already runs. Restart, so a new
	// address or binary takes effect.
	_ = runCmd("systemctl", "restart", ServiceName)

	fmt.Println()
	fmt.Println("K3s Manager is installed as a service.")
	fmt.Printf("  listening : http://%s\n", addr)
	fmt.Printf("  data      : %s\n", dataDir)
	fmt.Printf("  status    : systemctl status %s\n", ServiceName)
	fmt.Printf("  log       : journalctl -u %s -f\n", ServiceName)
	fmt.Printf("  new addr  : %s -service install -addr 127.0.0.1:<PORT>\n", target)
	fmt.Printf("  remove    : %s -service uninstall\n", target)
	return nil
}

func uninstallService() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("removing the service only works on Linux")
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("this needs root: run it with sudo")
	}

	fmt.Printf(">>> Stopping %s\n", ServiceName)
	_ = runCmd("systemctl", "stop", ServiceName)
	_ = runCmd("systemctl", "disable", ServiceName)
	if _, err := os.Stat(ServiceFile); err == nil {
		_ = os.Remove(ServiceFile)
	}
	_ = runCmd("systemctl", "daemon-reload")
	_ = runCmd("systemctl", "reset-failed")

	fmt.Println("The service is removed. The program itself is left in place.")
	return nil
}

func runSystemctl(action, service string) error {
	cmd := exec.Command("systemctl", action, service)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s failed: %w", name, strings.Join(args, " "), err)
	}
	return nil
}
