package k3s

import (
	"context"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

type containerStatusJSON struct {
	Ready        bool `json:"ready"`
	RestartCount int  `json:"restartCount"`
	State        struct {
		Waiting *struct {
			Reason string `json:"reason"`
		} `json:"waiting"`
	} `json:"state"`
}

// podStatus gives the word `kubectl get pods` shows. The pod's phase alone says
// "Running" for a container that keeps crashing; the reason a container is
// waiting (CrashLoopBackOff, ImagePullBackOff, ...) is what a person needs.
func podStatus(deleting bool, phase, reason string, initStatuses, statuses []containerStatusJSON) string {
	if deleting {
		return "Terminating"
	}
	for _, c := range initStatuses {
		if c.State.Waiting != nil && c.State.Waiting.Reason != "" {
			return "Init:" + c.State.Waiting.Reason
		}
	}
	for _, c := range statuses {
		if c.State.Waiting != nil && c.State.Waiting.Reason != "" {
			return c.State.Waiting.Reason
		}
	}
	if reason != "" { // for example "Evicted"
		return reason
	}
	return phase
}

// podUsage reads `kubectl top pods` for one namespace or all of them, keyed by "namespace/name".
func (m *Manager) podUsage(cmds *Commands, namespace string, nsArgs []string) map[string][2]string {
	args := append([]string{"top", "pods"}, nsArgs...)
	args = append(args, "--no-headers")
	text, err := m.kubectlRun(cmds, 10*time.Second, "", args...)
	if err != nil {
		return map[string][2]string{}
	}
	return parsePodUsage(text, namespace)
}

func parsePodUsage(text, namespace string) map[string][2]string {
	usage := map[string][2]string{}
	allNS := namespace == "" || namespace == "all"
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		// -A prints: NAMESPACE NAME CPU MEMORY; -n <ns> prints: NAME CPU MEMORY.
		if allNS && len(f) >= 4 {
			usage[f[0]+"/"+f[1]] = [2]string{f[2], f[3]}
		} else if !allNS && len(f) >= 3 {
			usage[namespace+"/"+f[0]] = [2]string{f[1], f[2]}
		}
	}
	return usage
}

type podItemJSON struct {
	Metadata struct {
		Name              string `json:"name"`
		Namespace         string `json:"namespace"`
		CreationTimestamp string `json:"creationTimestamp"`
		DeletionTimestamp string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		NodeName   string `json:"nodeName"`
		Containers []struct {
			Name  string `json:"name"`
			Ports []struct {
				HostPort int `json:"hostPort"`
			} `json:"ports"`
		} `json:"containers"`
	} `json:"spec"`
	Status struct {
		Phase                 string                `json:"phase"`
		Reason                string                `json:"reason"`
		PodIP                 string                `json:"podIP"`
		InitContainerStatuses []containerStatusJSON `json:"initContainerStatuses"`
		ContainerStatuses     []containerStatusJSON `json:"containerStatuses"`
	} `json:"status"`
}

func parsePodItem(item podItemJSON, usage map[string][2]string) Pod {
	pod := Pod{
		Name:       item.Metadata.Name,
		Namespace:  item.Metadata.Namespace,
		Node:       item.Spec.NodeName,
		IP:         item.Status.PodIP,
		Created:    item.Metadata.CreationTimestamp,
		Containers: []string{},
		HostPorts:  []int{},
		Status: podStatus(item.Metadata.DeletionTimestamp != "", item.Status.Phase,
			item.Status.Reason, item.Status.InitContainerStatuses, item.Status.ContainerStatuses),
	}
	for _, c := range item.Spec.Containers {
		pod.Containers = append(pod.Containers, c.Name)
		for _, p := range c.Ports {
			if p.HostPort > 0 {
				pod.HostPorts = append(pod.HostPorts, p.HostPort)
			}
		}
	}
	ready := 0
	for _, c := range item.Status.ContainerStatuses {
		if c.Ready {
			ready++
		}
		pod.Restarts += c.RestartCount
	}
	pod.Ready = strconv.Itoa(ready) + "/" + strconv.Itoa(len(item.Spec.Containers))
	if u, ok := usage[pod.Namespace+"/"+pod.Name]; ok {
		pod.CPU, pod.Memory = u[0], u[1]
	}
	return pod
}

func sortPods(pods []Pod) {
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Namespace != pods[j].Namespace {
			return pods[i].Namespace < pods[j].Namespace
		}
		return pods[i].Name < pods[j].Name
	})
}

