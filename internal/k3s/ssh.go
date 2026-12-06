package k3s

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// CheckSSHReachable runs a quick TCP check against ip:port so the Add worker
// dialog only offers SSH join when this server can actually reach the worker.
func (m *Manager) CheckSSHReachable(ip string, port int) (bool, error) {
	if net.ParseIP(ip) == nil {
		return false, errors.New("the worker address is not a valid IP address")
	}
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		return false, errors.New("the SSH port must be between 1 and 65535")
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return false, nil
	}
	_ = conn.Close()
	return true, nil
}

// JoinOverSSH logs in to the worker and runs the join script there, so nobody has
// to open a terminal on the worker.
func (m *Manager) JoinOverSSH(opts SSHJoinOptions, w io.Writer) error {
	if err := m.requireLocal(); err != nil {
		return err
	}
	script, err := m.WorkerScript(opts.WorkerScriptOptions)
	if err != nil {
		return err
	}

	port := opts.SSHPort
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		return errors.New("the SSH port must be between 1 and 65535")
	}
	user := strings.TrimSpace(opts.SSHUser)
	if user == "" {
		user = "root"
	}

	var auth []ssh.AuthMethod
	if opts.SSHPrivateKey != "" {
		signer, err := ssh.ParsePrivateKey([]byte(opts.SSHPrivateKey))
		if err != nil {
			return fmt.Errorf("cannot read the private key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if opts.SSHPassword != "" {
		auth = append(auth, ssh.Password(opts.SSHPassword))
	}
	if len(auth) == 0 {
		return errors.New("give a password or a private key to log in to the worker")
	}

	config := &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: m.hostKeyCallback(w),
		Timeout:         10 * time.Second,
	}

	host := opts.WorkerIP
	if opts.ExternalIP != "" {
		host = opts.ExternalIP
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))
	fmt.Fprintf(w, ">>> Connecting to %s@%s\n", user, target)
	client, err := ssh.Dial("tcp", target, config)
	if err != nil {
		return fmt.Errorf("cannot connect to %s: %w", target, err)
	}
	defer client.Close()

	token, _ := m.Token()
	sudoPass := opts.SudoPassword
	if sudoPass == "" {
		sudoPass = opts.SSHPassword
	}
	if err := runJoinScriptOverSSH(client, host, port, user, script, token, sudoPass, w); err != nil {
		return err
	}
	fmt.Fprintf(w, ">>> Done. %s should appear under Nodes in a few seconds.\n", opts.WorkerIP)
	return nil
}

const (
	privRoot     = "ROOT"
	privNoPasswd = "NOPASSWD"
	privNeedPass = "NEEDPASS"
	privNoSudo   = "NOSUDO"

	privilegeProbeCmd = `if [ "$(id -u)" -eq 0 ]; then echo ROOT; elif command -v sudo >/dev/null 2>&1; then if sudo -n true 2>/dev/null; then echo NOPASSWD; else echo NEEDPASS; fi; else echo NOSUDO; fi`
)

func probeRemotePrivilege(client *ssh.Client) (string, error) {
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	if err := session.Run(privilegeProbeCmd); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[len(lines)-1]) == "" {
		return "", errors.New("empty privilege probe output")
	}
	return strings.TrimSpace(lines[len(lines)-1]), nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func runJoinScriptOverSSH(client *ssh.Client, host string, port int, user, script, token, sudoPass string, w io.Writer) error {
	shownCmd := "bash -s"
	remoteCmd := "bash -s"
	stdinData := script

	if user != "root" {
		priv, err := probeRemotePrivilege(client)
		if err != nil {
			return fmt.Errorf("cannot check sudo privileges for %q on %s: %w", user, host, err)
		}
		switch priv {
		case privRoot:
			// Already UID 0 on the remote host.
		case privNoPasswd:
			shownCmd = "sudo bash -s"
			remoteCmd = "sudo bash -s"
		case privNeedPass:
			if sudoPass == "" {
				return fmt.Errorf("user %q requires a sudo password on %s (provide an SSH/sudo password or enable passwordless sudo)", user, host)
			}
			shownCmd = "sudo bash -s"
			remoteCmd = "sudo -S -p '' bash -c " + shellSingleQuote(script)
			stdinData = sudoPass + "\n"
		case privNoSudo:
			return fmt.Errorf("user %q is not root and sudo is not installed on %s", user, host)
		default:
			return fmt.Errorf("unexpected sudo privilege check result %q for %q on %s", priv, user, host)
		}
	}

	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	// The ssh package copies both streams in its own goroutines and waits for them
	// before Run returns, so no output is lost at the end.
	session.Stdout = w
	session.Stderr = w
	session.Stdin = strings.NewReader(stdinData)

	fmt.Fprintln(w, ">>> Connected. Running the join script on the worker")
	// By hand this is `ssh` with the script on its input. The log shows the script
	// itself, so the person sees what runs on the worker, with the token left out:
	// the log may be copied into a chat or a report.
	fmt.Fprintf(w, "$ ssh -p %d %s@%s '%s' < join.sh\n", port, user, host, shownCmd)
	fmt.Fprintln(w, hideToken(script, token))

	if err := session.Run(remoteCmd); err != nil {
		return fmt.Errorf("the script failed on the worker: %w", err)
	}
	return nil
}

