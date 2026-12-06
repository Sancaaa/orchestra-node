package k3s

import (
	"strings"
	"testing"

	"orchestra-node/internal/k3s/kubetest"
)

const (
	fixtureNodesJSON = `{"items":[
		{
			"metadata":{
				"name":"vps-1",
				"creationTimestamp":"2026-11-20T10:00:00Z",
				"labels":{"node-role.kubernetes.io/control-plane":"true","node-role.kubernetes.io/master":"true"},
				"annotations":{"flannel.alpha.coreos.com/backend-type":"wireguard","flannel.alpha.coreos.com/backend-data":"{\"PublicKey\":\"pub1=\"}"}
			},
			"spec":{"unschedulable":false},
			"status":{
				"conditions":[{"type":"Ready","status":"True"}],
				"addresses":[{"type":"InternalIP","address":"10.0.0.1"},{"type":"ExternalIP","address":"203.0.113.10"}],
				"nodeInfo":{"kubeletVersion":"v1.28.10+k3s1","osImage":"Ubuntu 24.04"}
			}
		},
		{
			"metadata":{
				"name":"home-1",
				"creationTimestamp":"2026-11-21T10:00:00Z",
				"annotations":{"flannel.alpha.coreos.com/backend-type":"wireguard","flannel.alpha.coreos.com/backend-data":"{}"}
			},
			"spec":{"unschedulable":true},
			"status":{
				"conditions":[{"type":"Ready","status":"False"}],
				"addresses":[{"type":"InternalIP","address":"192.168.4.29"}],
				"nodeInfo":{"kubeletVersion":"v1.28.10+k3s1","osImage":"Debian 12"}
			}
		}
	]}`

	fixtureTopNodes = "vps-1 150m 15% 512Mi 25%\n"

	fixtureWorkloadsJSON = `{"items":[
		{
			"kind":"Deployment",
			"metadata":{"name":"web","namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},
			"spec":{"replicas":2,"template":{"spec":{"containers":[{"name":"nginx","image":"nginx:alpine"}]}}},
			"status":{"readyReplicas":2}
		},
		{
			"kind":"DaemonSet",
			"metadata":{"name":"agent","namespace":"kube-system","creationTimestamp":"2026-11-20T08:00:00Z"},
			"spec":{"template":{"spec":{"containers":[{"name":"agent","image":"busybox:1.36"}]}}},
			"status":{"desiredNumberScheduled":2,"numberReady":1}
		},
		{
			"kind":"Job",
			"metadata":{"name":"migrate","namespace":"default","creationTimestamp":"2026-11-21T07:00:00Z"},
			"spec":{"completions":1,"template":{"spec":{"containers":[{"name":"migrate","image":"alpine:3.20"}]}}},
			"status":{"succeeded":1,"conditions":[{"type":"Complete","status":"True"}]}
		},
		{
			"kind":"CronJob",
			"metadata":{"name":"nightly","namespace":"default","creationTimestamp":"2026-11-21T06:00:00Z"},
			"spec":{"schedule":"0 2 * * *","suspend":false,"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"backup","image":"busybox:1.36"}]}}}}},
			"status":{"lastScheduleTime":"2026-11-21T02:00:00Z","active":[{"name":"nightly-1"}]}
		}
	]}`

	fixturePodsJSON = `{"items":[
		{
			"metadata":{"name":"web-1","namespace":"default","creationTimestamp":"2026-11-21T09:00:00Z"},
			"spec":{"nodeName":"vps-1","containers":[{"name":"nginx","ports":[{"hostPort":8080}]}]},
			"status":{"phase":"Running","podIP":"10.42.0.5","containerStatuses":[{"ready":true,"restartCount":0}]}
		},
		{
			"metadata":{"name":"broken-1","namespace":"default","creationTimestamp":"2026-11-21T09:05:00Z"},
			"spec":{"nodeName":"home-1","containers":[{"name":"app"}]},
			"status":{"phase":"Running","podIP":"10.42.1.2","containerStatuses":[{"ready":false,"restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}
		}
	]}`

	fixtureTopPodsAll = "default web-1 12m 32Mi\n"

	fixtureServicesJSON = `{"items":[
		{
			"metadata":{"name":"web-svc","namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},
			"spec":{"type":"NodePort","clusterIP":"10.43.0.10","ports":[{"port":80,"nodePort":30080,"protocol":"TCP"}]},
			"status":{"loadBalancer":{"ingress":[{"ip":"203.0.113.10"}]}}
		}
	]}`

	fixtureIngressesJSON = `{"items":[
		{
			"metadata":{"name":"web-ing","namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},
			"spec":{"ingressClassName":"traefik","rules":[{"host":"app.example.com"}]},
			"status":{"loadBalancer":{"ingress":[{"ip":"203.0.113.10"}]}}
		}
	]}`

	fixturePVCsJSON = `{"items":[
		{
			"metadata":{"name":"db-data","namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},
			"spec":{"storageClassName":"local-path","volumeName":"pv-1","accessModes":["ReadWriteOnce"],"resources":{"requests":{"storage":"1Gi"}}},
			"status":{"phase":"Bound","capacity":{"storage":"1Gi"}}
		}
	]}`

	fixturePVsJSON = `{"items":[
		{
			"metadata":{"name":"pv-1","creationTimestamp":"2026-11-21T08:00:00Z"},
			"spec":{"capacity":{"storage":"1Gi"},"storageClassName":"local-path","persistentVolumeReclaimPolicy":"Delete","claimRef":{"namespace":"default","name":"db-data"}},
			"status":{"phase":"Bound"}
		}
	]}`

	fixtureStoragePodsJSON = `{"items":[
		{
			"metadata":{"name":"db-0","namespace":"default"},
			"spec":{"volumes":[{"persistentVolumeClaim":{"claimName":"db-data"}}]}
		}
	]}`

	fixtureConfigMapsJSON = `{"items":[
		{
			"metadata":{"name":"app-cfg","namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},
			"data":{"B_KEY":"2","A_KEY":"1"}
		}
	]}`

	fixtureConfigMapSingleJSON = `{"data":{"A_KEY":"1","B_KEY":"2"}}`

	// Output matching secretListTemplate: namespace\tname\ttype\tcreated\tkeys,\n
	fixtureSecretsTemplateOut = "default\tdb-secret\tOpaque\t2026-11-21T08:00:00Z\tDB_PASS,DB_USER,\n"

	fixtureNamespacesJSON = `{"items":[
		{"metadata":{"name":"default","creationTimestamp":"2026-11-20T00:00:00Z"},"status":{"phase":"Active"}},
		{"metadata":{"name":"apps","creationTimestamp":"2026-11-21T00:00:00Z"},"status":{"phase":"Active"}}
	]}`

	fixtureEventsJSON = `{"items":[
		{"metadata":{"namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},"type":"Normal","reason":"Pulled","message":"Pulled image","count":1,"lastTimestamp":"2026-11-21T08:00:00Z","involvedObject":{"kind":"Pod","name":"web-1"}},
		{"metadata":{"namespace":"default","creationTimestamp":"2026-11-21T09:00:00Z"},"type":"Warning","reason":"BackOff","message":"Back-off restarting","count":3,"lastTimestamp":"2026-11-21T09:05:00Z","involvedObject":{"kind":"Pod","name":"broken-1"}}
	]}`

	fixtureOverviewJSON = `{"items":[
		{
			"kind":"Node",
			"metadata":{"name":"vps-1","creationTimestamp":"2026-11-20T10:00:00Z","labels":{"node-role.kubernetes.io/control-plane":"true"}},
			"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.1"}],"nodeInfo":{"kubeletVersion":"v1.28.10+k3s1"}}
		},
		{
			"kind":"Pod",
			"metadata":{"name":"web-1","namespace":"default","creationTimestamp":"2026-11-21T09:00:00Z"},
			"spec":{"nodeName":"vps-1","containers":[{"name":"nginx"}]},
			"status":{"phase":"Running","podIP":"10.42.0.5","containerStatuses":[{"ready":true,"restartCount":0}]}
		},
		{
			"kind":"Deployment",
			"metadata":{"name":"web","namespace":"default","creationTimestamp":"2026-11-21T08:00:00Z"},
			"spec":{"replicas":1,"template":{"spec":{"containers":[{"name":"nginx","image":"nginx:alpine"}]}}},
			"status":{"readyReplicas":1}
		},
		{
			"kind":"Namespace",
			"metadata":{"name":"default","creationTimestamp":"2026-11-20T00:00:00Z"},
			"status":{"phase":"Active"}
		},
		{
			"kind":"Event",
			"metadata":{"namespace":"default","creationTimestamp":"2026-11-21T09:00:00Z"},
			"type":"Warning","reason":"BackOff","message":"restarting","count":2,"lastTimestamp":"2026-11-21T09:05:00Z","involvedObject":{"kind":"Pod","name":"web-1"}
		}
	]}`
)

