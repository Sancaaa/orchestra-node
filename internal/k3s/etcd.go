package k3s

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

var validSnapshotName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// EtcdSnapshot describes one snapshot reported by `k3s etcd-snapshot ls`.
type EtcdSnapshot struct {
	Name     string `json:"name"`
	Location string `json:"location,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Created  string `json:"created,omitempty"`
	Node     string `json:"node,omitempty"`
}

// EtcdSnapshotList is the capability-aware response for `GET /api/cluster/snapshots`.
type EtcdSnapshotList struct {
	Supported bool           `json:"supported"`
	Reason    string         `json:"reason,omitempty"`
	Snapshots []EtcdSnapshot `json:"snapshots"`
}

func isUnsupportedEtcdMessage(msg string) bool {
	low := strings.ToLower(msg)
	for _, marker := range []string{
		"cluster-init",
		"embedded etcd",
		"etcd is not enabled",
		"does not use etcd",
		"not supported",
		"sqlite",
		"kine",
		"etcd-snapshot",
		// k3s v1.28 `etcd-snapshot ls` without --cluster-init / token returns
		// "see server log for details: Unauthorized" when embedded etcd is off.
		"see server log for details: unauthorized",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func (m *Manager) runK3sSnapshot(cmds *Commands, args ...string) (string, error) {
	if err := m.requireLocal(); err != nil {
		return "", err
	}
	if !k3sInstalled() {
		return "", errors.New("k3s is not installed on this machine")
	}
	full := append([]string{"etcd-snapshot"}, args...)
	cmds.add(commandLine("k3s", full))

	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()

	bin := "k3s"
	if path, err := exec.LookPath("k3s"); err == nil {
		bin = path
	} else {
		bin = "/usr/local/bin/k3s"
	}
	out, err := exec.CommandContext(ctx, bin, full...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return text, errors.New(cleanError(text))
		}
		return "", err
	}
	return text, nil
}

type rawEtcdSnapshot struct {
	Name        string `json:"name"`
	NameAlt     string `json:"Name"`
	Location    string `json:"location"`
	LocationAlt string `json:"Location"`
	Size        int64  `json:"size"`
	SizeAlt     int64  `json:"Size"`
	CreatedTime string `json:"createdTime"`
	CreatedAlt  string `json:"CreatedTime"`
	Created     string `json:"created"`
	NodeName    string `json:"nodeName"`
	NodeAlt     string `json:"NodeName"`
}

func (r rawEtcdSnapshot) normalize(fallbackName string) EtcdSnapshot {
	name := firstNonEmpty(r.Name, r.NameAlt, fallbackName)
	size := r.Size
	if size == 0 {
		size = r.SizeAlt
	}
	return EtcdSnapshot{
		Name:     name,
		Location: firstNonEmpty(r.Location, r.LocationAlt),
		Size:     size,
		Created:  firstNonEmpty(r.CreatedTime, r.CreatedAlt, r.Created),
		Node:     firstNonEmpty(r.NodeName, r.NodeAlt),
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func parseEtcdSnapshotJSON(raw string) ([]EtcdSnapshot, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return []EtcdSnapshot{}, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var items []rawEtcdSnapshot
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, err
		}
		out := make([]EtcdSnapshot, 0, len(items))
		for _, item := range items {
			s := item.normalize("")
			if s.Name != "" {
				out = append(out, s)
			}
		}
		sortSnapshots(out)
		return out, nil
	}
	var mapped map[string]rawEtcdSnapshot
	if err := json.Unmarshal([]byte(trimmed), &mapped); err != nil {
		return nil, err
	}
	out := make([]EtcdSnapshot, 0, len(mapped))
	for k, item := range mapped {
		s := item.normalize(k)
		if s.Name != "" {
			out = append(out, s)
		}
	}
	sortSnapshots(out)
	return out, nil
}

func sortSnapshots(items []EtcdSnapshot) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Created != items[j].Created {
			return items[i].Created > items[j].Created
		}
		return items[i].Name < items[j].Name
	})
}

// EtcdSnapshots lists snapshots via `k3s etcd-snapshot ls -o json`. On remote
// kubeconfig mode or single-node SQLite installs without embedded etcd, it
// returns Supported: false with an explanation instead of an error.
func (m *Manager) EtcdSnapshots(cmds *Commands) (EtcdSnapshotList, error) {
	if m.IsRemote() {
		return EtcdSnapshotList{
			Supported: false,
			Reason:    "etcd snapshots are only available on the local k3s control plane (switch back to Local cluster).",
			Snapshots: []EtcdSnapshot{},
		}, nil
	}
	if !k3sInstalled() {
		return EtcdSnapshotList{
			Supported: false,
			Reason:    "k3s is not installed on this machine.",
			Snapshots: []EtcdSnapshot{},
		}, nil
	}

	out, err := m.runK3sSnapshot(cmds, "ls", "-o", "json")
	if err != nil {
		if isUnsupportedEtcdMessage(err.Error()) || isUnsupportedEtcdMessage(out) {
			return EtcdSnapshotList{
				Supported: false,
				Reason:    "Embedded etcd is not active on this node (single-node SQLite installs do not support etcd snapshots; embedded etcd requires --cluster-init).",
				Snapshots: []EtcdSnapshot{},
			}, nil
		}
		return EtcdSnapshotList{}, err
	}

	items, err := parseEtcdSnapshotJSON(out)
	if err != nil {
		return EtcdSnapshotList{}, err
	}
	return EtcdSnapshotList{
		Supported: true,
		Snapshots: items,
	}, nil
}

// CreateEtcdSnapshot triggers `k3s etcd-snapshot save [--name <name>]`.
func (m *Manager) CreateEtcdSnapshot(cmds *Commands, name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	args := []string{"save"}
	if trimmed != "" {
		if !validSnapshotName.MatchString(trimmed) || strings.Contains(trimmed, "..") {
			return "", errors.New("invalid snapshot name")
		}
		args = append(args, "--name", trimmed)
	}
	out, err := m.runK3sSnapshot(cmds, args...)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "etcd snapshot saved", nil
	}
	return out, nil
}

// DeleteEtcdSnapshot removes one snapshot via `k3s etcd-snapshot delete <name>`.
func (m *Manager) DeleteEtcdSnapshot(cmds *Commands, name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if !validSnapshotName.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return "", errors.New("invalid snapshot name")
	}
	out, err := m.runK3sSnapshot(cmds, "delete", trimmed)
	if err != nil {
		return "", err
	}
	if out == "" {
		return "etcd snapshot deleted", nil
	}
	return out, nil
}
