package k3s

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	contextsDirName   = "contexts"
	contextsIndexFile = "index.json"
	maxKubeconfigSize = 1 << 20 // 1 MB
)

var (
	validContextID   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	validContextFlag = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,127}$`)
)

// KubeContext describes a stored remote kubeconfig entry. Raw kubeconfig
// bytes are stored with mode 0600 under <dataDir>/contexts/ and never returned.
type KubeContext struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Context string `json:"context,omitempty"`
	Server  string `json:"server,omitempty"`
	Active  bool   `json:"active"`
	Created string `json:"created,omitempty"`
}

type contextIndex struct {
	Active string        `json:"active,omitempty"`
	Items  []KubeContext `json:"items"`
}

func (m *Manager) contextsDir() string {
	if m == nil || m.dataDir == "" {
		return ""
	}
	return filepath.Join(m.dataDir, contextsDirName)
}

func (m *Manager) contextKubeconfigPath(id string) string {
	dir := m.contextsDir()
	if dir == "" || !validContextID.MatchString(id) {
		return ""
	}
	return filepath.Join(dir, id+".kubeconfig")
}

func (m *Manager) readContextIndex() (contextIndex, error) {
	dir := m.contextsDir()
	if dir == "" {
		return contextIndex{Items: []KubeContext{}}, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, contextsIndexFile))
	if errors.Is(err, os.ErrNotExist) {
		return contextIndex{Items: []KubeContext{}}, nil
	}
	if err != nil {
		return contextIndex{}, err
	}
	var idx contextIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return contextIndex{}, fmt.Errorf("read contexts index: %w", err)
	}
	if idx.Items == nil {
		idx.Items = []KubeContext{}
	}
	return idx, nil
}

func (m *Manager) writeContextIndex(idx contextIndex) error {
	dir := m.contextsDir()
	if dir == "" {
		return errors.New("data directory is not configured")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	if idx.Items == nil {
		idx.Items = []KubeContext{}
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, contextsIndexFile), append(data, '\n'), 0o600)
}

func (m *Manager) syncActiveLocked(idx contextIndex) {
	m.activeID = ""
	m.activeKCPath = ""
	m.activeContext = ""
	if idx.Active == "" {
		return
	}
	for _, item := range idx.Items {
		if item.ID != idx.Active {
			continue
		}
		kcPath := m.contextKubeconfigPath(item.ID)
		if kcPath == "" {
			return
		}
		m.activeID = item.ID
		m.activeKCPath = kcPath
		m.activeContext = item.Context
		return
	}
}

func (m *Manager) loadActiveContext() {
	if m == nil {
		return
	}
	m.ctxMu.Lock()
	defer m.ctxMu.Unlock()
	idx, err := m.readContextIndex()
	if err != nil {
		return
	}
	m.syncActiveLocked(idx)
}

// IsRemote reports whether kubectl/Helm operations currently target a stored
// remote kubeconfig context instead of the local k3s control plane.
func (m *Manager) IsRemote() bool {
	if m == nil {
		return false
	}
	m.ctxMu.RLock()
	defer m.ctxMu.RUnlock()
	return m.activeKCPath != ""
}

// ActiveKubeContext returns the currently selected remote context, if any.
func (m *Manager) ActiveKubeContext() (KubeContext, bool) {
	if m == nil {
		return KubeContext{}, false
	}
	m.ctxMu.RLock()
	activeID := m.activeID
	m.ctxMu.RUnlock()
	if activeID == "" {
		return KubeContext{}, false
	}
	m.ctxMu.RLock()
	defer m.ctxMu.RUnlock()
	idx, err := m.readContextIndex()
	if err != nil {
		return KubeContext{}, false
	}
	for _, item := range idx.Items {
		if item.ID == activeID {
			item.Active = true
			return item, true
		}
	}
	return KubeContext{}, false
}

// ListContexts returns all saved remote kubeconfig contexts without their
// underlying credentials.
func (m *Manager) ListContexts() ([]KubeContext, error) {
	if m == nil {
		return []KubeContext{}, nil
	}
	m.ctxMu.RLock()
	defer m.ctxMu.RUnlock()
	idx, err := m.readContextIndex()
	if err != nil {
		return nil, err
	}
	out := make([]KubeContext, len(idx.Items))
	for i, item := range idx.Items {
		item.Active = item.ID != "" && item.ID == idx.Active
		out[i] = item
	}
	return out, nil
}

type parsedKubeconfig struct {
	contextName string
	server      string
}

func inspectKubeconfig(raw, requestedContext string) (parsedKubeconfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedKubeconfig{}, errors.New("kubeconfig is empty")
	}
	if len(raw) > maxKubeconfigSize {
		return parsedKubeconfig{}, errors.New("kubeconfig is larger than 1 MB")
	}

	docs, err := parseManifestDocs(trimmed)
	if err != nil {
		return parsedKubeconfig{}, fmt.Errorf("invalid kubeconfig YAML/JSON: %w", err)
	}
	if len(docs) != 1 {
		return parsedKubeconfig{}, errors.New("kubeconfig must contain a single configuration document")
	}
	root, ok := docs[0].(map[string]any)
	if !ok {
		return parsedKubeconfig{}, errors.New("kubeconfig root must be a mapping")
	}

	// Refuse client-side exec credential plugins so an uploaded kubeconfig cannot
	// execute arbitrary binaries on the control plane host.
	if users, ok := root["users"].([]any); ok {
		for _, u := range users {
			entry, ok := u.(map[string]any)
			if !ok {
				continue
			}
			if userObj, ok := entry["user"].(map[string]any); ok {
				if execCfg, exists := userObj["exec"]; exists && execCfg != nil {
					return parsedKubeconfig{}, errors.New("kubeconfigs with user.exec credential plugins are not allowed")
				}
			}
		}
	}

	clusterServers := map[string]string{}
	firstServer := ""
	if clusters, ok := root["clusters"].([]any); ok {
		for _, c := range clusters {
			entry, ok := c.(map[string]any)
			if !ok {
				continue
			}
			cName := strField(entry, "name")
			cServer := nestedStr(entry, "cluster", "server")
			if cName != "" && cServer != "" {
				clusterServers[cName] = cServer
			}
			if firstServer == "" && cServer != "" {
				firstServer = cServer
			}
		}
	}
	if len(clusterServers) == 0 && firstServer == "" {
		return parsedKubeconfig{}, errors.New("kubeconfig has no clusters[].cluster.server entry")
	}

	ctxCluster := map[string]string{}
	ctxOrder := []string{}
	if contexts, ok := root["contexts"].([]any); ok {
		for _, c := range contexts {
			entry, ok := c.(map[string]any)
			if !ok {
				continue
			}
			name := strField(entry, "name")
			if name == "" {
				continue
			}
			ctxOrder = append(ctxOrder, name)
			ctxCluster[name] = nestedStr(entry, "context", "cluster")
		}
	}

	chosenCtx := strings.TrimSpace(requestedContext)
	if chosenCtx != "" {
		if !validContextFlag.MatchString(chosenCtx) {
			return parsedKubeconfig{}, errors.New("context name contains invalid characters")
		}
		if len(ctxOrder) > 0 {
			if _, exists := ctxCluster[chosenCtx]; !exists {
				return parsedKubeconfig{}, fmt.Errorf("context %q was not found in kubeconfig", chosenCtx)
			}
		}
	} else {
		cur := strings.TrimSpace(strField(root, "current-context"))
		if cur != "" {
			if !validContextFlag.MatchString(cur) {
				return parsedKubeconfig{}, errors.New("current-context in kubeconfig contains invalid characters")
			}
			chosenCtx = cur
		} else if len(ctxOrder) == 1 && validContextFlag.MatchString(ctxOrder[0]) {
			chosenCtx = ctxOrder[0]
		}
	}

	server := firstServer
	if chosenCtx != "" {
		if cName := ctxCluster[chosenCtx]; cName != "" && clusterServers[cName] != "" {
			server = clusterServers[cName]
		}
	}
	return parsedKubeconfig{contextName: chosenCtx, server: server}, nil
}

func randomContextID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "ctx-" + hex.EncodeToString(b[:]), nil
}

// AddContext validates and stores a remote kubeconfig with mode 0600 inside
// <dataDir>/contexts/ and returns the created metadata entry.
func (m *Manager) AddContext(name, kubeconfig, contextName string) (KubeContext, error) {
	if m == nil || m.dataDir == "" {
		return KubeContext{}, errors.New("data directory is not configured")
	}
	parsed, err := inspectKubeconfig(kubeconfig, contextName)
	if err != nil {
		return KubeContext{}, err
	}

	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = parsed.contextName
	}
	if displayName == "" {
		displayName = parsed.server
	}
	if displayName == "" || len(displayName) > 64 || strings.ContainsAny(displayName, "\r\n\t") {
		return KubeContext{}, errors.New("context display name must be 1 to 64 printable characters")
	}

	m.ctxMu.Lock()
	defer m.ctxMu.Unlock()

	idx, err := m.readContextIndex()
	if err != nil {
		return KubeContext{}, err
	}
	id, err := randomContextID()
	if err != nil {
		return KubeContext{}, err
	}

	dir := m.contextsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return KubeContext{}, err
	}
	_ = os.Chmod(dir, 0o700)

	kcPath := m.contextKubeconfigPath(id)
	if err := os.WriteFile(kcPath, []byte(kubeconfig), 0o600); err != nil {
		return KubeContext{}, err
	}

	entry := KubeContext{
		ID:      id,
		Name:    displayName,
		Context: parsed.contextName,
		Server:  parsed.server,
		Created: time.Now().UTC().Format(time.RFC3339),
	}
	idx.Items = append(idx.Items, entry)
	if err := m.writeContextIndex(idx); err != nil {
		_ = os.Remove(kcPath)
		return KubeContext{}, err
	}
	return entry, nil
}

// SelectContext switches active kubectl/Helm target to the given context ID,
// or back to the local cluster when id is "" or "local".
func (m *Manager) SelectContext(id string) error {
	if m == nil || m.dataDir == "" {
		return errors.New("data directory is not configured")
	}
	m.ctxMu.Lock()
	defer m.ctxMu.Unlock()

	idx, err := m.readContextIndex()
	if err != nil {
		return err
	}

	target := strings.TrimSpace(id)
	if target == "" || target == "local" {
		idx.Active = ""
		if err := m.writeContextIndex(idx); err != nil {
			return err
		}
		m.syncActiveLocked(idx)
		return nil
	}

	if !validContextID.MatchString(target) {
		return errors.New("invalid context id")
	}
	found := false
	for _, item := range idx.Items {
		if item.ID == target {
			found = true
			break
		}
	}
	if !found {
		return errors.New("context not found")
	}
	if _, err := os.Stat(m.contextKubeconfigPath(target)); err != nil {
		return errors.New("stored kubeconfig file is missing")
	}

	idx.Active = target
	if err := m.writeContextIndex(idx); err != nil {
		return err
	}
	m.syncActiveLocked(idx)
	return nil
}

// DeleteContext removes a stored remote kubeconfig file and index entry. If the
// deleted context was active, it switches back to the local cluster.
func (m *Manager) DeleteContext(id string) error {
	if m == nil || m.dataDir == "" {
		return errors.New("data directory is not configured")
	}
	target := strings.TrimSpace(id)
	if !validContextID.MatchString(target) {
		return errors.New("invalid context id")
	}

	m.ctxMu.Lock()
	defer m.ctxMu.Unlock()

	idx, err := m.readContextIndex()
	if err != nil {
		return err
	}
	kept := make([]KubeContext, 0, len(idx.Items))
	removed := false
	for _, item := range idx.Items {
		if item.ID == target {
			removed = true
			continue
		}
		kept = append(kept, item)
	}
	if !removed {
		return errors.New("context not found")
	}
	idx.Items = kept
	if idx.Active == target {
		idx.Active = ""
	}
	if err := m.writeContextIndex(idx); err != nil {
		return err
	}
	_ = os.Remove(m.contextKubeconfigPath(target))
	m.syncActiveLocked(idx)
	return nil
}
