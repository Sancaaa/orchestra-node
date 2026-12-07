package k3s

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"orchestra-node/internal/k3s/kubetest"
)

const sampleKubeconfig = `apiVersion: v1
kind: Config
current-context: prod-eu
clusters:
  - name: prod-cluster
    cluster:
      server: https://198.51.100.10:6443
  - name: staging-cluster
    cluster:
      server: https://198.51.100.20:6443
contexts:
  - name: prod-eu
    context:
      cluster: prod-cluster
      user: admin
  - name: staging
    context:
      cluster: staging-cluster
      user: admin
users:
  - name: admin
    user:
      token: super-secret-token-value
`

func TestContextsLifecycleAndRemoteSafety(t *testing.T) {
	stub := kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"--kubeconfig"}, Stdout: `{"items":[]}`},
	})

	dataDir := t.TempDir()
	m := NewManager(dataDir)

	if _, err := m.AddContext("bad-exec", `apiVersion: v1
kind: Config
clusters:
  - name: c1
    cluster:
      server: https://198.51.100.10:6443
contexts:
  - name: ctx1
    context:
      cluster: c1
      user: u1
users:
  - name: u1
    user:
      exec:
        command: /bin/sh
`, ""); err == nil || !strings.Contains(err.Error(), "exec") {
		t.Fatalf("expected user.exec rejection, got: %v", err)
	}

	if _, err := m.AddContext("bad-ctx", sampleKubeconfig, "--flag"); err == nil {
		t.Fatal("expected flag-like context name rejection")
	}

	added, err := m.AddContext("Production EU", sampleKubeconfig, "")
	if err != nil {
		t.Fatalf("AddContext: %v", err)
	}
	if added.Context != "prod-eu" || added.Server != "https://198.51.100.10:6443" {
		t.Fatalf("unexpected context metadata: %+v", added)
	}

	kcPath := filepath.Join(dataDir, "contexts", added.ID+".kubeconfig")
	info, err := os.Stat(kcPath)
	if err != nil {
		t.Fatalf("stat kubeconfig: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("kubeconfig permissions: got %o, want 0600", info.Mode().Perm())
	}

	if err := m.SelectContext(added.ID); err != nil {
		t.Fatalf("SelectContext: %v", err)
	}
	if !m.IsRemote() {
		t.Fatal("expected IsRemote() to be true")
	}

	// Reloading Manager persists active remote selection.
	reloaded := NewManager(dataDir)
	status := reloaded.Status()
	if !status.Remote || status.ActiveContext != "Production EU" || status.ActiveServer != "https://198.51.100.10:6443" {
		t.Fatalf("unexpected remote Status: %+v", status)
	}

	// Local-only operations refuse in remote mode.
	if _, err := reloaded.Token(); err == nil || !strings.Contains(err.Error(), "local") {
		t.Fatalf("expected remote Token() guard, got: %v", err)
	}
	var svcCmds Commands
	if _, err := reloaded.ControlService(&svcCmds, "restart"); err == nil || !strings.Contains(err.Error(), "local") {
		t.Fatalf("expected remote ControlService() guard, got: %v", err)
	}
	var snapCmds Commands
	snaps, err := reloaded.EtcdSnapshots(&snapCmds)
	if err != nil || snaps.Supported || !strings.Contains(snaps.Reason, "local") {
		t.Fatalf("expected remote EtcdSnapshots degradation, got %+v err=%v", snaps, err)
	}

	// kubectl receives --kubeconfig <path> --context prod-eu, while Commands strips --kubeconfig <path>.
	var cmds Commands
	if _, err := reloaded.kubectl(&cmds, "get", "nodes"); err != nil {
		t.Fatalf("remote kubectl: %v", err)
	}
	if len(cmds) != 1 || strings.Contains(cmds[0], kcPath) || !strings.Contains(cmds[0], "--context prod-eu") {
		t.Fatalf("expected stripped --kubeconfig and preserved --context in Commands, got: %v", cmds)
	}
	calls := stub.Calls(t)
	if len(calls) != 1 || len(calls[0].Args) < 4 || calls[0].Args[0] != "--kubeconfig" || calls[0].Args[1] != kcPath || calls[0].Args[2] != "--context" || calls[0].Args[3] != "prod-eu" {
		t.Fatalf("unexpected stub kubectl args: %+v", calls)
	}

	// Deleting active context falls back cleanly to Local.
	if err := reloaded.DeleteContext(added.ID); err != nil {
		t.Fatalf("DeleteContext: %v", err)
	}
	if reloaded.IsRemote() {
		t.Fatal("expected IsRemote() == false after deleting active context")
	}
	if _, err := os.Stat(kcPath); !os.IsNotExist(err) {
		t.Fatalf("expected kubeconfig file removed, err=%v", err)
	}
}

