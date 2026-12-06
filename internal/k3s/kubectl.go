package k3s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Every call to the cluster goes through this file. Arguments are always passed
// to kubectl one by one, never joined into a string for `sh -c`, so a name typed
// in the browser can never become a shell command (CLAUDE.md, hard rules).

const (
	kubeconfigPath = "/etc/rancher/k3s/k3s.yaml"
	defaultTimeout = 30 * time.Second
	streamTimeout  = 20 * time.Minute
)

var errInvalidName = errors.New("invalid name: use lower-case letters, digits, '-' and '.'")

// dnsName is the shape Kubernetes wants for the names of objects.
var dnsName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

// ValidName reports whether s can be the name of a Kubernetes object. It also
// guarantees that s does not start with '-', so it can never be read as a flag.
func ValidName(s string) bool {
	return len(s) <= 253 && dnsName.MatchString(s)
}

// Commands collects the commands one request ran, written the way a person would
// type them: the browser shows them next to the result (show-command mode, OD-02).
//
// The handler makes one and passes a pointer down to the Manager method, which
// passes it on to every kubectl call. That is plainer than having every method
// also return its commands: the methods keep their results as they were, and the
// list fills itself at the one place where commands are actually run. A nil
// *Commands records nothing (the status poll does not need them).
type Commands []string

func (c *Commands) add(line string) {
	if c != nil {
		*c = append(*c, line)
	}
}

// safeArg is an argument that needs no quotes in a shell.
var safeArg = regexp.MustCompile(`^[A-Za-z0-9_./:=,@%+^-]+$`)

// commandLine joins a command the way it would be typed in a shell, quoting the
// arguments that need it, so the line can be pasted into a terminal as it is.
func commandLine(name string, args []string) string {
	parts := []string{name}
	for _, arg := range args {
		if safeArg.MatchString(arg) {
			parts = append(parts, arg)
		} else {
			// Single quotes keep everything as it is; a quote inside is closed,
			// escaped and reopened: it's -> 'it'\''s'.
			parts = append(parts, "'"+strings.ReplaceAll(arg, "'", `'\''`)+"'")
		}
	}
	return strings.Join(parts, " ")
}

// kubectlLine is a kubectl call as a person would type it. It always says
// "kubectl", also when the program runs `k3s kubectl` (the same program), and it
// leaves out what the dashboard adds only to read the answer: "-o json" and
// "--no-headers". The page says so once.
func kubectlLine(args []string) string {
	var shown []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) && (args[i+1] == "json" || strings.HasPrefix(args[i+1], "go-template=")) {
			i++
			continue
		}
		if args[i] == "--kubeconfig" && i+1 < len(args) {
			i++
			continue
		}
		if args[i] == "--no-headers" {
			continue
		}
		shown = append(shown, args[i])
	}
	return commandLine("kubectl", shown)
}

func (m *Manager) kubeTarget() (kcPath, ctxName string) {
	if m == nil {
		return "", ""
	}
	m.ctxMu.RLock()
	defer m.ctxMu.RUnlock()
	return m.activeKCPath, m.activeContext
}

func (m *Manager) kubeArgs(args []string) []string {
	kcPath, ctxName := m.kubeTarget()
	if kcPath == "" {
		return args
	}
	prefix := []string{"--kubeconfig", kcPath}
	if ctxName != "" {
		prefix = append(prefix, "--context", ctxName)
	}
	out := make([]string, 0, len(prefix)+len(args))
	out = append(out, prefix...)
	out = append(out, args...)
	return out
}

// kubectlCommand finds kubectl, or `k3s kubectl` when only k3s is installed
// (the k3s installer links kubectl to k3s, but a hand-made install may not).
// It points KUBECONFIG at the file k3s writes: a stand-alone kubectl would
// otherwise look in ~/.kube/config and find nothing.
func (m *Manager) kubectlCommand(ctx context.Context, args ...string) *exec.Cmd {
	fullArgs := m.kubeArgs(args)
	var cmd *exec.Cmd
	if path, err := exec.LookPath("kubectl"); err == nil {
		cmd = exec.CommandContext(ctx, path, fullArgs...)
	} else if path, err := exec.LookPath("k3s"); err == nil {
		cmd = exec.CommandContext(ctx, path, append([]string{"kubectl"}, fullArgs...)...)
	} else {
		cmd = exec.CommandContext(ctx, "kubectl", fullArgs...) // fails with ErrNotFound, reported by the caller
	}
	cmd.Env = os.Environ()
	kcPath, _ := m.kubeTarget()
	if kcPath == "" && os.Getenv("KUBECONFIG") == "" {
		if _, err := os.Stat(kubeconfigPath); err == nil {
			cmd.Env = append(cmd.Env, "KUBECONFIG="+kubeconfigPath)
		}
	}
	return cmd
}

// checkKubeconfig refuses to run kubectl when it has no kubeconfig to read. Without
// one, kubectl does not stop: it tries http://localhost:8080, and when this
// dashboard is what listens there (its default port), kubectl gets a 404 page and
// prints "the server could not find the requested resource". Saying plainly that
// there is no cluster is much clearer.
func (m *Manager) checkKubeconfig() error {
	if kcPath, _ := m.kubeTarget(); kcPath != "" {
		if _, err := os.Stat(kcPath); err == nil {
			return nil
		}
		return fmt.Errorf("active remote kubeconfig %s is missing", kcPath)
	}
	if os.Getenv("KUBECONFIG") != "" {
		return nil
	}
	if _, err := os.Stat(kubeconfigPath); err == nil {
		return nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".kube", "config")); err == nil {
			return nil
		}
	}
	return errors.New("no kubeconfig found: k3s is not installed, or not started, on this machine")
}

