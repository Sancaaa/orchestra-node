package k3s

import (
	"net"
	"strings"
	"testing"
)

func TestBuildInstallConfigPublicServer(t *testing.T) {
	opts := InstallOptions{
		ControlPlaneIP: "203.0.113.10",
		PublicServer:   true,
		Domain:         "k3s.example.com",
		LXC:            true, // must be ignored when PublicServer is true
		DisableTraefik: false,
	}
	if err := opts.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	cfg := buildInstallConfig(opts)

	for _, want := range []string{
		`write-kubeconfig-mode: "0600"`,
		`node-ip: "203.0.113.10"`,
		`node-external-ip: "203.0.113.10"`,
		`flannel-backend: "wireguard-native"`,
		`flannel-external-ip: true`,
		`- "203.0.113.10"`,
		`- "k3s.example.com"`,
		`- "traefik"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config missing %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, "advertise-address:") {
		t.Errorf("non-NAT public server config should not need advertise-address:\n%s", cfg)
	}
	if strings.Contains(cfg, "KubeletInUserNamespace") {
		t.Errorf("public server config must not enable LXC feature gate:\n%s", cfg)
	}
	if got := publicDomainFromConfig(cfg); got != "k3s.example.com" {
		t.Errorf("publicDomainFromConfig = %q, want k3s.example.com", got)
	}
}

func TestBuildInstallConfigCloudNATPublicServer(t *testing.T) {
	opts := InstallOptions{
		ControlPlaneIP: "10.11.0.4",
		ExternalIP:     "203.0.113.10",
		PublicServer:   true,
		Domain:         "k3s.example.com",
	}
	if err := opts.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	cfg := buildInstallConfig(opts)
	for _, want := range []string{
		`node-ip: "10.11.0.4"`,
		`node-external-ip: "203.0.113.10"`,
		`advertise-address: "203.0.113.10"`,
		`flannel-backend: "wireguard-native"`,
		`flannel-external-ip: true`,
		`- "10.11.0.4"`,
		`- "203.0.113.10"`,
		`- "k3s.example.com"`,
		`- "traefik"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config missing %q:\n%s", want, cfg)
		}
	}
}

func TestInstallOptionsValidatePublicAndDomain(t *testing.T) {
	if err := (InstallOptions{PublicServer: true}).Validate(); err == nil {
		t.Error("expected error for PublicServer without ControlPlaneIP or ExternalIP")
	}
	if err := (InstallOptions{ControlPlaneIP: "10.11.0.4", ExternalIP: "not-an-ip", PublicServer: true}).Validate(); err == nil {
		t.Error("expected error for invalid ExternalIP")
	}
	if err := (InstallOptions{ControlPlaneIP: "203.0.113.10", Domain: "not a domain"}).Validate(); err == nil {
		t.Error("expected error for invalid domain")
	}
	if err := (InstallOptions{ControlPlaneIP: "203.0.113.10", Domain: "localhost"}).Validate(); err == nil {
		t.Error("expected error for domain without a dot")
	}
}

func TestWorkerScriptExternalIPAndNAT(t *testing.T) {
	// Worker with public address gets --node-external-ip.
	pub := WorkerScriptOptions{
		ControlPlaneIP: "k3s.example.com",
		WorkerIP:       "10.0.0.5",
		ExternalIP:     "198.51.100.20",
		NodeName:       "vps-worker",
	}
	if err := pub.Validate(); err != nil {
		t.Fatalf("Validate pub: %v", err)
	}
	script := formatWorkerScript(pub, "k3s.example.com", DefaultVersion, "K10tok")
	if !strings.Contains(script, "--node-external-ip=198.51.100.20") {
		t.Errorf("expected --node-external-ip in script:\n%s", script)
	}
	if strings.Contains(script, "behind NAT") {
		t.Errorf("unexpected NAT note when ExternalIP is set:\n%s", script)
	}

	// Worker behind NAT (no ExternalIP) omits --node-external-ip and includes note.
	nat := WorkerScriptOptions{
		ControlPlaneIP: "k3s.example.com",
		WorkerIP:       "192.168.4.29",
		LXC:            true,
	}
	if err := nat.Validate(); err != nil {
		t.Fatalf("Validate nat: %v", err)
	}
	natScript := formatWorkerScript(nat, "k3s.example.com", DefaultVersion, "K10tok")
	if strings.Contains(natScript, "--node-external-ip") {
		t.Errorf("unexpected --node-external-ip for NAT worker:\n%s", natScript)
	}
	if !strings.Contains(natScript, "behind NAT") {
		t.Errorf("expected NAT note in script:\n%s", natScript)
	}
}

func TestFormatWorkerScriptIPv6(t *testing.T) {
	opts := WorkerScriptOptions{
		ControlPlaneIP: "2001:db8::1",
		WorkerIP:       "2001:db8::2",
	}
	if err := opts.Validate(); err != nil {
		t.Fatalf("Validate IPv6: %v", err)
	}
	script := formatWorkerScript(opts, "2001:db8::1", "v1.30.4+k3s1", "K10tok")
	for _, want := range []string{
		"https://[2001:db8::1]:6443",
		"K3S_URL='https://[2001:db8::1]:6443'",
		"INSTALL_K3S_VERSION='v1.30.4+k3s1'",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("IPv6 worker script missing %q:\n%s", want, script)
		}
	}
}

func TestParseK3sVersion(t *testing.T) {
	cases := []struct {
		out  string
		want string
	}{
		{"k3s version v1.30.4+k3s1 (9a1b2c3d)\ngo version go1.22.5\n", "v1.30.4+k3s1"},
		{"k3s version v1.28.10-rc1+k3s1 (abc)", "v1.28.10-rc1+k3s1"},
		{"unexpected output", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := parseK3sVersion(c.out); got != c.want {
			t.Errorf("parseK3sVersion(%q) = %q, want %q", c.out, got, c.want)
		}
	}
}

func TestWireGuardState(t *testing.T) {
	cases := []struct {
		name string
		ann  map[string]string
		want string
	}{
		{"vxlan", map[string]string{"flannel.alpha.coreos.com/backend-type": "vxlan"}, ""},
		{"empty", nil, ""},
		{"wg up", map[string]string{
			"flannel.alpha.coreos.com/backend-type": "wireguard",
			"flannel.alpha.coreos.com/backend-data": `{"PublicKey":"abc123="}`,
		}, "up"},
		{"wg down no key", map[string]string{
			"flannel.alpha.coreos.com/backend-type": "wireguard",
			"flannel.alpha.coreos.com/backend-data": `{}`,
		}, "down"},
	}
	for _, c := range cases {
		if got := wireGuardState(c.ann); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCheckSSHReachable(t *testing.T) {
	mgr := NewManager(t.TempDir())

	// Invalid IP rejected.
	if _, err := mgr.CheckSSHReachable("not-an-ip", 22); err == nil {
		t.Fatal("expected error for invalid IP")
	}

	// Listening local TCP socket is reachable.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	ok, err := mgr.CheckSSHReachable("127.0.0.1", port)
	if err != nil || !ok {
		t.Fatalf("listening port: ok=%v err=%v, want true nil", ok, err)
	}

	// Closed port is unreachable without error.
	_ = ln.Close()
	ok, err = mgr.CheckSSHReachable("127.0.0.1", port)
	if err != nil || ok {
		t.Fatalf("closed port: ok=%v err=%v, want false nil", ok, err)
	}
}
