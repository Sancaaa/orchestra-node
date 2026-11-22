package k3s

import (
	"errors"
	"io"
	"regexp"
	"sort"
	"strconv"
)

// Only these kinds can be scaled, restarted or deleted through the API. The kind
// comes from the URL, so it is checked against this list instead of being handed
// to kubectl as it is.
var workloadKinds = map[string]bool{"deployment": true, "statefulset": true, "daemonset": true}

type workloadItemJSON struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name              string `json:"name"`
		Namespace         string `json:"namespace"`
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int `json:"replicas"`
		Template struct {
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ReadyReplicas          int `json:"readyReplicas"`
		DesiredNumberScheduled int `json:"desiredNumberScheduled"`
		NumberReady            int `json:"numberReady"`
	} `json:"status"`
}

func parseWorkloadItem(item workloadItemJSON) Workload {
	w := Workload{
		Kind:       lowerKind(item.Kind),
		Name:       item.Metadata.Name,
		Namespace:  item.Metadata.Namespace,
		Created:    item.Metadata.CreationTimestamp,
		Scalable:   item.Kind != "DaemonSet",
		Images:     []string{},
		Containers: []string{},
	}
	if item.Kind == "DaemonSet" {
		w.Desired, w.Ready = item.Status.DesiredNumberScheduled, item.Status.NumberReady
	} else {
		w.Desired, w.Ready = 1, item.Status.ReadyReplicas
		if item.Spec.Replicas != nil {
			w.Desired = *item.Spec.Replicas
		}
	}
	for _, c := range item.Spec.Template.Spec.Containers {
		w.Images = append(w.Images, c.Image)
		w.Containers = append(w.Containers, c.Name)
	}
	return w
}

func sortWorkloads(workloads []Workload) {
	sort.Slice(workloads, func(i, j int) bool {
		a, b := workloads[i], workloads[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Kind < b.Kind
	})
}

// Workloads lists Deployments, StatefulSets and DaemonSets with one kubectl call.
func (m *Manager) Workloads(cmds *Commands, namespace string) ([]Workload, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}

	var list struct {
		Items []workloadItemJSON `json:"items"`
	}
	args := append([]string{"get", "deployments,statefulsets,daemonsets"}, nsArgs...)
	if err := kubectlJSON(cmds, &list, args...); err != nil {
		return nil, err
	}

	workloads := make([]Workload, 0, len(list.Items))
	for _, item := range list.Items {
		workloads = append(workloads, parseWorkloadItem(item))
	}
	sortWorkloads(workloads)
	return workloads, nil
}

func lowerKind(kind string) string {
	switch kind {
	case "Deployment":
		return "deployment"
	case "StatefulSet":
		return "statefulset"
	case "DaemonSet":
		return "daemonset"
	}
	return ""
}

// workloadRef checks the three parts of the URL and joins kind and name the way
// kubectl wants them: "deployment/web".
func workloadRef(namespace, kind, name string) (string, error) {
	if !workloadKinds[kind] || !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	return kind + "/" + name, nil
}

func (m *Manager) DescribeWorkload(cmds *Commands, namespace, kind, name string) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	return kubectl(cmds, "describe", ref, "-n", namespace)
}

func (m *Manager) ScaleWorkload(cmds *Commands, namespace, kind, name string, replicas int) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	if kind == "daemonset" {
		return "", errors.New("a DaemonSet runs one pod per node and cannot be scaled")
	}
	if replicas < 0 || replicas > 100 {
		return "", errors.New("replicas must be between 0 and 100")
	}
	return kubectl(cmds, "scale", ref, "-n", namespace, "--replicas="+strconv.Itoa(replicas))
}

// RestartWorkload replaces the pods one by one (a rolling restart), so the
// service keeps answering while it happens.
func (m *Manager) RestartWorkload(cmds *Commands, namespace, kind, name string) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	return kubectl(cmds, "rollout", "restart", ref, "-n", namespace)
}

// deployerExtras are the objects the Deploy page creates next to a Deployment,
// named after it. Deleting the Deployment would leave them behind, pointing at
// nothing, so they go too. Each is tried on its own and a missing one is fine.
func deployerExtras(name string) []string {
	return []string{
		"service/" + name + "-svc",
		"ingress.networking.k8s.io/" + name + "-ingress",
		"middlewares.traefik.io/" + name + "-retry",
		"serverstransports.traefik.io/" + name + "-transport",
	}
}

func (m *Manager) DeleteWorkload(cmds *Commands, namespace, kind, name string) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	output, err := kubectl(cmds, "delete", ref, "-n", namespace, "--wait=false")
	if err != nil {
		return output, err
	}
	if kind == "deployment" {
		for _, extra := range deployerExtras(name) {
			// Errors are ignored on purpose: "not found" is the normal case, and
			// the Deployment itself is already gone.
			if text, err := kubectl(cmds, "delete", extra, "-n", namespace, "--ignore-not-found", "--wait=false"); err == nil && text != "" {
				output += "\n" + text
			}
		}
	}
	return output, nil
}

// Apply is `kubectl apply -f -`. With dryRun the API server checks the manifest
// and says what it would do, without changing anything.
func (m *Manager) Apply(cmds *Commands, manifest string, dryRun bool) (string, error) {
	if len(manifest) == 0 {
		return "", errors.New("the manifest is empty")
	}
	args := []string{"apply", "-f", "-"}
	if dryRun {
		args = append(args, "--dry-run=server")
	}
	return kubectlRun(cmds, defaultTimeout, manifest, args...)
}

// CheckWorkload says whether namespace, kind and name are acceptable, so a
// handler can answer 400 before it starts a streamed task.
func CheckWorkload(namespace, kind, name string) error {
	_, err := workloadRef(namespace, kind, name)
	return err
}

// imageRef is the shape of an image reference: registry, path, tag or digest,
// such as ghcr.io/team/app:9c1e2d4 or nginx@sha256:... It starts with a letter or
// digit, so it can never be read as a flag.
var imageRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)

// ValidImage reports whether s looks like an image reference.
func ValidImage(s string) bool {
	return imageRef.MatchString(s)
}

// WorkloadHistory lists the revisions Kubernetes keeps of a workload: what
// `rollout undo` can go back to.
func (m *Manager) WorkloadHistory(cmds *Commands, namespace, kind, name string) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	return kubectl(cmds, "rollout", "history", ref, "-n", namespace)
}

// rolloutStatus waits until the new pods are ready, or two minutes have passed.
// Without it the task would say "done" while the rollout is still going, or is
// stuck on an image that cannot be pulled.
func rolloutStatus(w io.Writer, namespace, ref string) error {
	return kubectlStream(w, "rollout", "status", ref, "-n", namespace, "--timeout=120s")
}

// UndoWorkload goes back to the previous revision and follows the rollout.
func (m *Manager) UndoWorkload(namespace, kind, name string, w io.Writer) error {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return err
	}
	if err := kubectlStream(w, "rollout", "undo", ref, "-n", namespace); err != nil {
		return err
	}
	return rolloutStatus(w, namespace, ref)
}

// SetImage changes the image of one container, which starts a rolling update,
// and follows it. This is how a new version is shipped by hand.
func (m *Manager) SetImage(namespace, kind, name, container, image string, w io.Writer) error {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return err
	}
	if !ValidName(container) {
		return errInvalidName
	}
	if !ValidImage(image) {
		return errors.New("the image must look like nginx:1.27 or ghcr.io/team/app:9c1e2d4")
	}
	if err := kubectlStream(w, "set", "image", ref, container+"="+image, "-n", namespace); err != nil {
		return err
	}
	return rolloutStatus(w, namespace, ref)
}