// hideToken is the join script as it may be shown in a log: the token, which lets
// any machine join the cluster, replaced by <token>.
func hideToken(script, token string) string {
	if token == "" {
		return script
	}
	return strings.ReplaceAll(script, token, "<token>")
}

// hostKeyCallback implements Trust-On-First-Use (TOFU) host key verification
// backed by <dataDir>/known_hosts. Unknown hosts are recorded on first contact
// and their SHA-256 fingerprint is logged to w; previously seen hosts must
// present a matching key or the connection is refused.
func (m *Manager) hostKeyCallback(w io.Writer) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if m.knownHostsPath == "" {
			return errors.New("SSH host key verification is not configured (missing known_hosts path)")
		}

		m.knownHostsMu.Lock()
		defer m.knownHostsMu.Unlock()

		hostLabel := knownhosts.Normalize(hostname)
		gotFP := ssh.FingerprintSHA256(key)
		record := func() error {
			if err := appendKnownHostLocked(m.knownHostsPath, knownhosts.Line([]string{hostname}, key)); err != nil {
				return fmt.Errorf("cannot save SSH host key for %s: %w", hostLabel, err)
			}
			if w != nil {
				fmt.Fprintf(w, ">>> First connection to %s: recorded SSH host key %s (%s)\n", hostLabel, gotFP, key.Type())
			}
			return nil
		}

		cb, err := knownhosts.New(m.knownHostsPath)
		if errors.Is(err, fs.ErrNotExist) {
			return record()
		}
		if err != nil {
			return fmt.Errorf("cannot read SSH known_hosts file %s: %w", m.knownHostsPath, err)
		}

		if err = cb(hostname, remote, key); err == nil {
			if w != nil {
				fmt.Fprintf(w, ">>> Verified SSH host key for %s: %s (%s)\n", hostLabel, gotFP, key.Type())
			}
			return nil
		}

		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) {
			if len(keyErr.Want) == 0 {
				return record()
			}
			expected := make([]string, 0, len(keyErr.Want))
			for _, wk := range keyErr.Want {
				expected = append(expected, fmt.Sprintf("%s (%s)", ssh.FingerprintSHA256(wk.Key), wk.Key.Type()))
			}
			return fmt.Errorf(
				"SSH host key for %s has changed (possible man-in-the-middle attack): expected %s, received %s; if this worker was rebuilt, remove its entry from %s",
				hostLabel, strings.Join(expected, " or "), fmt.Sprintf("%s (%s)", gotFP, key.Type()), m.knownHostsPath,
			)
		}

		return fmt.Errorf("SSH host key check failed for %s: %w", hostLabel, err)
	}
}

// appendKnownHostLocked atomically appends a known_hosts line to path with mode 0600.
func appendKnownHostLocked(path, line string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	buf, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if len(buf) > 0 && buf[len(buf)-1] != '\n' {
		buf = append(buf, '\n')
	}
	buf = append(buf, line...)
	buf = append(buf, '\n')

	tmp, err := os.CreateTemp(dir, ".known_hosts-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			cleanup()
			return fmt.Errorf("chmod %s: %w", tmpName, err)
		}
	}
	if _, err := tmp.Write(buf); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
