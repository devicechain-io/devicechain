// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	assets "github.com/devicechain-io/dc-deploy"
	"sigs.k8s.io/yaml"
)

type kindPortMappings struct {
	Nodes []struct {
		ExtraPortMappings []struct {
			ContainerPort int32  `json:"containerPort"`
			HostPort      int32  `json:"hostPort"`
			ListenAddress string `json:"listenAddress"`
		} `json:"extraPortMappings"`
	} `json:"nodes"`
}

// listenAddresses is every host port the config publishes, mapped to the address it binds.
func listenAddresses(t *testing.T, cfg []byte) map[int32]string {
	t.Helper()
	var parsed kindPortMappings
	if err := yaml.Unmarshal(cfg, &parsed); err != nil {
		t.Fatal(err)
	}
	got := map[int32]string{}
	for _, n := range parsed.Nodes {
		for _, m := range n.ExtraPortMappings {
			got[m.HostPort] = m.ListenAddress
		}
	}
	if len(got) == 0 {
		t.Fatal("the config publishes no host port at all")
	}
	return got
}

// 🔴 kind BINDS AN extraPortMapping WITH NO listenAddress ON EVERY INTERFACE. The local
// cluster serves the console (plain HTTP under --no-tls, superuser sign-in included) and the
// MQTT broker on those ports, so a default local install was reachable from the whole LAN.
// Loopback is the default, the checked-in file says so on its own (it is what a person
// running `kind create cluster --config` gets), and only an explicit --expose-lan widens it.
func TestTheLocalClusterPublishesOnLoopbackUnlessAskedNotTo(t *testing.T) {
	for port, addr := range listenAddresses(t, assets.KindClusterConfig()) {
		if addr != "127.0.0.1" {
			t.Errorf("the checked-in kind config publishes host port %d on %q, not loopback", port, addr)
		}
	}
	for _, c := range []struct {
		exposeLAN bool
		want      string
	}{{false, "127.0.0.1"}, {true, "0.0.0.0"}} {
		cfg, err := kindClusterConfig(c.exposeLAN)
		if err != nil {
			t.Fatal(err)
		}
		for port, addr := range listenAddresses(t, cfg) {
			if addr != c.want {
				t.Errorf("exposeLAN=%v: host port %d is published on %q, want %q", c.exposeLAN, port, addr, c.want)
			}
		}
	}
}

// The choice reaches the cluster kind actually creates: the config file handed to it, read
// while kind still could, through the same EnsureCluster an install calls.
func TestEnsureClusterCreatesTheClusterWithTheChosenListenAddress(t *testing.T) {
	dir := t.TempDir()
	name := "kind"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	kubeconfig := filepath.Join(dir, "kubeconfig")
	if err := os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	original := runKindCommand
	t.Cleanup(func() { runKindCommand = original })

	for _, c := range []struct {
		exposeLAN bool
		want      string
	}{{false, "127.0.0.1"}, {true, "0.0.0.0"}} {
		var seen []byte
		runKindCommand = func(cmd *exec.Cmd) error {
			for i, a := range cmd.Args {
				if a == "--config" && i+1 < len(cmd.Args) {
					b, err := os.ReadFile(cmd.Args[i+1])
					if err != nil {
						return err
					}
					seen = b
				}
			}
			return nil
		}
		if _, err := (localProvider{}).EnsureCluster(t.Context(), Options{
			Cluster: "listen", CreateCluster: true, AssumeYes: true, ExposeLAN: c.exposeLAN,
		}); err != nil {
			t.Fatal(err)
		}
		if seen == nil {
			t.Fatal("kind was not given a config")
		}
		for port, addr := range listenAddresses(t, seen) {
			if addr != c.want {
				t.Errorf("exposeLAN=%v: kind was told to publish host port %d on %q, want %q", c.exposeLAN, port, addr, c.want)
			}
		}
	}
}