func TestEtcdSnapshotsSupportedAndSQLiteNotice(t *testing.T) {
	t.Run("sqlite unsupported notice", func(t *testing.T) {
		kubetest.InstallTools(t, []string{"k3s"}, []kubetest.Rule{
			{Match: []string{"etcd-snapshot", "ls"}, Stderr: "this server was not started with --cluster-init (sqlite)\n", ExitCode: 1},
		})
		m := NewManager(t.TempDir())
		var cmds Commands
		res, err := m.EtcdSnapshots(&cmds)
		if err != nil {
			t.Fatalf("EtcdSnapshots: %v", err)
		}
		if res.Supported || len(res.Snapshots) != 0 || !strings.Contains(strings.ToLower(res.Reason), "sqlite") {
			t.Fatalf("unexpected SQLite response: %+v", res)
		}
	})

	t.Run("k3s unauthorized without embedded etcd degrades cleanly", func(t *testing.T) {
		kubetest.InstallTools(t, []string{"k3s"}, []kubetest.Rule{
			{
				Match: []string{"etcd-snapshot", "ls"},
				Stderr: `time="2026-12-07T18:24:02+08:00" level=warning msg="Unknown flag --write-kubeconfig-mode found in config.yaml, skipping\n"` + "\n" +
					`time="2026-12-07T18:24:02+08:00" level=fatal msg="see server log for details: Unauthorized"` + "\n",
				ExitCode: 1,
			},
		})
		m := NewManager(t.TempDir())
		var cmds Commands
		res, err := m.EtcdSnapshots(&cmds)
		if err != nil {
			t.Fatalf("EtcdSnapshots: %v", err)
		}
		if res.Supported || len(res.Snapshots) != 0 || !strings.Contains(strings.ToLower(res.Reason), "cluster-init") {
			t.Fatalf("unexpected unauthorized SQLite response: %+v", res)
		}
	})

	t.Run("embedded etcd list create delete", func(t *testing.T) {
		stub := kubetest.InstallTools(t, []string{"k3s"}, []kubetest.Rule{
			{Match: []string{"etcd-snapshot", "ls", "-o", "json"}, Stdout: `[
				{"name":"etcd-snap-1","location":"file:///var/lib/rancher/k3s/server/db/snapshots/etcd-snap-1","size":4096,"createdTime":"2026-12-06T10:00:00Z","nodeName":"node-1"}
			]`},
			{Match: []string{"etcd-snapshot", "save"}, Stdout: "Snapshot manual-1 saved.\n"},
			{Match: []string{"etcd-snapshot", "delete", "etcd-snap-1"}, Stdout: "Snapshot etcd-snap-1 deleted.\n"},
		})
		m := NewManager(t.TempDir())
		var cmds Commands
		res, err := m.EtcdSnapshots(&cmds)
		if err != nil {
			t.Fatalf("EtcdSnapshots: %v", err)
		}
		if !res.Supported || len(res.Snapshots) != 1 || res.Snapshots[0].Name != "etcd-snap-1" || res.Snapshots[0].Size != 4096 {
			t.Fatalf("unexpected EtcdSnapshots: %+v", res)
		}
		out, err := m.CreateEtcdSnapshot(&cmds, "manual-1")
		if err != nil || !strings.Contains(out, "saved") {
			t.Fatalf("CreateEtcdSnapshot: out=%q err=%v", out, err)
		}
		out, err = m.DeleteEtcdSnapshot(&cmds, "etcd-snap-1")
		if err != nil || !strings.Contains(out, "deleted") {
			t.Fatalf("DeleteEtcdSnapshot: out=%q err=%v", out, err)
		}
		if _, err := m.DeleteEtcdSnapshot(&cmds, "../bad"); err == nil {
			t.Fatal("expected path traversal rejection")
		}
		calls := stub.Calls(t)
		if len(calls) != 3 {
			t.Fatalf("expected 3 k3s calls, got %d", len(calls))
		}
	})
}

