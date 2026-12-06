package k3s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

var (
	validHelmChart   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)
	validHelmVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

const (
	maxHelmValuesSize = 256 << 10
	maxHelmTextSize   = 512 << 10
)

// HelmRelease describes one Helm release returned by `helm list -A -o json`.
type HelmRelease struct {
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	Revision   string `json:"revision"`
	Updated    string `json:"updated"`
	Status     string `json:"status"`
	Chart      string `json:"chart"`
	AppVersion string `json:"app_version"`
}

// HelmList wraps release listing alongside CLI installation detection so the UI
// degrades cleanly when `helm` is not present.
type HelmList struct {
	Installed bool          `json:"installed"`
	Message   string        `json:"message,omitempty"`
	Releases  []HelmRelease `json:"releases"`
}

// HelmRevision is one entry from `helm history <release> -n <namespace> -o json`.
type HelmRevision struct {
	Revision    int    `json:"revision"`
	Updated     string `json:"updated"`
	Status      string `json:"status"`
	Chart       string `json:"chart"`
	AppVersion  string `json:"app_version"`
	Description string `json:"description"`
}

// HelmUpgradeRequest carries parameters for `helm upgrade`.
type HelmUpgradeRequest struct {
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Chart       string `json:"chart"`
	Version     string `json:"version,omitempty"`
	ValuesYAML  string `json:"values_yaml,omitempty"`
	ReuseValues bool   `json:"reuse_values"`
	ResetValues bool   `json:"reset_values"`
}

func helmInstalled() (string, bool) {
	path, err := exec.LookPath("helm")
	return path, err == nil && path != ""
}

func helmLine(args []string) string {
	shown := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--kubeconfig" && i+1 < len(args) {
			i++
			continue
		}
		shown = append(shown, args[i])
	}
	return commandLine("helm", shown)
}

func (m *Manager) helmArgs(args []string) []string {
	kcPath, ctxName := m.kubeTarget()
	if kcPath == "" {
		return args
	}
	prefix := []string{"--kubeconfig", kcPath}
	if ctxName != "" {
		prefix = append(prefix, "--kube-context", ctxName)
	}
	out := make([]string, 0, len(prefix)+len(args))
	out = append(out, prefix...)
	out = append(out, args...)
	return out
}

func (m *Manager) helmRun(cmds *Commands, stdinText string, args ...string) (string, error) {
	helmBin, ok := helmInstalled()
	if !ok {
		return "", errors.New("helm CLI is not installed in PATH on this machine")
	}
	if err := m.checkKubeconfig(); err != nil {
		return "", err
	}

	fullArgs := m.helmArgs(args)
	cmds.add(helmLine(fullArgs))

	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, helmBin, fullArgs...)
	cmd.Env = os.Environ()
	kcPath, _ := m.kubeTarget()
	if kcPath == "" && os.Getenv("KUBECONFIG") == "" {
		if _, err := os.Stat(kubeconfigPath); err == nil {
			cmd.Env = append(cmd.Env, "KUBECONFIG="+kubeconfigPath)
		}
	}
	if stdinText != "" {
		cmd.Stdin = strings.NewReader(stdinText)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("helm timed out")
		}
		if msg := cleanError(stderr.String()); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(stdout.String()), nil
}

