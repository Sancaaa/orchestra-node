package k3s

import (
	"strings"
	"testing"
)

func TestCheckManifestPass(t *testing.T) {
	manifest := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: app-1
  namespace: default
spec:
  replicas: 2
  template:
    spec:
      containers:
      - name: app-1
        image: nginx:1.27-alpine
        resources:
          requests:
            cpu: "100m"
            memory: "128Mi"
          limits:
            cpu: "500m"
            memory: "256Mi"
---
apiVersion: v1
kind: Service
metadata:
  name: app-1-svc
spec:
  type: NodePort
  ports:
  - port: 80
`
	res := CheckManifest(manifest)
	if res.Status != GuardrailPass || len(res.Items) != 0 {
		t.Fatalf("got %+v, want pass with 0 items", res)
	}
}

func TestCheckManifestWarnings(t *testing.T) {
	manifest := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: risky
spec:
  template:
    spec:
      hostNetwork: true
      hostPID: true
      volumes:
      - name: host-root
        hostPath:
          path: /
      containers:
      - name: web
        image: nginx:latest
        securityContext:
          privileged: true
          runAsUser: 0
`
	res := CheckManifest(manifest)
	if res.Status != GuardrailWarning {
		t.Fatalf("status = %q, want %q (%+v)", res.Status, GuardrailWarning, res)
	}
	joined := strings.Join(res.Items, "\n")
	for _, want := range []string{
		"hostNetwork is enabled",
		"hostPID is enabled",
		`volume "host-root" mounts a hostPath`,
		"privileged mode is enabled",
		"runs as UID 0",
		"uses :latest",
		"missing resources",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing expected warning %q in:\n%s", want, joined)
		}
	}
}

func TestCheckManifestCronJobAndFlowYAMLAndCommentsIgnored(t *testing.T) {
	manifest := `# privileged: true in a comment must be ignored
apiVersion: batch/v1
kind: CronJob
metadata:
  name: nightly
spec:
  schedule: "0 2 * * *"
  jobTemplate:
    spec:
      template:
        spec:
          securityContext: { runAsUser: 0 }
          containers:
          - name: runner
            image: localhost:5000/tools/backup
            resources: { requests: { cpu: "50m", memory: "64Mi" }, limits: { cpu: "200m", memory: "128Mi" } }
`
	res := CheckManifest(manifest)
	if res.Status != GuardrailWarning {
		t.Fatalf("status = %q, want warning (%+v)", res.Status, res)
	}
	joined := strings.Join(res.Items, "\n")
	if strings.Contains(joined, "privileged") {
		t.Errorf("comment triggered privileged warning: %s", joined)
	}
	if !strings.Contains(joined, "runAsUser: 0") || !strings.Contains(joined, "has no pinned tag") {
		t.Errorf("missing CronJob findings in:\n%s", joined)
	}
}

func TestCheckManifestImageDigestsPass(t *testing.T) {
	manifest := `apiVersion: v1
kind: Pod
metadata:
  name: pinned
spec:
  containers:
  - name: app
    image: ghcr.io/org/app@sha256:abcdef0123456789
    resources:
      requests:
        cpu: 50m
        memory: 64Mi
      limits:
        cpu: 100m
        memory: 128Mi
`
	res := CheckManifest(manifest)
	if res.Status != GuardrailPass {
		t.Fatalf("got %+v, want pass for @sha256 pinned image", res)
	}
}

func TestCheckManifestBlocked(t *testing.T) {
	cases := []struct {
		name     string
		manifest string
	}{
		{"empty", "   \n  "},
		{"missing kind", "apiVersion: v1\nmetadata:\n  name: x\n"},
		{"tabs", "kind: Pod\n\tmetadata:\n\t  name: x\n"},
		{"bad json", "{not-json"},
	}
	for _, tc := range cases {
		res := CheckManifest(tc.manifest)
		if res.Status != GuardrailBlocked || len(res.Items) == 0 {
			t.Errorf("%s: got %+v, want blocked", tc.name, res)
		}
	}
}
