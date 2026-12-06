package k3s

// The JSON the browser gets. Field names are snake_case, like headnode's API.
// Times are sent as the RFC 3339 text Kubernetes gives, and the browser turns
// them into "5m" or "3d": a number that grows every second would make every
// poll look like a change.

// ClusterStatus is what we know about k3s on this machine without asking the
// cluster itself.
type ClusterStatus struct {
	Installed       bool     `json:"installed"`
	Running         bool     `json:"running"`
	Version         string   `json:"version"`
	DefaultVersion  string   `json:"default_version"`
	ControlPlaneIP  string   `json:"control_plane_ip"`
	PublicDomain    string   `json:"public_domain,omitempty"`
	AvailableIPs    []string `json:"available_ips"`
	HasToken        bool     `json:"has_token"`
	TraefikEnabled  bool     `json:"traefik_enabled"`
	FastNodeMonitor bool     `json:"fast_node_monitor"`
	CaddyRunning    bool     `json:"caddy_running,omitempty"`
	Remote          bool     `json:"remote,omitempty"`
	ActiveContext   string   `json:"active_context,omitempty"`
	ActiveServer    string   `json:"active_server,omitempty"`
}

type Node struct {
	Name          string   `json:"name"`
	Ready         bool     `json:"ready"`
	Unschedulable bool     `json:"unschedulable"` // cordoned
	Roles         []string `json:"roles"`
	InternalIP    string   `json:"internal_ip"`
	ExternalIP    string   `json:"external_ip,omitempty"`
	WireGuard     string   `json:"wireguard,omitempty"` // "up", "down", or "" when not using wireguard-native
	Version       string   `json:"version"`
	OSImage       string   `json:"os_image"`
	Created       string   `json:"created"`
	HasMetrics    bool     `json:"has_metrics"`
	CPU           string   `json:"cpu"`
	CPUPercent    int      `json:"cpu_percent"`
	Memory        string   `json:"memory"`
	MemoryPercent int      `json:"memory_percent"`
}

type Pod struct {
	Name       string   `json:"name"`
	Namespace  string   `json:"namespace"`
	Node       string   `json:"node"`
	Status     string   `json:"status"` // what `kubectl get pods` shows: Running, CrashLoopBackOff, ...
	Ready      string   `json:"ready"`  // "1/2"
	Restarts   int      `json:"restarts"`
	IP         string   `json:"ip"`
	Created    string   `json:"created"`
	Containers []string `json:"containers"`
	HostPorts  []int    `json:"host_ports"`
	CPU        string   `json:"cpu"`
	Memory     string   `json:"memory"`
}

// Workload is a Deployment, StatefulSet, DaemonSet, Job, or CronJob.
type Workload struct {
	Kind       string   `json:"kind"` // lower case: deployment, statefulset, daemonset, job, cronjob
	Name       string   `json:"name"`
	Namespace  string   `json:"namespace"`
	Ready      int      `json:"ready"`
	Desired    int      `json:"desired"`
	Images     []string `json:"images"`
	Created    string   `json:"created"`
	Scalable   bool     `json:"scalable"`   // only Deployment and StatefulSet scale
	Containers []string `json:"containers"` // for Change image: one field per container

	// Batch workload fields (Job and CronJob, K9).
	Schedule     string `json:"schedule,omitempty"`
	Suspend      bool   `json:"suspend,omitempty"`
	LastSchedule string `json:"last_schedule,omitempty"`
	Active       int    `json:"active,omitempty"`
	Failed       int    `json:"failed,omitempty"`
	JobStatus    string `json:"job_status,omitempty"`
}

type Service struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Type      string   `json:"type"`
	ClusterIP string   `json:"cluster_ip"`
	External  []string `json:"external"` // load balancer addresses and external IPs
	Ports     []string `json:"ports"`    // "80/TCP" or "80:30080/TCP" (port:nodePort)
	Created   string   `json:"created"`
}

type Ingress struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Class     string   `json:"class"`
	Hosts     []string `json:"hosts"`
	Addresses []string `json:"addresses"`
	Created   string   `json:"created"`
}

