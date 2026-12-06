package k3s

import "errors"

// These four exist in every cluster and k3s itself depends on them. Deleting one
// would break the cluster, so it is refused here, not only hidden in the UI.
var systemNamespaces = map[string]bool{
	"default": true, "kube-system": true, "kube-public": true, "kube-node-lease": true,
}

type namespaceItemJSON struct {
	Metadata struct {
		Name              string `json:"name"`
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

func parseNamespaceItem(item namespaceItemJSON) Namespace {
	return Namespace{
		Name:    item.Metadata.Name,
		Status:  item.Status.Phase,
		Created: item.Metadata.CreationTimestamp,
		System:  systemNamespaces[item.Metadata.Name],
	}
}

func (m *Manager) Namespaces(cmds *Commands) ([]Namespace, error) {
	var list struct {
		Items []namespaceItemJSON `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, "get", "namespaces"); err != nil {
		return nil, err
	}
	namespaces := make([]Namespace, 0, len(list.Items))
	for _, item := range list.Items {
		namespaces = append(namespaces, parseNamespaceItem(item))
	}
	return namespaces, nil
}

func (m *Manager) CreateNamespace(cmds *Commands, name string) (string, error) {
	if !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "create", "namespace", name)
}

// DeleteNamespace deletes the namespace and everything inside it.
func (m *Manager) DeleteNamespace(cmds *Commands, name string) (string, error) {
	if !ValidName(name) {
		return "", errInvalidName
	}
	if systemNamespaces[name] {
		return "", errors.New("this is a system namespace and cannot be deleted")
	}
	return m.kubectl(cmds, "delete", "namespace", name, "--wait=false")
}