func TestKubectlParsersWithStub(t *testing.T) {
	stub := kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"get", "nodes,pods,deployments,statefulsets,daemonsets,namespaces,events"}, Stdout: fixtureOverviewJSON},
		{Match: []string{"get", "nodes"}, Stdout: fixtureNodesJSON},
		{Match: []string{"top", "nodes"}, Stdout: fixtureTopNodes},
		{Match: []string{"get", "deployments,statefulsets,daemonsets,jobs,cronjobs"}, Stdout: fixtureWorkloadsJSON},
		{Match: []string{"get", "pods"}, Stdout: fixturePodsJSON},
		{Match: []string{"top", "pods"}, Stdout: fixtureTopPodsAll},
		{Match: []string{"get", "services"}, Stdout: fixtureServicesJSON},
		{Match: []string{"get", "ingresses"}, Stdout: fixtureIngressesJSON},
		{Match: []string{"get", "pvc"}, Stdout: fixturePVCsJSON},
		{Match: []string{"get", "pv"}, Stdout: fixturePVsJSON},
		{Match: []string{"get", "configmaps"}, Stdout: fixtureConfigMapsJSON},
		{Match: []string{"get", "configmap", "app-cfg"}, Stdout: fixtureConfigMapSingleJSON},
		{Match: []string{"get", "secrets"}, Stdout: fixtureSecretsTemplateOut},
		{Match: []string{"get", "namespaces"}, Stdout: fixtureNamespacesJSON},
		{Match: []string{"get", "events"}, Stdout: fixtureEventsJSON},
		{Match: []string{"logs"}, Stdout: "line1\nline2\n"},
		{Match: []string{"exec"}, Stdout: "Address: 10.43.0.1\n", ExitCode: 0},
	})
	mgr := NewManager(t.TempDir())

	// Nodes: metrics, roles, internal+external IP, WireGuard up/down.
	var cmds Commands
	nodes, err := mgr.Nodes(&cmds)
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	if len(nodes) != 2 || !nodes[0].Ready || nodes[0].ExternalIP != "203.0.113.10" || nodes[0].WireGuard != "up" || !nodes[0].HasMetrics || nodes[0].CPUPercent != 15 {
		t.Fatalf("unexpected node[0]: %+v", nodes[0])
	}
	if nodes[1].Ready || !nodes[1].Unschedulable || nodes[1].WireGuard != "down" || nodes[1].Roles[0] != "worker" {
		t.Fatalf("unexpected node[1]: %+v", nodes[1])
	}

	// Workloads: Deployment, Job, CronJob (default namespace sorted alphabetically), plus DaemonSet (kube-system).
	cmds = nil
	workloads, err := mgr.Workloads(&cmds, "all")
	if err != nil || len(workloads) != 4 {
		t.Fatalf("Workloads: len=%d err=%v", len(workloads), err)
	}
	// Sorted by namespace/name: migrate (default), nightly (default), web (default), agent (kube-system).
	if workloads[0].Kind != "job" || workloads[0].JobStatus != "Complete" || workloads[0].Ready != 1 || workloads[0].Desired != 1 {
		t.Fatalf("unexpected job workload[0]: %+v", workloads[0])
	}
	if workloads[1].Kind != "cronjob" || workloads[1].Schedule != "0 2 * * *" || workloads[1].Active != 1 || workloads[1].LastSchedule == "" {
		t.Fatalf("unexpected cronjob workload[1]: %+v", workloads[1])
	}
	if workloads[2].Kind != "deployment" || !workloads[2].Scalable || workloads[2].Desired != 2 {
		t.Fatalf("unexpected deployment workload[2]: %+v", workloads[2])
	}
	if workloads[3].Kind != "daemonset" || workloads[3].Scalable || workloads[3].Ready != 1 {
		t.Fatalf("unexpected daemonset workload[3]: %+v", workloads[3])
	}

	// Pods: status (CrashLoopBackOff), metrics, hostPorts.
	cmds = nil
	pods, err := mgr.Pods(&cmds, "all")
	if err != nil || len(pods) != 2 {
		t.Fatalf("Pods: len=%d err=%v", len(pods), err)
	}
	// Sorted by namespace/name: broken-1 then web-1.
	if pods[0].Name != "broken-1" || pods[0].Status != "CrashLoopBackOff" || pods[0].Restarts != 4 {
		t.Fatalf("unexpected pod[0]: %+v", pods[0])
	}
	if pods[1].Name != "web-1" || pods[1].CPU != "12m" || len(pods[1].HostPorts) != 1 || pods[1].HostPorts[0] != 8080 {
		t.Fatalf("unexpected pod[1]: %+v", pods[1])
	}

	// PodLogs & Exec.
	cmds = nil
	logs, err := mgr.PodLogs(&cmds, "default", "web-1", "nginx", 100, true)
	if err != nil || !strings.Contains(logs, "line1") {
		t.Fatalf("PodLogs: %q err=%v", logs, err)
	}
	cmds = nil
	execRes, err := mgr.Exec(&cmds, "default", "web-1", "nginx", "nslookup kubernetes.default")
	if err != nil || execRes.ExitCode != 0 || !strings.Contains(execRes.Output, "10.43.0.1") {
		t.Fatalf("Exec: %+v err=%v", execRes, err)
	}

	// Network: Services & Ingresses.
	cmds = nil
	svcs, err := mgr.Services(&cmds, "all")
	if err != nil || len(svcs) != 1 || svcs[0].Ports[0] != "80:30080/TCP" {
		t.Fatalf("Services: %+v err=%v", svcs, err)
	}
	ings, err := mgr.Ingresses(&cmds, "all")
	if err != nil || len(ings) != 1 || ings[0].Hosts[0] != "app.example.com" {
		t.Fatalf("Ingresses: %+v err=%v", ings, err)
	}

	// ConfigMaps + Secrets (go-template omits secret values and strips -o go-template from cmds).
	cmds = nil
	cms, err := mgr.ConfigMaps(&cmds, "default")
	if err != nil || len(cms) != 1 || len(cms[0].Keys) != 2 || cms[0].Keys[0] != "A_KEY" {
		t.Fatalf("ConfigMaps: %+v err=%v", cms, err)
	}
	cmData, err := mgr.ConfigMapData(&cmds, "default", "app-cfg")
	if err != nil || cmData["A_KEY"] != "1" {
		t.Fatalf("ConfigMapData: %+v err=%v", cmData, err)
	}
	cmds = nil
	secrets, err := mgr.Secrets(&cmds, "all")
	if err != nil || len(secrets) != 1 || secrets[0].Name != "db-secret" || len(secrets[0].Keys) != 2 || secrets[0].Keys[0] != "DB_PASS" {
		t.Fatalf("Secrets: %+v err=%v", secrets, err)
	}
	if len(cmds) != 1 || cmds[0] != "kubectl get secrets -A" {
		t.Fatalf("Secrets Show-Command = %v, want [kubectl get secrets -A]", cmds)
	}

	// Namespaces & system namespace protection.
	cmds = nil
	nss, err := mgr.Namespaces(&cmds)
	if err != nil || len(nss) != 2 || !nss[0].System || nss[1].System {
		t.Fatalf("Namespaces: %+v err=%v", nss, err)
	}
	if _, err := mgr.DeleteNamespace(&cmds, "kube-system"); err == nil {
		t.Fatal("expected DeleteNamespace to refuse kube-system")
	}

	// Events: sorted newest-first and capped to limit.
	cmds = nil
	events, err := mgr.Events(&cmds, "all", 1)
	if err != nil || len(events) != 1 || events[0].Reason != "BackOff" {
		t.Fatalf("Events: %+v err=%v", events, err)
	}

	// Overview: consolidated 2-subprocess snapshot.
	cmds = nil
	ov, err := mgr.Overview(&cmds)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(ov.Nodes) != 1 || len(ov.Pods) != 1 || len(ov.Workloads) != 1 || len(ov.Namespaces) != 1 || len(ov.Events) != 1 {
		t.Fatalf("Overview counts unexpected: %+v", ov)
	}
	if len(cmds) != 2 || cmds[0] != "kubectl get nodes,pods,deployments,statefulsets,daemonsets,namespaces,events -A" || cmds[1] != "kubectl top nodes" {
		t.Fatalf("Overview commands = %v", cmds)
	}

	// Verify stub actually recorded invocations (real subprocesses ran).
	if len(stub.Calls(t)) == 0 {
		t.Fatal("expected stub kubectl to have recorded calls")
	}
}