// rawKindConfig is a kind config publishing one host port per listen line given, each line
// written verbatim under its mapping ("" leaves the mapping with no listenAddress at all).
func rawKindConfig(listen ...string) []byte {
	cfg := "apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\nname: raw\nnodes:\n  - role: control-plane\n    extraPortMappings:\n"
	for i, l := range listen {
		cfg += fmt.Sprintf("      - containerPort: %d\n        hostPort: %d\n", 30080+i, 8080+i)
		if l != "" {
			cfg += "        " + l + "\n"
		}
		cfg += "        protocol: TCP\n"
	}
	return []byte(cfg)
}

// 🔴 THE REFUSAL HAS TO BE SHOWN A CONFIG THE CHECKED-IN FILE NEVER IS. The embedded config
// always carries the loopback line on every mapping, so a test that only reads it passes with
// the count check deleted. A mapping that does not bind exactly the loopback line --expose-lan
// swaps is refused whichever way the install was asked to publish: one with no listenAddress
// (kind binds it on every interface), the wildcard, an empty address, or an IPv6 loopback the
// swap would leave untouched.
func TestKindClusterConfigRefusesAMappingWithoutLoopback(t *testing.T) {
	for _, c := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"bare", rawKindConfig(kindLoopbackListen, ""), "publishes 2 host ports but 1"},
		{"wildcard", rawKindConfig(kindLoopbackListen, kindLANListen), "publishes 2 host ports but 1"},
		{"empty", rawKindConfig(kindLoopbackListen, `listenAddress: ""`), "publishes 2 host ports but 1"},
		{"ipv6 loopback", rawKindConfig(kindLoopbackListen, `listenAddress: "::1"`), "publishes 2 host ports but 1"},
		{"all bare", rawKindConfig("", ""), "publishes 2 host ports but 0"},
		{"commented loopback line cannot make up for a bare mapping", append(rawKindConfig(""), "        # "+kindLoopbackListen+"\n"...), "publishes 1 host ports but 0"},
	} {
		for _, exposeLAN := range []bool{false, true} {
			cfg, err := kindClusterConfigFrom(c.raw, exposeLAN)
			if err == nil {
				t.Errorf("%s, exposeLAN=%v: accepted, returned\n%s", c.name, exposeLAN, cfg)
				continue
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s, exposeLAN=%v: error %q does not name %q", c.name, exposeLAN, err, c.want)
			}
			if cfg != nil {
				t.Errorf("%s, exposeLAN=%v: refused but still returned a config", c.name, exposeLAN)
			}
		}
	}
}

// The control: every mapping on the loopback line passes, stays on loopback by default, and
// --expose-lan moves every one of them, not just the first, to the wildcard. The cluster name
// is left to --name either way.
func TestKindClusterConfigAcceptsLoopbackMappingsAndExposesThemAllOnRequest(t *testing.T) {
	raw := rawKindConfig(kindLoopbackListen, kindLoopbackListen)
	for _, c := range []struct {
		exposeLAN bool
		want      string
	}{{false, "127.0.0.1"}, {true, "0.0.0.0"}} {
		cfg, err := kindClusterConfigFrom(raw, c.exposeLAN)
		if err != nil {
			t.Fatalf("exposeLAN=%v: %v", c.exposeLAN, err)
		}
		got := listenAddresses(t, cfg)
		if len(got) != 2 {
			t.Fatalf("exposeLAN=%v: %d host ports published, want 2", c.exposeLAN, len(got))
		}
		for port, addr := range got {
			if addr != c.want {
				t.Errorf("exposeLAN=%v: host port %d is published on %q, want %q", c.exposeLAN, port, addr, c.want)
			}
		}
		if strings.Contains(string(cfg), "name: raw") {
			t.Errorf("exposeLAN=%v: the cluster name was not stripped", c.exposeLAN)
		}
	}
}

