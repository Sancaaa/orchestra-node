package k3s

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Only these kinds can be inspected or deleted through the workloads API. The
// kind comes from the URL, so it is checked against this list instead of being
// handed to kubectl as it is.
var workloadKinds = map[string]bool{
	"deployment":  true,
	"statefulset": true,
	"daemonset":   true,
	"job":         true,
	"cronjob":     true,
}

type containerRefJSON struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

type workloadItemJSON struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name              string `json:"name"`
		Namespace         string `json:"namespace"`
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
	Spec struct {
		Replicas    *int   `json:"replicas"`
		Completions *int   `json:"completions"`
		Schedule    string `json:"schedule"`
		Suspend     *bool  `json:"suspend"`
		Template    struct {
			Spec struct {
				Containers []containerRefJSON `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
		JobTemplate struct {
			Spec struct {
				Template struct {
					Spec struct {
						Containers []containerRefJSON `json:"containers"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		} `json:"jobTemplate"`
	} `json:"spec"`
	Status struct {
		ReadyReplicas          int    `json:"readyReplicas"`
		DesiredNumberScheduled int    `json:"desiredNumberScheduled"`
		NumberReady            int    `json:"numberReady"`
		Succeeded              int    `json:"succeeded"`
		Failed                 int    `json:"failed"`
		Active                 any    `json:"active"` // int for Job, []object for CronJob
		LastScheduleTime       string `json:"lastScheduleTime"`
		Conditions             []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

func parseWorkloadItem(item workloadItemJSON) Workload {
	w := Workload{
		Kind:       lowerKind(item.Kind),
		Name:       item.Metadata.Name,
		Namespace:  item.Metadata.Namespace,
		Created:    item.Metadata.CreationTimestamp,
		Scalable:   item.Kind == "Deployment" || item.Kind == "StatefulSet",
		Images:     []string{},
		Containers: []string{},
	}
	containers := item.Spec.Template.Spec.Containers
	switch item.Kind {
	case "DaemonSet":
		w.Desired, w.Ready = item.Status.DesiredNumberScheduled, item.Status.NumberReady
	case "Job":
		w.Desired = 1
		if item.Spec.Completions != nil {
			w.Desired = *item.Spec.Completions
		}
		w.Ready = item.Status.Succeeded
		if n, ok := item.Status.Active.(float64); ok {
			w.Active = int(n)
		}
		w.Failed = item.Status.Failed
		w.JobStatus = jobStatus(item, w.Desired)
	case "CronJob":
		w.Schedule = item.Spec.Schedule
		w.Suspend = item.Spec.Suspend != nil && *item.Spec.Suspend
		w.LastSchedule = item.Status.LastScheduleTime
		if list, ok := item.Status.Active.([]any); ok {
			w.Active = len(list)
		}
		w.Ready = w.Active
		if !w.Suspend {
			w.Desired = 1
		}
		containers = item.Spec.JobTemplate.Spec.Template.Spec.Containers
	default:
		w.Desired, w.Ready = 1, item.Status.ReadyReplicas
		if item.Spec.Replicas != nil {
			w.Desired = *item.Spec.Replicas
		}
	}
	for _, c := range containers {
		w.Images = append(w.Images, c.Image)
		w.Containers = append(w.Containers, c.Name)
	}
	return w
}

func jobStatus(item workloadItemJSON, desired int) string {
	for _, c := range item.Status.Conditions {
		if c.Status != "True" {
			continue
		}
		if c.Type == "Complete" {
			return "Complete"
		}
		if c.Type == "Failed" {
			return "Failed"
		}
	}
	if n, ok := item.Status.Active.(float64); ok && n > 0 {
		return "Running"
	}
	if desired > 0 && item.Status.Succeeded >= desired {
		return "Complete"
	}
	if item.Status.Failed > 0 {
		return "Failed"
	}
	return "Pending"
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

// Workloads lists Deployments, StatefulSets, DaemonSets, Jobs and CronJobs with one kubectl call.
func (m *Manager) Workloads(cmds *Commands, namespace string) ([]Workload, error) {
	nsArgs, err := namespaceArgs(namespace)
	if err != nil {
		return nil, err
	}

	var list struct {
		Items []workloadItemJSON `json:"items"`
	}
	args := append([]string{"get", "deployments,statefulsets,daemonsets,jobs,cronjobs"}, nsArgs...)
	if err := m.kubectlJSON(cmds, &list, args...); err != nil {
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
	case "Job":
		return "job"
	case "CronJob":
		return "cronjob"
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
	return m.kubectl(cmds, "describe", ref, "-n", namespace)
}

func (m *Manager) ScaleWorkload(cmds *Commands, namespace, kind, name string, replicas int) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	if kind != "deployment" && kind != "statefulset" {
		return "", fmt.Errorf("a %s cannot be scaled", kind)
	}
	if replicas < 0 || replicas > 100 {
		return "", errors.New("replicas must be between 0 and 100")
	}
	return m.kubectl(cmds, "scale", ref, "-n", namespace, "--replicas="+strconv.Itoa(replicas))
}

// RestartWorkload replaces the pods one by one (a rolling restart), so the
// service keeps answering while it happens.
func (m *Manager) RestartWorkload(cmds *Commands, namespace, kind, name string) (string, error) {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return "", err
	}
	if kind == "job" || kind == "cronjob" {
		return "", fmt.Errorf("a %s does not support rollout restart", kind)
	}
	return m.kubectl(cmds, "rollout", "restart", ref, "-n", namespace)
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
	output, err := m.kubectl(cmds, "delete", ref, "-n", namespace, "--wait=false")
	if err != nil {
		return output, err
	}
	if kind == "deployment" {
		for _, extra := range deployerExtras(name) {
			// Errors are ignored on purpose: "not found" is the normal case, and
			// the Deployment itself is already gone.
			if text, err := m.kubectl(cmds, "delete", extra, "-n", namespace, "--ignore-not-found", "--wait=false"); err == nil && text != "" {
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
	return m.kubectlRun(cmds, defaultTimeout, manifest, args...)
}

// Diff runs `kubectl diff -f -`. kubectl diff exits 0 when unchanged, 1 when
// differences exist (not an error), and >1 on failure.
func (m *Manager) Diff(cmds *Commands, manifest string) (output string, changed bool, err error) {
	if len(manifest) == 0 {
		return "", false, errors.New("the manifest is empty")
	}
	stdout, stderr, code, err := m.kubectlRunCode(cmds, defaultTimeout, manifest, "diff", "-f", "-")
	if err != nil {
		return "", false, err
	}
	switch code {
	case 0:
		return "", false, nil
	case 1:
		diffOut := strings.TrimSpace(stdout)
		if diffOut == "" && strings.TrimSpace(stderr) != "" {
			return "", false, errors.New(cleanError(stderr))
		}
		return diffOut, true, nil
	default:
		msg := cleanError(stderr)
		if msg == "" {
			msg = strings.TrimSpace(stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit status %d", code)
		}
		return "", false, errors.New(msg)
	}
}

// TriggerCronJob creates an immediate one-off Job from a CronJob.
func (m *Manager) TriggerCronJob(cmds *Commands, namespace, name string) (string, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return "", errInvalidName
	}
	prefix := name
	if len(prefix) > 48 {
		prefix = strings.TrimRight(prefix[:48], "-.")
	}
	if prefix == "" {
		prefix = "cron"
	}
	jobName := fmt.Sprintf("%s-manual-%05d", prefix, time.Now().Unix()%100000)
	return m.kubectl(cmds, "create", "job", jobName, "--from=cronjob/"+name, "-n", namespace)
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
	if kind == "job" || kind == "cronjob" {
		return "", fmt.Errorf("a %s has no rollout history", kind)
	}
	return m.kubectl(cmds, "rollout", "history", ref, "-n", namespace)
}

// rolloutStatus waits until the new pods are ready, or two minutes have passed.
// Without it the task would say "done" while the rollout is still going, or is
// stuck on an image that cannot be pulled.
func (m *Manager) rolloutStatus(w io.Writer, namespace, ref string) error {
	return m.kubectlStream(w, "rollout", "status", ref, "-n", namespace, "--timeout=120s")
}

// UndoWorkload goes back to the previous revision and follows the rollout.
func (m *Manager) UndoWorkload(namespace, kind, name string, w io.Writer) error {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return err
	}
	if kind == "job" || kind == "cronjob" {
		return fmt.Errorf("a %s does not support rollout undo", kind)
	}
	if err := m.kubectlStream(w, "rollout", "undo", ref, "-n", namespace); err != nil {
		return err
	}
	return m.rolloutStatus(w, namespace, ref)
}

// SetImage changes the image of one container, which starts a rolling update,
// and follows it. This is how a new version is shipped by hand.
func (m *Manager) SetImage(namespace, kind, name, container, image string, w io.Writer) error {
	ref, err := workloadRef(namespace, kind, name)
	if err != nil {
		return err
	}
	if kind == "job" || kind == "cronjob" {
		return fmt.Errorf("a %s does not support rollout image updates", kind)
	}
	if !ValidName(container) {
		return errInvalidName
	}
	if !ValidImage(image) {
		return errors.New("the image must look like nginx:1.27 or ghcr.io/team/app:9c1e2d4")
	}
	if err := m.kubectlStream(w, "set", "image", ref, container+"="+image, "-n", namespace); err != nil {
		return err
	}
	return m.rolloutStatus(w, namespace, ref)
}
