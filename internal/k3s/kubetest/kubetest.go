// Package kubetest builds a lightweight cross-platform stub `kubectl` binary
// once per test run so internal/k3s and internal/web tests exercise the real
// subprocess execution paths on Windows, macOS and Linux with zero skipped tests.
package kubetest

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// Rule matches any kubectl invocation whose arguments start with Match.
type Rule struct {
	Match    []string `json:"match"`
	Stdout   string   `json:"stdout,omitempty"`
	Stderr   string   `json:"stderr,omitempty"`
	ExitCode int      `json:"exit_code,omitempty"`
	DelayMs  int      `json:"delay_ms,omitempty"`
}

// Call records one invocation of the stub kubectl binary.
type Call struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin,omitempty"`
}

// Stub represents a configured stub kubectl installation for a single test.
type Stub struct {
	logPath string
}

var (
	buildOnce sync.Once
	binDir    string
	buildErr  error
)

func ensureBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "k3s-kubestub-*")
		if err != nil {
			buildErr = err
			return
		}
		name := "kubectl"
		if runtime.GOOS == "windows" {
			name = "kubectl.exe"
		}
		outPath := filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", outPath, "orchestra-node/internal/k3s/kubetest/cmd")
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &exec.Error{Name: string(out), Err: err}
			return
		}
		binDir = dir
	})
	if buildErr != nil {
		t.Fatalf("build kubestub: %v", buildErr)
	}
	return binDir
}

// Install puts the stub kubectl ahead of PATH and sets KUBECONFIG for the
// duration of t.
func Install(t *testing.T, rules []Rule) *Stub {
	t.Helper()
	return InstallTools(t, []string{"kubectl"}, rules)
}

// InstallTools places stub binaries for the named CLIs (e.g. "kubectl",
// "helm", "k3s") in a per-test directory at the front of PATH.
func InstallTools(t *testing.T, tools []string, rules []Rule) *Stub {
	t.Helper()
	bin := ensureBinary(t)
	dir := t.TempDir()

	srcName := "kubectl"
	if runtime.GOOS == "windows" {
		srcName = "kubectl.exe"
	}
	srcBytes, err := os.ReadFile(filepath.Join(bin, srcName))
	if err != nil {
		t.Fatalf("read stub binary: %v", err)
	}
	toolDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		name := tool
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(toolDir, name), srcBytes, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	rulesPath := filepath.Join(dir, "rules.json")
	data, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rulesPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	kubeconfig := filepath.Join(dir, "kubeconfig")
	if err := os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "calls.jsonl")

	t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("KUBECONFIG", kubeconfig)
	t.Setenv("KUBESTUB_RULES", rulesPath)
	t.Setenv("KUBESTUB_LOG", logPath)
	return &Stub{logPath: logPath}
}

// Calls returns every recorded invocation of the stub kubectl in order.
func (s *Stub) Calls(t *testing.T) []Call {
	t.Helper()
	f, err := os.Open(s.logPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var calls []Call
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var c Call
		if err := json.Unmarshal(sc.Bytes(), &c); err == nil {
			calls = append(calls, c)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return calls
}