func TestStorageParserWithStub(t *testing.T) {
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"get", "pvc"}, Stdout: fixturePVCsJSON},
		{Match: []string{"get", "pv"}, Stdout: fixturePVsJSON},
		{Match: []string{"get", "pods"}, Stdout: fixtureStoragePodsJSON},
	})
	mgr := NewManager(t.TempDir())
	var cmds Commands
	st, err := mgr.Storage(&cmds, "all")
	if err != nil {
		t.Fatalf("Storage: %v", err)
	}
	if len(st.Claims) != 1 || st.Claims[0].Name != "db-data" || len(st.Claims[0].UsedBy) != 1 || st.Claims[0].UsedBy[0] != "db-0" {
		t.Fatalf("unexpected Claims: %+v", st.Claims)
	}
	if len(st.Volumes) != 1 || st.Volumes[0].Claim != "default/db-data" {
		t.Fatalf("unexpected Volumes: %+v", st.Volumes)
	}
}

func TestDiffAndTriggerCronJobWithStub(t *testing.T) {
	stub := kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"diff", "-f", "-"}, Stdout: "--- live\n+++ merged\n- replicas: 1\n+ replicas: 2\n", ExitCode: 1},
		{Match: []string{"create", "job"}, Stdout: "job.batch/nightly-manual-1 created\n"},
	})
	mgr := NewManager(t.TempDir())

	var cmds Commands
	out, changed, err := mgr.Diff(&cmds, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\n")
	if err != nil || !changed || !strings.Contains(out, "+ replicas: 2") {
		t.Fatalf("Diff exit 1: out=%q changed=%v err=%v", out, changed, err)
	}

	cmds = nil
	out, err = mgr.TriggerCronJob(&cmds, "default", "nightly")
	if err != nil || !strings.Contains(out, "created") {
		t.Fatalf("TriggerCronJob: out=%q err=%v", out, err)
	}
	if len(cmds) != 1 || !strings.Contains(cmds[0], "--from=cronjob/nightly -n default") {
		t.Fatalf("TriggerCronJob cmds = %v", cmds)
	}

	if _, err := mgr.ScaleWorkload(&cmds, "default", "job", "migrate", 2); err == nil {
		t.Fatal("expected ScaleWorkload on job to fail")
	}
	if _, err := mgr.RestartWorkload(&cmds, "default", "cronjob", "nightly"); err == nil {
		t.Fatal("expected RestartWorkload on cronjob to fail")
	}

	// Test diff exit 0 (no changes) and exit 2 (error).
	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"diff", "-f", "-"}, ExitCode: 0},
	})
	if out, changed, err := mgr.Diff(&cmds, "kind: ConfigMap\n"); err != nil || changed || out != "" {
		t.Fatalf("Diff exit 0: out=%q changed=%v err=%v", out, changed, err)
	}

	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"diff", "-f", "-"}, Stderr: "error validating data\n", ExitCode: 2},
	})
	if _, _, err := mgr.Diff(&cmds, "kind: ConfigMap\n"); err == nil || !strings.Contains(err.Error(), "error validating data") {
		t.Fatalf("Diff exit 2: expected error, got %v", err)
	}
	_ = stub
}

