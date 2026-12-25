// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	yaml "sigs.k8s.io/yaml/goyaml.v3"
)

func TestWithDockerHubMirror(t *testing.T) {
	base, err := kindClusterConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	out, err := withDockerHubMirror(base, "mirror.gcr.io")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Patches []string `yaml:"containerdConfigPatches"`
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Patches) != 2 || !strings.Contains(cfg.Patches[0], "localhost:5000") {
		t.Fatalf("the existing localhost:5000 patch must survive, got %q", cfg.Patches)
	}
	if !strings.Contains(cfg.Patches[1], `mirrors."docker.io"`) ||
		!strings.Contains(cfg.Patches[1], `["https://mirror.gcr.io", "https://registry-1.docker.io"]`) {
		t.Fatalf("docker.io patch missing or wrong: %q", cfg.Patches[1])
	}
	// The default config, with no env set, carries no docker.io mirror.
	if strings.Contains(string(base), "docker.io") {
		t.Fatal("the default kind config must not mirror docker.io")
	}
}

func TestWithDockerHubMirrorRefusesNonHost(t *testing.T) {
	base, _ := kindClusterConfig(false)
	for _, h := range []string{`a"b`, "x\ny", "mirror.gcr.io/path", "a b"} {
		if _, err := withDockerHubMirror(base, h); err == nil {
			t.Errorf("host %q must be refused", h)
		}
	}
}