func TestHelmGracefulAndOperations(t *testing.T) {
	t.Run("missing helm degrades cleanly", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		m := NewManager(t.TempDir())
		var cmds Commands
		res, err := m.HelmReleases(&cmds, "")
		if err != nil {
			t.Fatalf("HelmReleases: %v", err)
		}
		if res.Installed || len(res.Releases) != 0 || res.Message == "" {
			t.Fatalf("unexpected missing helm response: %+v", res)
		}
	})

	t.Run("helm list history values manifest rollback upgrade with remote context", func(t *testing.T) {
		stub := kubetest.InstallTools(t, []string{"helm"}, []kubetest.Rule{
			{Match: []string{"--kubeconfig"}, Stdout: `[]`},
			{Match: []string{"list", "-o", "json", "-A"}, Stdout: `[{"name":"traefik","namespace":"kube-system","revision":"3","updated":"2026-12-06","status":"deployed","chart":"traefik-25.0.0","app_version":"2.11.0"}]`},
			{Match: []string{"history", "traefik", "-n", "kube-system"}, Stdout: `[{"revision":3,"updated":"2026-12-06","status":"deployed","chart":"traefik-25.0.0","app_version":"2.11.0","description":"Upgrade complete"}]`},
			{Match: []string{"get", "values", "traefik"}, Stdout: "ports:\n  web:\n    port: 8000\n"},
			{Match: []string{"get", "manifest", "traefik"}, Stdout: "---\napiVersion: v1\nkind: Service\n"},
			{Match: []string{"rollback", "traefik", "2", "-n", "kube-system"}, Stdout: "Rollback was a success!\n"},
			{Match: []string{"upgrade", "traefik", "traefik/traefik", "-n", "kube-system"}, Stdout: "Release \"traefik\" has been upgraded.\n"},
		})

		m := NewManager(t.TempDir())
		var cmds Commands
		list, err := m.HelmReleases(&cmds, "")
		if err != nil {
			t.Fatalf("HelmReleases: %v", err)
		}
		if !list.Installed || len(list.Releases) != 1 || list.Releases[0].Revision != "3" {
			t.Fatalf("unexpected releases: %+v", list)
		}
		hist, err := m.HelmHistory(&cmds, "kube-system", "traefik")
		if err != nil || len(hist) != 1 || hist[0].Revision != 3 {
			t.Fatalf("unexpected history: %+v err=%v", hist, err)
		}
		vals, err := m.HelmValues(&cmds, "kube-system", "traefik", true)
		if err != nil || !strings.Contains(vals, "8000") {
			t.Fatalf("unexpected values: %q err=%v", vals, err)
		}
		man, err := m.HelmManifest(&cmds, "kube-system", "traefik")
		if err != nil || !strings.Contains(man, "Service") {
			t.Fatalf("unexpected manifest: %q err=%v", man, err)
		}
		rb, err := m.HelmRollback(&cmds, "kube-system", "traefik", 2)
		if err != nil || !strings.Contains(rb, "success") {
			t.Fatalf("unexpected rollback: %q err=%v", rb, err)
		}
		upg, err := m.HelmUpgrade(&cmds, HelmUpgradeRequest{
			Namespace:   "kube-system",
			Name:        "traefik",
			Chart:       "traefik/traefik",
			Version:     "25.1.0",
			ValuesYAML:  "replicas: 2\n",
			ReuseValues: true,
		})
		if err != nil || !strings.Contains(upg, "upgraded") {
			t.Fatalf("unexpected upgrade: %q err=%v", upg, err)
		}

		// Bad values YAML or invalid chart rejected cleanly.
		if _, err := m.HelmUpgrade(&cmds, HelmUpgradeRequest{Namespace: "default", Name: "app", Chart: "../bad"}); err == nil {
			t.Fatal("expected invalid chart rejection")
		}
		if _, err := m.HelmUpgrade(&cmds, HelmUpgradeRequest{Namespace: "default", Name: "app", Chart: "repo/app", ValuesYAML: "bad: [unclosed"}); err == nil {
			t.Fatal("expected invalid YAML rejection")
		}

		// Remote context propagates --kubeconfig + --kube-context while stripping --kubeconfig from Commands.
		ctxEntry, err := m.AddContext("Ext", sampleKubeconfig, "")
		if err != nil {
			t.Fatalf("AddContext: %v", err)
		}
		if err := m.SelectContext(ctxEntry.ID); err != nil {
			t.Fatalf("SelectContext: %v", err)
		}
		var remoteCmds Commands
		if _, err := m.HelmReleases(&remoteCmds, ""); err != nil {
			t.Fatalf("remote HelmReleases: %v", err)
		}
		if len(remoteCmds) != 1 || strings.Contains(remoteCmds[0], ".kubeconfig") || !strings.Contains(remoteCmds[0], "--kube-context prod-eu") {
			t.Fatalf("unexpected remote helm command log: %v", remoteCmds)
		}

		calls := stub.Calls(t)
		upgradeCall := calls[len(calls)-2]
		if upgradeCall.Stdin != "replicas: 2" {
			t.Fatalf("expected trimmed ValuesYAML on stdin, got %q", upgradeCall.Stdin)
		}
		remoteCall := calls[len(calls)-1]
		if len(remoteCall.Args) < 4 || remoteCall.Args[0] != "--kubeconfig" || remoteCall.Args[2] != "--kube-context" || remoteCall.Args[3] != "prod-eu" {
			t.Fatalf("unexpected remote helm args: %+v", remoteCall)
		}
	})
}
