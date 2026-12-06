package k3s

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// ConfigMaps and Secrets: the settings a pod reads as environment variables or
// files (roadmap day 24). A Secret's values never leave this program: the browser
// gets the names of the keys only.

// configKey is the Kubernetes rule for the keys of a ConfigMap or a Secret.
var configKey = regexp.MustCompile(`^[-._a-zA-Z0-9]+$`)

// maxConfigBytes keeps a ConfigMap well below the 1 MiB Kubernetes allows.
const maxConfigBytes = 512 << 10

// ValidConfigData checks the keys and the size of what a form sends.
func ValidConfigData(data map[string]string) error {
	if len(data) == 0 {
		return errors.New("add at least one key")
	}
	size := 0
	for key, value := range data {
		if len(key) > 253 || !configKey.MatchString(key) {
			return errors.New("a key may only have letters, digits, '-', '_' and '.': " + key)
		}
		size += len(key) + len(value)
	}
	if size > maxConfigBytes {
		return errors.New("the values are too big (more than 512 KB)")
	}
	return nil
}

// sortedKeys gives the keys of a listed object in order, so the answer is the same
// from one poll to the next.
func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// configList is what `kubectl get configmaps` and `get secrets` have in common.
// The values are kept as raw JSON and never decoded: for a Secret they are not
// even turned into text.
type configList struct {
	Items []struct {
		Metadata struct {
			Name              string `json:"name"`
			Namespace         string `json:"namespace"`
			CreationTimestamp string `json:"creationTimestamp"`
		} `json:"metadata"`
		Type       string                     `json:"type"`
		Data       map[string]json.RawMessage `json:"data"`
		BinaryData map[string]json.RawMessage `json:"binaryData"`
	} `json:"items"`
}

func (m *Manager) ConfigMaps(cmds *Commands, namespace string) ([]ConfigMap, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}
	var list configList
	if err := m.kubectlJSON(cmds, &list, append([]string{"get", "configmaps"}, nsArgs...)...); err != nil {
		return nil, err
	}
	maps := []ConfigMap{}
	for _, item := range list.Items {
		keys := append(sortedKeys(item.Data), sortedKeys(item.BinaryData)...)
		maps = append(maps, ConfigMap{
			Name: item.Metadata.Name, Namespace: item.Metadata.Namespace,
			Keys: keys, Created: item.Metadata.CreationTimestamp,
		})
	}
	return maps, nil
}

// ConfigMapData returns the values of one ConfigMap. They are settings, not
// secrets, so showing them is the point.
func (m *Manager) ConfigMapData(cmds *Commands, namespace, name string) (map[string]string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return nil, errInvalidName
	}
	var cm struct {
		Data map[string]string `json:"data"`
	}
	if err := m.kubectlJSON(cmds, &cm, "get", "configmap", name, "-n", namespace); err != nil {
		return nil, err
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	return cm.Data, nil
}

// secretListTemplate asks kubectl to emit only metadata and key names so Secret
// values never cross stdout into orchestra-node's memory (OD-21).
const secretListTemplate = `go-template={{range .items}}{{.metadata.namespace}}{{"\t"}}{{.metadata.name}}{{"\t"}}{{.type}}{{"\t"}}{{.metadata.creationTimestamp}}{{"\t"}}{{range $k, $_ := .data}}{{$k}},{{end}}{{"\n"}}{{end}}`

// Secrets lists Secrets with the names of their keys only.
func (m *Manager) Secrets(cmds *Commands, namespace string) ([]Secret, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}
	args := append([]string{"get", "secrets"}, nsArgs...)
	args = append(args, "-o", secretListTemplate)
	text, err := m.kubectl(cmds, args...)
	if err != nil {
		return nil, err
	}
	secrets := []Secret{}
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 4 {
			continue
		}
		keys := []string{}
		if len(parts) >= 5 && parts[4] != "" {
			for _, k := range strings.Split(parts[4], ",") {
				if k != "" {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
		}
		secrets = append(secrets, Secret{
			Namespace: parts[0],
			Name:      parts[1],
			Type:      parts[2],
			Created:   parts[3],
			Keys:      keys,
		})
	}
	return secrets, nil
}

// createFromManifest creates an object from a JSON manifest given on stdin
// (kubectl reads JSON as well as YAML). Secrets go this way and not with
// `kubectl create secret --from-literal=password=...`, because a command line is
// visible to every user of the machine (ps, /proc) while it runs.
//
// The command recorded is the `create ... --from-literal` form a person would
// type, with what is shown decided by the caller: that teaches the usual command,
// and the real one ("kubectl create -f - < manifest") would say nothing.
func (m *Manager) createFromManifest(cmds *Commands, manifest map[string]any, shown string) (string, error) {
	text, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	cmds.add(shown)
	return m.kubectlRun(nil, defaultTimeout, string(text), "create", "-f", "-")
}

const maxShownLiteralBytes = 128

// literalArgs are the --from-literal flags of a create command, in key order.
// hide replaces each value by <value>; otherwise long or multi-line values are
// summarized as <N bytes> so large ConfigMaps keep commands and audit.log lines small.
func literalArgs(data map[string]string, hide bool) []string {
	var args []string
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := data[key]
		switch {
		case hide:
			value = "<value>"
		case len(value) > maxShownLiteralBytes || strings.ContainsAny(value, "\r\n"):
			value = fmt.Sprintf("<%d bytes>", len(value))
		}
		args = append(args, "--from-literal="+key+"="+value)
	}
	return args
}

func (m *Manager) CreateConfigMap(cmds *Commands, namespace, name string, data map[string]string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	if err := ValidConfigData(data); err != nil {
		return "", err
	}
	shown := commandLine("kubectl", append([]string{"create", "configmap", name, "-n", namespace}, literalArgs(data, false)...))
	return m.createFromManifest(cmds, map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]string{"name": name, "namespace": namespace},
		"data":     data,
	}, shown)
}

func (m *Manager) CreateSecret(cmds *Commands, namespace, name string, data map[string]string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	if err := ValidConfigData(data); err != nil {
		return "", err
	}
	// The shown command has <value> for every value, so no secret is ever in an
	// answer (shown "<value>" contains a "<", so commandLine quotes it, as a shell
	// would need).
	shown := commandLine("kubectl", append([]string{"create", "secret", "generic", name, "-n", namespace}, literalArgs(data, true)...))
	return m.createFromManifest(cmds, map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
		"metadata":   map[string]string{"name": name, "namespace": namespace},
		"stringData": data, // stringData: plain text, Kubernetes encodes it to base64 itself
	}, shown)
}

func (m *Manager) DeleteConfigMap(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "delete", "configmap", name, "-n", namespace)
}

func (m *Manager) DeleteSecret(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "delete", "secret", name, "-n", namespace)
}