// klogLine matches the log lines kubectl's libraries print to stderr, such as
// `E1121 20:35:49.367759 34328 memcache.go:265] "Unhandled Error" ...`. They repeat
// the one real message several times and bury it.
var klogLine = regexp.MustCompile(`^[EWIF]\d{4} \d\d:\d\d:\d\d`)

func cleanError(text string) string {
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		if !klogLine.MatchString(line) && strings.TrimSpace(line) != "" {
			keep = append(keep, line)
		}
	}
	if len(keep) == 0 {
		return strings.TrimSpace(text)
	}
	return strings.Join(keep, "\n")
}

func (m *Manager) kubectlRunCode(cmds *Commands, timeout time.Duration, stdin string, args ...string) (stdoutText, stderrText string, exitCode int, err error) {
	if err := m.checkKubeconfig(); err != nil {
		return "", "", 0, err
	}
	line := kubectlLine(m.kubeArgs(args))
	if stdin != "" {
		line += " < manifest.yaml" // the manifest came on stdin, as from a file
	}
	cmds.add(line)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := m.kubectlCommand(ctx, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "", 0, errors.New("kubectl was not found: install k3s first")
		}
		if ctx.Err() == context.DeadlineExceeded {
			return stdout.String(), stderr.String(), 0, errors.New("kubectl did not answer in time")
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return stdout.String(), stderr.String(), exit.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), 0, err
	}
	return stdout.String(), stderr.String(), 0, nil
}

// kubectlRun runs kubectl and returns what it printed. On failure the error is
// kubectl's own message, which is already the most useful thing to show. The
// command is recorded before it runs, so a command that failed is shown too.
func (m *Manager) kubectlRun(cmds *Commands, timeout time.Duration, stdin string, args ...string) (string, error) {
	stdout, stderr, code, err := m.kubectlRunCode(cmds, timeout, stdin, args...)
	if err != nil {
		return stdout, err
	}
	if code != 0 {
		message := cleanError(stderr)
		if message == "" {
			message = strings.TrimSpace(stdout)
		}
		if message == "" {
			message = fmt.Sprintf("exit status %d", code)
		}
		return stdout, errors.New(message)
	}
	return strings.TrimSpace(stdout), nil
}

func (m *Manager) kubectl(cmds *Commands, args ...string) (string, error) {
	return m.kubectlRun(cmds, defaultTimeout, "", args...)
}

// kubectlJSON runs `kubectl <args> -o json` and decodes the answer into out.
func (m *Manager) kubectlJSON(cmds *Commands, out any, args ...string) error {
	text, err := m.kubectl(cmds, append(args, "-o", "json")...)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(text), out)
}

// limitedBuffer stores at most limit bytes and discards the rest while always
// reporting len(p) written so a noisy child process never sees a broken pipe.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if rem := b.limit - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// kubectlCombined runs kubectl and returns everything it printed, both streams,
// and the exit code. It is for `kubectl exec`: a command that fails inside the pod
// (an nslookup that finds nothing) is an answer to show, not an error of the
// dashboard. err is set only when kubectl itself could not run.
func (m *Manager) kubectlCombined(cmds *Commands, timeout time.Duration, args ...string) (string, int, error) {
	if err := m.checkKubeconfig(); err != nil {
		return "", 0, err
	}
	cmds.add(kubectlLine(m.kubeArgs(args)))

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := m.kubectlCommand(ctx, args...)
	out := &limitedBuffer{limit: maxExecOutput + 1}
	cmd.Stdout = out
	cmd.Stderr = out

	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out.String(), 0, nil
	case ctx.Err() == context.DeadlineExceeded:
		return out.String(), 0, errors.New("the command did not finish in time")
	case errors.As(err, &exit):
		return cleanError(out.String()), exit.ExitCode(), nil
	case errors.Is(err, exec.ErrNotFound):
		return "", 0, errors.New("kubectl was not found: install k3s first")
	}
	return "", 0, err
}

// kubectlStream runs kubectl with a bounded timeout and sends its output to w as
// it comes. It is for commands that take a while, like drain. It writes the
// command first, as "$ kubectl ...", so the log reads like a terminal session.
func (m *Manager) kubectlStream(w io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), streamTimeout)
	defer cancel()
	return m.kubectlStreamCtx(ctx, w, args...)
}

func (m *Manager) kubectlStreamCtx(ctx context.Context, w io.Writer, args ...string) error {
	if err := m.checkKubeconfig(); err != nil {
		return err
	}
	fmt.Fprintln(w, "$ "+kubectlLine(m.kubeArgs(args)))
	cmd := m.kubectlCommand(ctx, args...)
	// The same writer for both: os/exec then uses one pipe, so lines of the two
	// streams never get mixed in the middle.
	cmd.Stdout = w
	cmd.Stderr = w
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("kubectl was not found: install k3s first")
		}
		if ctx.Err() == context.DeadlineExceeded {
			return errors.New("kubectl timed out")
		}
		return err
	}
	return nil
}

// namespaceArgs turns the namespace of a request into kubectl flags. "" and
// "all" mean every namespace.
func namespaceArgs(namespace string) ([]string, error) {
	if namespace == "" || namespace == "all" {
		return []string{"-A"}, nil // short for --all-namespaces, and what people type
	}
	if !ValidName(namespace) {
		return nil, errInvalidName
	}
	return []string{"-n", namespace}, nil
}
