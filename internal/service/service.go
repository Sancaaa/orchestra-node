package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// The dashboard runs as its own systemd unit, never inside k3s's. The k3s
// uninstall and killall scripts kill every process with "k3s" in its name;
// orchestra-node contains no "k3s" substring so it survives k3s uninstalls.
const (
	ServiceName   = "orchestra-node"
	ServiceFile   = "/etc/systemd/system/orchestra-node.service"
	DestBinary    = "/usr/local/bin/orchestra-node"
	DefaultData   = "/var/lib/orchestra-node"
	legacyDataDir = "/var/lib/cplane-manager"
)

type legacyService struct {
	name     string
	unitFile string
	binary   string
}

var legacyServices = []legacyService{
	{name: "cplane-manager", unitFile: "/etc/systemd/system/cplane-manager.service", binary: "/usr/local/bin/cplane-manager"},
	{name: "k3s-manager", unitFile: "/etc/systemd/system/k3s-manager.service", binary: "/usr/local/bin/k3s-manager"},
}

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

	// Stop and remove legacy services first so no old process holds the database open
	// or fights for the same port.
	for _, legacy := range legacyServices {
		if _, err := os.Stat(legacy.unitFile); err == nil {
			fmt.Printf(">>> Removing the old %s service\n", legacy.name)
			_ = runCmd("systemctl", "stop", legacy.name)
			_ = runCmd("systemctl", "disable", legacy.name)
			_ = os.Remove(legacy.unitFile)
			_ = os.Remove(legacy.binary)
		}
	}

	if dataDir == DefaultData {
		if migrated, err := migrateLegacyDataDir(dataDir, legacyDataDir); err != nil {
			return fmt.Errorf("migrate legacy data directory %s: %w", legacyDataDir, err)
		} else if migrated {
			fmt.Printf(">>> Migrated %s to %s\n", legacyDataDir, dataDir)
		}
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
Description=orchestra-node (web dashboard for a k3s cluster)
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
	fmt.Println("orchestra-node is installed as a service.")
	fmt.Printf("  listening : http://%s\n", addr)
	fmt.Printf("  data      : %s\n", dataDir)
	fmt.Printf("  status    : systemctl status %s\n", ServiceName)
	fmt.Printf("  log       : journalctl -u %s -f\n", ServiceName)
	fmt.Printf("  new addr  : %s -service install -addr 127.0.0.1:<PORT>\n", target)
	fmt.Printf("  remove    : %s -service uninstall\n", target)
	return nil
}

// migrateLegacyDataDir moves an existing legacy data folder (e.g. /var/lib/cplane-manager)
// to dataDir when dataDir does not exist yet (or is an empty directory).
func migrateLegacyDataDir(dataDir, legacyDir string) (bool, error) {
	legacyInfo, err := os.Stat(legacyDir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !legacyInfo.IsDir()) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if _, err := os.Stat(dataDir); err == nil {
		entries, err := os.ReadDir(dataDir)
		if err != nil {
			return false, err
		}
		if len(entries) > 0 {
			return false, nil
		}
		if err := os.Remove(dataDir); err != nil {
			return false, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}

	if err := os.Rename(legacyDir, dataDir); err != nil {
		return false, err
	}
	return true, nil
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