// A comment is not part of what kind reads. A commented-out hostPort is not a mapping (it must
// not turn a clean config into a refusal), and a commented-out listenAddress satisfies nothing.
func TestKindClusterConfigJudgesTheParsedMappingsNotTheText(t *testing.T) {
	loopbackWithCommentedPort := append(rawKindConfig(kindLoopbackListen), "      # - hostPort: 9999\n"...)
	if _, err := kindClusterConfigFrom(loopbackWithCommentedPort, false); err != nil {
		t.Errorf("a commented-out mapping made a clean config refuse: %v", err)
	}
	withStrayComment := append(rawKindConfig(kindLoopbackListen), "# "+kindLoopbackListen+"\n"...)
	if _, err := kindClusterConfigFrom(withStrayComment, false); err != nil {
		t.Errorf("a stray commented line made a clean config refuse: %v", err)
	}
	// the commented listenAddress sits inside the mapping that has no real one
	bare := []byte("apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\nnodes:\n  - role: control-plane\n" +
		"    extraPortMappings:\n      - containerPort: 80\n        hostPort: 80\n        # " + kindLoopbackListen + "\n")
	if cfg, err := kindClusterConfigFrom(bare, false); err == nil {
		t.Errorf("a commented-out listenAddress satisfied the guard, returned\n%s", cfg)
	}
	// a hostPort inside a string is not a mapping either
	inString := []byte("apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\ncontainerdConfigPatches:\n  - |-\n    hostPort: 1\n" +
		"nodes:\n  - role: control-plane\n    extraPortMappings:\n      - containerPort: 80\n        hostPort: 80\n        " + kindLoopbackListen + "\n")
	if _, err := kindClusterConfigFrom(inString, false); err != nil {
		t.Errorf("text inside a string counted as a mapping: %v", err)
	}
}

// Every node's mappings are judged, not just the first node's, and --expose-lan moves all of
// them.
func TestKindClusterConfigJudgesEveryNode(t *testing.T) {
	node := func(role, port, listen string) string {
		s := "  - role: " + role + "\n    extraPortMappings:\n      - containerPort: 80\n        hostPort: " + port + "\n"
		if listen != "" {
			s += "        " + listen + "\n"
		}
		return s
	}
	head := "apiVersion: kind.x-k8s.io/v1alpha4\nkind: Cluster\nnodes:\n"
	if cfg, err := kindClusterConfigFrom([]byte(head+node("control-plane", "80", kindLoopbackListen)+node("worker", "81", "")), false); err == nil {
		t.Errorf("a bare mapping on the second node was accepted:\n%s", cfg)
	}
	ok := []byte(head + node("control-plane", "80", kindLoopbackListen) + node("worker", "81", kindLoopbackListen))
	cfg, err := kindClusterConfigFrom(ok, true)
	if err != nil {
		t.Fatal(err)
	}
	got := listenAddresses(t, cfg)
	if len(got) != 2 {
		t.Fatalf("%d host ports published, want 2", len(got))
	}
	for port, addr := range got {
		if addr != "0.0.0.0" {
			t.Errorf("host port %d is published on %q, want 0.0.0.0", port, addr)
		}
	}
}

// networking.apiServerAddress, when a hand-edited config sets it, must stay loopback.
func TestKindClusterConfigRefusesANonLoopbackAPIServer(t *testing.T) {
	with := func(addr string) []byte {
		return append([]byte("networking:\n  apiServerAddress: "+addr+"\n"), rawKindConfig(kindLoopbackListen)...)
	}
	for _, c := range []struct {
		addr string
		ok   bool
	}{{`"0.0.0.0"`, false}, {`"192.168.1.5"`, false}, {`"localhost"`, false}, {`"127.0.0.1"`, true}, {`"::1"`, true}} {
		for _, exposeLAN := range []bool{false, true} {
			cfg, err := kindClusterConfigFrom(with(c.addr), exposeLAN)
			if c.ok && err != nil {
				t.Errorf("apiServerAddress %s, exposeLAN=%v: refused: %v", c.addr, exposeLAN, err)
			}
			if !c.ok && err == nil {
				t.Errorf("apiServerAddress %s, exposeLAN=%v: accepted, returned\n%s", c.addr, exposeLAN, cfg)
			}
		}
	}
}
