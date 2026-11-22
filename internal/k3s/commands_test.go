package k3s

import (
	"reflect"
	"strings"
	"testing"
)

func TestKubectlLineLeavesOutWhatOnlyTheDashboardNeeds(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"get", "pods", "-A", "-o", "json"}, "kubectl get pods -A"},
		{[]string{"top", "nodes", "--no-headers"}, "kubectl top nodes"},
		{[]string{"scale", "deployment/web", "-n", "default", "--replicas=3"}, "kubectl scale deployment/web -n default --replicas=3"},
		// "-o wide" is something a person types: only "-o json" goes.
		{[]string{"get", "pods", "-o", "wide"}, "kubectl get pods -o wide"},
	}
	for _, c := range cases {
		if got := kubectlLine(c.args); got != c.want {
			t.Errorf("kubectlLine(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestCommandLineQuotesLikeAShell(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"exec", "web", "--", "echo", "hello world"}, `kubectl exec web -- echo 'hello world'`},
		{[]string{"--from-literal=greeting=it's"}, `kubectl '--from-literal=greeting=it'\''s'`},
		{[]string{"--from-literal=password=<value>"}, `kubectl '--from-literal=password=<value>'`},
		{[]string{""}, `kubectl ''`},
	}
	for _, c := range cases {
		if got := commandLine("kubectl", c.args); got != c.want {
			t.Errorf("commandLine(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestCommandsNilRecordsNothing(t *testing.T) {
	var none *Commands
	none.add("kubectl get pods") // must not panic: the status poll passes nil
	var some Commands
	(&some).add("kubectl get pods")
	if len(some) != 1 {
		t.Fatalf("got %v", some)
	}
}

func TestHideToken(t *testing.T) {
	token := "K10abc::server:def"
	script := "curl -sfL https://get.k3s.io | K3S_TOKEN='" + token + "' sh -s - agent\n"
	shown := hideToken(script, token)
	if strings.Contains(shown, token) {
		t.Fatalf("the token is still there: %q", shown)
	}
	if !strings.Contains(shown, "K3S_TOKEN='<token>'") {
		t.Fatalf("no placeholder: %q", shown)
	}
}

func TestSecretCommandHidesValues(t *testing.T) {
	data := map[string]string{"password": "hunter2", "user": "admin"}
	shown := commandLine("kubectl", append([]string{"create", "secret", "generic", "db"}, literalArgs(data, true)...))
	if strings.Contains(shown, "hunter2") || strings.Contains(shown, "admin") {
		t.Fatalf("a value is shown: %q", shown)
	}
	want := `kubectl create secret generic db '--from-literal=password=<value>' '--from-literal=user=<value>'`
	if shown != want {
		t.Fatalf("got %q, want %q", shown, want)
	}
}

func TestSplitExec(t *testing.T) {
	good := []struct {
		in   string
		want []string
	}{
		{"  nslookup   kubernetes.default ", []string{"nslookup", "kubernetes.default"}},
		{`sh -c "echo a b"`, []string{"sh", "-c", "echo a b"}},
		{`sh -c 'echo "a b"'`, []string{"sh", "-c", `echo "a b"`}},
		{`sh -c "echo 'hello world'"`, []string{"sh", "-c", "echo 'hello world'"}},
		{`sh -c "echo \"hi\""`, []string{"sh", "-c", `echo "hi"`}},
		{`env FOO="a b" printenv`, []string{"env", "FOO=a b", "printenv"}},
		{`echo ""`, []string{"echo", ""}},
	}
	for _, tc := range good {
		got, err := SplitExec(tc.in)
		if err != nil {
			t.Errorf("SplitExec(%q) unexpected error: %v", tc.in, err)
		} else if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SplitExec(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}
	bad := []string{
		"",
		"   ",
		`""`,
		"-it sh",                            // would be read as a kubectl flag
		strings.Repeat("a ", 17),            // 17 words
		"echo " + strings.Repeat("x", 5000), // more than 4 KB
		`sh -c "echo a b`,                   // unclosed double quote
		`sh -c 'echo a b`,                   // unclosed single quote
	}
	for _, command := range bad {
		if _, err := SplitExec(command); err == nil {
			t.Errorf("SplitExec(%.20q...) should fail", command)
		}
	}
}

func TestLimitedBuffer(t *testing.T) {
	b := &limitedBuffer{limit: 10}
	n, err := b.Write([]byte("hello "))
	if err != nil || n != 6 {
		t.Fatalf("first write: n=%d err=%v", n, err)
	}
	n, err = b.Write([]byte("world!!!"))
	if err != nil || n != 8 {
		t.Fatalf("second write: n=%d err=%v, want 8 nil", n, err)
	}
	n, err = b.Write([]byte("extra"))
	if err != nil || n != 5 {
		t.Fatalf("third write: n=%d err=%v, want 5 nil", n, err)
	}
	if got := b.String(); got != "hello worl" {
		t.Fatalf("limitedBuffer = %q, want %q", got, "hello worl")
	}
}

func TestLargeConfigMapCommandSummary(t *testing.T) {
	big := strings.Repeat("a", 500<<10)
	data := map[string]string{
		"SHORT":     "ok",
		"MULTILINE": "line1\nline2",
		"LARGE":     big,
	}
	shown := commandLine("kubectl", append([]string{"create", "configmap", "app", "-n", "default"}, literalArgs(data, false)...))
	if len(shown) > 512 {
		t.Fatalf("command too long (%d bytes): %s", len(shown), shown[:200])
	}
	for _, want := range []string{
		"--from-literal=SHORT=ok",
		`'--from-literal=MULTILINE=<11 bytes>'`,
		`'--from-literal=LARGE=<512000 bytes>'`,
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("command missing %q:\n%s", want, shown)
		}
	}
}

func TestParsePodUsage(t *testing.T) {
	allOut := "default web-1 10m 32Mi\nkube-system coredns 5m 16Mi\n"
	gotAll := parsePodUsage(allOut, "all")
	if gotAll["default/web-1"] != [2]string{"10m", "32Mi"} || gotAll["kube-system/coredns"] != [2]string{"5m", "16Mi"} {
		t.Fatalf("parsePodUsage all = %v", gotAll)
	}

	nsOut := "web-1 10m 32Mi\n"
	gotNS := parsePodUsage(nsOut, "default")
	if gotNS["default/web-1"] != [2]string{"10m", "32Mi"} {
		t.Fatalf("parsePodUsage single ns = %v", gotNS)
	}
}

func TestValidConfigData(t *testing.T) {
	if err := ValidConfigData(map[string]string{"APP_ENV": "prod", "db.host": "mariadb", "a-b_c": ""}); err != nil {
		t.Fatalf("valid keys refused: %v", err)
	}
	for _, data := range []map[string]string{
		{},
		{"has space": "x"},
		{"slash/key": "x"},
		{"big": strings.Repeat("x", 600<<10)},
	} {
		if err := ValidConfigData(data); err == nil {
			t.Errorf("%v should be refused", data)
		}
	}
}

func TestValidImage(t *testing.T) {
	for _, ok := range []string{"nginx", "nginx:1.27-alpine", "ghcr.io/team/app:9c1e2d4", "registry.local:5000/app@sha256:abc"} {
		if !ValidImage(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "-nginx", "nginx latest", "nginx;rm", "a\nb"} {
		if ValidImage(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