func TestTopologyParserWithStub(t *testing.T) {
	const fixtureTopologyJSON = `{"items":[
		{
			"kind":"Ingress",
			"metadata":{"name":"web-ing","namespace":"apps"},
			"spec":{"rules":[{"host":"app.example.com","http":{"paths":[{"backend":{"service":{"name":"web-svc"}}}]}}]}
		},
		{
			"kind":"Service",
			"metadata":{"name":"web-svc","namespace":"apps"},
			"spec":{"type":"ClusterIP","selector":{"app":"web"},"ports":[{"port":80,"protocol":"TCP"}]}
		},
		{
			"kind":"Endpoints",
			"metadata":{"name":"web-svc","namespace":"apps"},
			"subsets":[
				{"addresses":[{"targetRef":{"kind":"Pod","name":"web-abc-1"}}],"notReadyAddresses":[{"targetRef":{"kind":"Pod","name":"web-abc-2"}}]}
			]
		},
		{
			"kind":"Deployment",
			"metadata":{"name":"web","namespace":"apps","creationTimestamp":"2026-12-01T00:00:00Z"},
			"spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}},"template":{"spec":{"containers":[{"name":"web","image":"nginx:1.27"}]}}},
			"status":{"readyReplicas":1}
		},
		{
			"kind":"Pod",
			"metadata":{"name":"web-abc-1","namespace":"apps","labels":{"app":"web"},"ownerReferences":[{"kind":"ReplicaSet","name":"web-abc"}]},
			"spec":{"nodeName":"vps-1","containers":[{"name":"web"}],"volumes":[{"persistentVolumeClaim":{"claimName":"web-data"}}]},
			"status":{"phase":"Running","podIP":"10.42.0.10","containerStatuses":[{"ready":true}]}
		},
		{
			"kind":"Pod",
			"metadata":{"name":"web-abc-2","namespace":"apps","labels":{"app":"web"},"ownerReferences":[{"kind":"ReplicaSet","name":"web-abc"}]},
			"spec":{"nodeName":"vps-1","containers":[{"name":"web"}]},
			"status":{"phase":"Running","podIP":"10.42.0.11","containerStatuses":[{"ready":false}]}
		},
		{
			"kind":"PersistentVolumeClaim",
			"metadata":{"name":"web-data","namespace":"apps"},
			"spec":{"storageClassName":"local-path","resources":{"requests":{"storage":"1Gi"}}},
			"status":{"phase":"Bound","capacity":{"storage":"1Gi"}}
		}
	]}`

	kubetest.Install(t, []kubetest.Rule{
		{Match: []string{"get", "ingresses,services,endpoints,deployments,statefulsets,daemonsets,pods,pvc"}, Stdout: fixtureTopologyJSON},
	})
	mgr := NewManager(t.TempDir())
	var cmds Commands
	topo, err := mgr.Topology(&cmds, "apps")
	if err != nil {
		t.Fatalf("Topology: %v", err)
	}
	if len(topo.Ingresses) != 1 || topo.Ingresses[0].Services[0] != "web-svc" {
		t.Fatalf("unexpected ingresses: %+v", topo.Ingresses)
	}
	if len(topo.Services) != 1 || topo.Services[0].ReadyEndpoints != 1 || topo.Services[0].NotReadyEndpoints != 1 || len(topo.Services[0].Pods) != 2 {
		t.Fatalf("unexpected services: %+v", topo.Services)
	}
	if len(topo.Workloads) != 1 || len(topo.Workloads[0].Pods) != 2 {
		t.Fatalf("unexpected workloads: %+v", topo.Workloads)
	}
	if len(topo.Pods) != 2 || len(topo.Pods[0].Claims) != 1 || topo.Pods[0].Claims[0] != "web-data" {
		t.Fatalf("unexpected pods: %+v", topo.Pods)
	}
	if len(topo.Claims) != 1 || topo.Claims[0].Status != "Bound" {
		t.Fatalf("unexpected claims: %+v", topo.Claims)
	}
}