type Event struct {
	Namespace string `json:"namespace"`
	Type      string `json:"type"` // Normal or Warning
	Reason    string `json:"reason"`
	Object    string `json:"object"` // "Pod/web-1"
	Message   string `json:"message"`
	Count     int    `json:"count"`
	Last      string `json:"last"`
}

type Namespace struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Created string `json:"created"`
	System  bool   `json:"system"` // cannot be deleted from here
}

// InstallOptions are the choices of the Install dialog.
type InstallOptions struct {
	ControlPlaneIP string `json:"control_plane_ip"`      // local NIC IP written to node-ip
	ExternalIP     string `json:"external_ip,omitempty"` // public IP for cloud NAT VPS (defaults to ControlPlaneIP on PublicServer)
	PublicServer   bool   `json:"public_server"`         // VPS behind Caddy: node-external-ip, wireguard-native, tls-san domain+IP, disable traefik, no LXC
	Domain         string `json:"domain"`                // public domain name added to tls-san
	Version        string `json:"version"`               // empty means the newest stable k3s
	LXC            bool   `json:"lxc"`                   // Proxmox unprivileged container
	DisableTraefik bool   `json:"disable_traefik"`
	ClusterCIDR    string `json:"cluster_cidr"`
	ServiceCIDR    string `json:"service_cidr"`
}

// WorkerScriptOptions describes the machine that should join the cluster.
type WorkerScriptOptions struct {
	ControlPlaneIP string `json:"control_plane_ip"`
	WorkerIP       string `json:"worker_ip"`
	ExternalIP     string `json:"external_ip"` // optional public IP; empty when worker is behind NAT
	NodeName       string `json:"node_name"`
	Version        string `json:"version"`
	LXC            bool   `json:"lxc"`
}

// SSHJoinOptions is a worker plus what is needed to log in to it.
type SSHJoinOptions struct {
	WorkerScriptOptions
	SSHPort       int    `json:"ssh_port"`
	SSHUser       string `json:"ssh_user"`
	SSHPassword   string `json:"ssh_password"`
	SSHPrivateKey string `json:"ssh_private_key"`
	SudoPassword  string `json:"sudo_password"`
}

// ConfigMap is a ConfigMap without its values (they are fetched one at a time).
type ConfigMap struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Keys      []string `json:"keys"`
	Created   string   `json:"created"`
}

// Secret has the names of its keys only: its values never leave this program.
type Secret struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Type      string   `json:"type"`
	Keys      []string `json:"keys"`
	Created   string   `json:"created"`
}

type Storage struct {
	Claims  []Claim  `json:"claims"`
	Volumes []Volume `json:"volumes"`
}

// Claim is a PersistentVolumeClaim.
type Claim struct {
	Name         string   `json:"name"`
	Namespace    string   `json:"namespace"`
	Status       string   `json:"status"` // Pending, Bound, Lost
	Size         string   `json:"size"`
	StorageClass string   `json:"storage_class"`
	Volume       string   `json:"volume"`
	AccessModes  []string `json:"access_modes"`
	UsedBy       []string `json:"used_by"` // pod names
	Created      string   `json:"created"`
}

// Volume is a PersistentVolume.
type Volume struct {
	Name          string `json:"name"`
	Size          string `json:"size"`
	Status        string `json:"status"` // Available, Bound, Released
	Claim         string `json:"claim"`  // "namespace/name"
	StorageClass  string `json:"storage_class"`
	ReclaimPolicy string `json:"reclaim_policy"`
	Created       string `json:"created"`
}

// ExecResult is what a command printed inside a pod, and how it ended.
type ExecResult struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
}

// Overview is the consolidated snapshot for the Overview page (K7 / OD-21).
type Overview struct {
	Status     ClusterStatus `json:"status"`
	Nodes      []Node        `json:"nodes"`
	Pods       []Pod         `json:"pods"`
	Workloads  []Workload    `json:"workloads"`
	Namespaces []Namespace   `json:"namespaces"`
	Events     []Event       `json:"events"`
}
