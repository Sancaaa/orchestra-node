package k3s

import "testing"

func TestSetConfigListAddsMissingList(t *testing.T) {
	got := setConfigList("write-kubeconfig-mode: \"0600\"\n", "disable",
		func(item string) bool { return item == "traefik" }, []string{"traefik"})
	want := "write-kubeconfig-mode: \"0600\"\ndisable:\n  - \"traefik\"\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetConfigListTwiceWritesOnce(t *testing.T) {
	owns := func(item string) bool { return item == "traefik" }
	once := setConfigList("", "disable", owns, []string{"traefik"})
	twice := setConfigList(once, "disable", owns, []string{"traefik"})
	if once != twice {
		t.Fatalf("second call changed the file:\n%s\nvs\n%s", once, twice)
	}
}

func TestSetConfigListKeepsOtherItemsAndDropsEmptyList(t *testing.T) {
	config := "disable:\n  - traefik\n  - servicelb\nnode-ip: \"10.0.0.1\"\n"
	owns := func(item string) bool { return item == "traefik" }

	got := setConfigList(config, "disable", owns, nil)
	want := "disable:\n  - \"servicelb\"\nnode-ip: \"10.0.0.1\"\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	got = setConfigList("disable:\n  - traefik\nnode-ip: \"10.0.0.1\"\n", "disable", owns, nil)
	want = "node-ip: \"10.0.0.1\"\n"
	if got != want {
		t.Fatalf("an empty list should disappear, got:\n%s", got)
	}
}

func TestSetConfigListIgnoresIndentedKey(t *testing.T) {
	config := "other:\n  disable:\n    - x\n"
	got := setConfigList(config, "disable", func(string) bool { return true }, []string{"traefik"})
	want := "other:\n  disable:\n    - x\ndisable:\n  - \"traefik\"\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestListItems(t *testing.T) {
	config := "kube-controller-manager-arg:\n  - \"node-monitor-grace-period=16s\"\n  - node-monitor-period=4s\nnode-ip: \"1.2.3.4\"\n"
	if !configHasPrefix(config, "kube-controller-manager-arg", "node-monitor-grace-period") {
		t.Fatal("grace period not found")
	}
	if !configHasItem(config, "kube-controller-manager-arg", "node-monitor-period=4s") {
		t.Fatal("unquoted item not found")
	}
	if configHasItem(config, "disable", "traefik") {
		t.Fatal("found an item in a list that does not exist")
	}
}

func TestCleanErrorDropsKlogLines(t *testing.T) {
	text := "E1121 20:35:49.367759 34328 memcache.go:265] \"Unhandled Error\" err=\"x\"\n" +
		"E1121 20:35:49.400923 34328 memcache.go:265] \"Unhandled Error\" err=\"x\"\n" +
		"Error from server (NotFound): the server could not find the requested resource\n"
	want := "Error from server (NotFound): the server could not find the requested resource"
	if got := cleanError(text); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// Nothing but log lines: better the noise than an empty message.
	only := "E1121 20:35:49.367759 34328 memcache.go:265] boom"
	if got := cleanError(only); got != only {
		t.Fatalf("got %q", got)
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"web", "web-1", "my.app", "a"} {
		if !ValidName(ok) {
			t.Errorf("%q should be valid", ok)
		}
	}
	// "--all" and "-n" would be read by kubectl as flags.
	for _, bad := range []string{"", "--all", "-n", "Web", "a b", "a;b", "a/b", "web-"} {
		if ValidName(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