// HelmReleases lists Helm releases across all namespaces or one namespace. If
// the helm binary is missing, it returns Installed: false without an error.
func (m *Manager) HelmReleases(cmds *Commands, namespace string) (HelmList, error) {
	if namespace != "" && !ValidName(namespace) {
		return HelmList{}, errInvalidName
	}
	if _, ok := helmInstalled(); !ok {
		return HelmList{
			Installed: false,
			Message:   "helm CLI is not installed on this machine. Install helm v3+ in PATH to inspect and upgrade releases.",
			Releases:  []HelmRelease{},
		}, nil
	}

	args := []string{"list", "-o", "json"}
	if namespace != "" {
		args = append(args, "-n", namespace)
	} else {
		args = append(args, "-A")
	}
	out, err := m.helmRun(cmds, "", args...)
	if err != nil {
		return HelmList{}, err
	}
	if out == "" || out == "null" {
		return HelmList{Installed: true, Releases: []HelmRelease{}}, nil
	}

	var raw []struct {
		Name       string `json:"name"`
		Namespace  string `json:"namespace"`
		Revision   any    `json:"revision"`
		Updated    string `json:"updated"`
		Status     string `json:"status"`
		Chart      string `json:"chart"`
		AppVersion string `json:"app_version"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return HelmList{}, fmt.Errorf("parse helm releases: %w", err)
	}
	releases := make([]HelmRelease, 0, len(raw))
	for _, r := range raw {
		rev := ""
		if r.Revision != nil {
			rev = fmt.Sprint(r.Revision)
		}
		releases = append(releases, HelmRelease{
			Name:       r.Name,
			Namespace:  r.Namespace,
			Revision:   rev,
			Updated:    r.Updated,
			Status:     r.Status,
			Chart:      r.Chart,
			AppVersion: r.AppVersion,
		})
	}
	return HelmList{Installed: true, Releases: releases}, nil
}

// HelmHistory returns revision history for one release.
func (m *Manager) HelmHistory(cmds *Commands, namespace, name string) ([]HelmRevision, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return nil, errInvalidName
	}
	out, err := m.helmRun(cmds, "", "history", name, "-n", namespace, "--max", "50", "-o", "json")
	if err != nil {
		return nil, err
	}
	if out == "" || out == "null" {
		return []HelmRevision{}, nil
	}
	var items []HelmRevision
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		return nil, fmt.Errorf("parse helm history: %w", err)
	}
	if items == nil {
		items = []HelmRevision{}
	}
	return items, nil
}

// HelmValues returns computed or user-supplied values YAML for one release.
func (m *Manager) HelmValues(cmds *Commands, namespace, name string, all bool) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	args := []string{"get", "values", name, "-n", namespace}
	if all {
		args = append(args, "--all")
	}
	out, err := m.helmRun(cmds, "", args...)
	if err != nil {
		return "", err
	}
	if len(out) > maxHelmTextSize {
		out = out[:maxHelmTextSize] + "\n(cut off: more than 512 KB)"
	}
	return out, nil
}

// HelmManifest returns the rendered Kubernetes manifest for one release.
func (m *Manager) HelmManifest(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	out, err := m.helmRun(cmds, "", "get", "manifest", name, "-n", namespace)
	if err != nil {
		return "", err
	}
	if len(out) > maxHelmTextSize {
		out = out[:maxHelmTextSize] + "\n(cut off: more than 512 KB)"
	}
	return out, nil
}

// HelmRollback rolls back a release to revision (or the previous revision when
// revision is 0).
func (m *Manager) HelmRollback(cmds *Commands, namespace, name string, revision int) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	if revision < 0 {
		return "", errors.New("revision must be 0 or higher")
	}
	args := []string{"rollback", name}
	if revision > 0 {
		args = append(args, strconv.Itoa(revision))
	}
	args = append(args, "-n", namespace)
	out, err := m.helmRun(cmds, "", args...)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "release rolled back", nil
	}
	return out, nil
}

// HelmUpgrade runs `helm upgrade <name> <chart> -n <namespace>` with optional
// version and values YAML passed over stdin (`-f -`).
func (m *Manager) HelmUpgrade(cmds *Commands, req HelmUpgradeRequest) (string, error) {
	if !ValidName(req.Namespace) || !ValidName(req.Name) {
		return "", errInvalidName
	}
	chart := strings.TrimSpace(req.Chart)
	if !validHelmChart.MatchString(chart) || strings.Contains(chart, "..") {
		return "", errors.New("invalid chart reference")
	}
	version := strings.TrimSpace(req.Version)
	if version != "" && !validHelmVersion.MatchString(version) {
		return "", errors.New("invalid chart version")
	}
	if req.ReuseValues && req.ResetValues {
		return "", errors.New("choose either reuse_values or reset_values, not both")
	}
	values := strings.TrimSpace(req.ValuesYAML)
	if len(values) > maxHelmValuesSize {
		return "", errors.New("values YAML is larger than 256 KB")
	}
	if values != "" {
		if _, err := parseManifestDocs(values); err != nil {
			return "", fmt.Errorf("invalid values YAML: %w", err)
		}
	}

	args := []string{"upgrade", req.Name, chart, "-n", req.Namespace}
	if version != "" {
		args = append(args, "--version", version)
	}
	if req.ReuseValues {
		args = append(args, "--reuse-values")
	} else if req.ResetValues {
		args = append(args, "--reset-values")
	}
	if values != "" {
		args = append(args, "-f", "-")
	}

	out, err := m.helmRun(cmds, values, args...)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "release upgraded", nil
	}
	return out, nil
}
