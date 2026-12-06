package k3s

import "encoding/json"

// Overview gathers everything the Overview page needs in two kubectl calls
// (one combined `kubectl get` for nodes, pods, workloads, namespaces and events,
// plus `kubectl top nodes`), instead of six HTTP polls spawning ~10 subprocesses
// every 5 seconds (K7 / OD-21).
func (m *Manager) Overview(cmds *Commands) (Overview, error) {
	status := m.Status()
	out := Overview{
		Status:     status,
		Nodes:      []Node{},
		Pods:       []Pod{},
		Workloads:  []Workload{},
		Namespaces: []Namespace{},
		Events:     []Event{},
	}
	// If k3s is installed and stopped, or not installed and no external KUBECONFIG
	// is set, return status immediately without spawning kubectl subprocesses.
	if !status.Remote && ((status.Installed && !status.Running) || (!status.Installed && m.checkKubeconfig() != nil)) {
		return out, nil
	}

	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, "get", "nodes,pods,deployments,statefulsets,daemonsets,namespaces,events", "-A"); err != nil {
		return out, err
	}

	var rawNodes []nodeItemJSON
	var rawEvents []eventItemJSON
	for _, raw := range list.Items {
		var head struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			continue
		}
		switch head.Kind {
		case "Node":
			var item nodeItemJSON
			if json.Unmarshal(raw, &item) == nil {
				rawNodes = append(rawNodes, item)
			}
		case "Pod":
			var item podItemJSON
			if json.Unmarshal(raw, &item) == nil {
				out.Pods = append(out.Pods, parsePodItem(item, nil))
			}
		case "Deployment", "StatefulSet", "DaemonSet":
			var item workloadItemJSON
			if json.Unmarshal(raw, &item) == nil {
				out.Workloads = append(out.Workloads, parseWorkloadItem(item))
			}
		case "Namespace":
			var item namespaceItemJSON
			if json.Unmarshal(raw, &item) == nil {
				out.Namespaces = append(out.Namespaces, parseNamespaceItem(item))
			}
		case "Event":
			var item eventItemJSON
			if json.Unmarshal(raw, &item) == nil {
				rawEvents = append(rawEvents, item)
			}
		}
	}

	usage := m.nodeUsage(cmds)
	for _, item := range rawNodes {
		out.Nodes = append(out.Nodes, parseNodeItem(item, usage))
	}
	sortPods(out.Pods)
	sortWorkloads(out.Workloads)
	out.Events = parseAndLimitEvents(rawEvents, 15)
	return out, nil
}