// Pods lists the pods of one namespace, or of all of them.
func (m *Manager) Pods(cmds *Commands, namespace string) ([]Pod, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}
	var list struct {
		Items []podItemJSON `json:"items"`
	}
	if err := m.kubectlJSON(cmds, &list, append([]string{"get", "pods"}, nsArgs...)...); err != nil {
		return nil, err
	}

	usage := m.podUsage(cmds, namespace, nsArgs)
	pods := make([]Pod, 0, len(list.Items))
	for _, item := range list.Items {
		pods = append(pods, parsePodItem(item, usage))
	}
	sortPods(pods)
	return pods, nil
}

func (m *Manager) DescribePod(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "describe", "pod", name, "-n", namespace)
}

func podLogArgs(namespace, name, container string, tail int, follow, previous bool) ([]string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return nil, errInvalidName
	}
	if tail < 1 || tail > 5000 {
		return nil, errors.New("tail must be between 1 and 5000 lines")
	}
	args := []string{"logs", name, "-n", namespace, "--tail=" + strconv.Itoa(tail)}
	if container != "" {
		if !ValidName(container) {
			return nil, errInvalidName
		}
		args = append(args, "-c", container)
	}
	if previous {
		args = append(args, "--previous")
	} else if follow {
		args = append(args, "-f")
	}
	return args, nil
}

// PodLogs returns the last lines of a pod's log. previous asks for the log of
// the container that ran before the last restart, which is where the reason for
// a crash is.
func (m *Manager) PodLogs(cmds *Commands, namespace, name, container string, tail int, previous bool) (string, error) {
	args, err := podLogArgs(namespace, name, container, tail, false, previous)
	if err != nil {
		return "", err
	}
	return m.kubectl(cmds, args...)
}

// StreamPodLogs streams container logs (`kubectl logs -f` when follow && !previous)
// to w until ctx finishes or the stream ends.
func (m *Manager) StreamPodLogs(ctx context.Context, namespace, name, container string, tail int, follow, previous bool, w io.Writer) error {
	args, err := podLogArgs(namespace, name, container, tail, follow, previous)
	if err != nil {
		return err
	}
	return m.kubectlStreamCtx(ctx, w, args...)
}

// DeletePod removes one pod. If a Deployment owns it, a new one is started,
// which is the usual way to "restart" a single pod.
func (m *Manager) DeletePod(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	return m.kubectl(cmds, "delete", "pod", name, "-n", namespace, "--wait=false")
}

// SplitExec turns the command typed in the browser into arguments, honoring
// 'single' and "double" quotes without running a shell on this machine. Someone
// who needs pipes or shell syntax types `sh -c "echo a b"` and runs the pod's
// own shell inside the container.
func SplitExec(command string) ([]string, error) {
	if len(command) > 4096 {
		return nil, errors.New("the command is too long (4 KB at most)")
	}
	args, err := splitArgs(command)
	if err != nil {
		return nil, err
	}
	switch {
	case len(args) == 0 || args[0] == "":
		return nil, errors.New("type a command")
	case len(args) > 16:
		return nil, errors.New("at most 16 words")
	case strings.HasPrefix(args[0], "-"):
		return nil, errors.New("the command cannot start with '-'")
	}
	return args, nil
}

func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	var quote byte

	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			if quote == '"' && c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
				c = s[i]
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			inArg = true
		case ' ', '\t', '\n', '\r':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteByte(c)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote in command")
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

// maxExecOutput keeps a command that prints forever from filling the page.
const maxExecOutput = 256 << 10

// Exec runs one command in a container of a pod, like `kubectl exec ... -- cmd`,
// and returns what it printed. It is how you check from inside the cluster that
// DNS works and that a Service answers (roadmap day 26).
func (m *Manager) Exec(cmds *Commands, namespace, name, container, command string) (ExecResult, error) {
	if !ValidName(namespace) || !ValidName(name) || (container != "" && !ValidName(container)) {
		return ExecResult{}, errInvalidName
	}
	argv, err := SplitExec(command)
	if err != nil {
		return ExecResult{}, err
	}
	args := []string{"exec", name, "-n", namespace}
	if container != "" {
		args = append(args, "-c", container)
	}
	args = append(append(args, "--"), argv...)

	output, code, err := m.kubectlCombined(cmds, defaultTimeout, args...)
	if err != nil {
		return ExecResult{}, err
	}
	if len(output) > maxExecOutput {
		output = output[:maxExecOutput] + "\n(cut off: more than 256 KB)"
	}
	return ExecResult{Output: output, ExitCode: code}, nil
}
