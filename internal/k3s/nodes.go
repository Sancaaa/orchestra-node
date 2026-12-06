package k3s

import (
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

type nodeMetrics struct {
	cpu           string
	cpuPercent    int
	memory        string
	memoryPercent int
}

// nodeUsage reads `kubectl top nodes`. k3s ships metrics-server, but it needs a
// minute after the start, so a missing answer is normal: the node is then listed
// without numbers instead of failing the whole page.
func (m *Manager) nodeUsage(cmds *Commands) map[string]nodeMetrics {
	usage := map[string]nodeMetrics{}
	text, err := m.kubectlRun(cmds, 10*time.Second, "", "top", "nodes", "--no-headers")
	if err != nil {
		return usage
	}
	// Each line: NAME CPU(cores) CPU% MEMORY(bytes) MEMORY%
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		cpuPercent, err1 := strconv.Atoi(strings.TrimSuffix(f[2], "%"))
		memoryPercent, err2 := strconv.Atoi(strings.TrimSuffix(f[4], "%"))
		if err1 != nil || err2 != nil {
			continue // "<unknown>": the node has not reported yet
		}
		usage[f[0]] = nodeMetrics{cpu: f[1], cpuPercent: cpuPercent, memory: f[3], memoryPercent: memoryPercent}
	}
	return usage
}

type nodeItemJSON struct {
	Metadata struct {
		Name              string            `json:"name"`
		CreationTimestamp string            `json:"creationTimestamp"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
	} `json:"metadata"`
	Spec struct {
		Unschedulable bool `json:"unschedulable"`
	} `json:"spec"`
	Status struct {
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
		Addresses []struct {
			Type    string `json:"type"`
			Address string `json:"address"`
		} `json:"addresses"`
		NodeInfo struct {
			KubeletVersion string `json:"kubeletVersion"`
			OSImage        string `json:"osImage"`
		} `json:"nodeInfo"`
	} `json:"status"`
}

func parseNodeItem(item nodeItemJSON, usage map[string]nodeMetrics) Node {
	node := Node{
		Name:          item.Metadata.Name,
		Unschedulable: item.Spec.Unschedulable,
		Version:       item.Status.NodeInfo.KubeletVersion,
		OSImage:       item.Status.NodeInfo.OSImage,
		Created:       item.Metadata.CreationTimestamp,
	}
	for _, c := range item.Status.Conditions {
		if c.Type == "Ready" && c.Status == "True" {
			node.Ready = true
		}
	}
	for _, a := range item.Status.Addresses {
		switch a.Type {
		case "InternalIP":
			if node.InternalIP == "" {
				node.InternalIP = a.Address
			}
		case "ExternalIP":
			if node.ExternalIP == "" {
				node.ExternalIP = a.Address
			}
		}
	}
	node.WireGuard = wireGuardState(item.Metadata.Annotations)
	for label := range item.Metadata.Labels {
		if role, ok := strings.CutPrefix(label, "node-role.kubernetes.io/"); ok {
			node.Roles = append(node.Roles, role)
		}
	}
	sort.Strings(node.Roles)
	if len(node.Roles) == 0 {
		node.Roles = []string{"worker"}
	}
	if u, ok := usage[node.Name]; ok {
		node.HasMetrics = true
		node.CPU, node.CPUPercent = u.cpu, u.cpuPercent
		node.Memory, node.MemoryPercent = u.memory, u.memoryPercent
	}
	return node
}

// Nodes lists the machines of the cluster.
func (m *Manager) Nodes(cmds *Commands) ([]Node, error) {
	var list struct {
		Items []nodeItemJSON `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, "get", "nodes"); err != nil {
		return nil, err
	}
	usage := m.nodeUsage(cmds)
	nodes := make([]Node, 0, len(list.Items))
	for _, item := range list.Items {
		nodes = append(nodes, parseNodeItem(item, usage))
	}
	return nodes, nil
}

// wireGuardState checks Flannel's node annotations for wireguard-native.
// Returns "" when the node is not using WireGuard, "up" when a WireGuard
// PublicKey has been published, and "down" when WireGuard is configured without
// a key yet.
func wireGuardState(annotations map[string]string) string {
	backend := annotations["flannel.alpha.coreos.com/backend-type"]
	if backend != "wireguard" && backend != "wireguard-native" {
		return ""
	}
	var data struct {
		PublicKey string `json:"PublicKey"`
	}
	if err := json.Unmarshal([]byte(annotations["flannel.alpha.coreos.com/backend-data"]), &data); err == nil && data.PublicKey != "" {
		return "up"
	}
	return "down"
}

func (m *Manager) DescribeNode(cmds *Commands, name string) (string, error) {
	if !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "describe", "node", name)
}

// CordonNode stops new pods from being placed on the node; the running ones stay.
func (m *Manager) CordonNode(cmds *Commands, name string) (string, error) {
	if !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "cordon", name)
}

func (m *Manager) UncordonNode(cmds *Commands, name string) (string, error) {
	if !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "uncordon", name)
}

// DrainNode cordons the node and moves its pods elsewhere. DaemonSet pods cannot
// move, and emptyDir data is lost by design, so both flags are needed for drain
// to work on a normal k3s node; the 2 minute limit keeps a stuck pod from holding
// the task (and the busy lock) forever.
func (m *Manager) DrainNode(name string, w io.Writer) error {
	if !ValidName(name) {
		return errInvalidName
	}
	return m.kubectlStream(w, "drain", name, "--ignore-daemonsets", "--delete-emptydir-data", "--timeout=120s")
}

// DeleteNode removes the node object. The machine itself is not touched: if it
// is still on, its k3s agent registers it again.
func (m *Manager) DeleteNode(cmds *Commands, name string) (string, error) {
	if !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "delete", "node", name)
}
