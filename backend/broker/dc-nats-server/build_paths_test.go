// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryBuildPathBuildsReproducibly: the broker image must be the same for the same source, so
// that a release which did not change the broker does not roll it (hack/broker-image-reproducible.sh
// proves the two settings achieve that). Each place that builds the image has to set both, and
// they are four different files in three languages, so a fifth path, or an edit to one of these,
// would quietly bring back a per-commit image. This pins each.
//
// It reads files outside this module, which Go's test cache does not track: run it with -count=1,
// as CI does.
func TestEveryBuildPathBuildsReproducibly(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	conditional := []string{
		`GOWORK: ${{ matrix.module == 'backend/broker/dc-nats-server' && 'off' || '' }}`,
		`GOFLAGS: ${{ matrix.module == 'backend/broker/dc-nats-server' && '-buildvcs=false' || '' }}`,
	}
	for _, c := range []struct {
		file  string
		want  []string
		count int
	}{
		// The release's ko build: the image that is published.
		{".github/workflows/release.yml", conditional, 1},
		// CI's image smoke is judged by TestImageSmokeBuildsTheBrokerReproducibly below, which runs it.
		// The local registry build the upgrade drill and every --build bring-up use.
		{"deploy/local/build-images.sh", []string{`build_one "$ROOT/backend/broker/dc-nats-server" "$REGISTRY/dc-nats-server" GOWORK=off GOFLAGS=-buildvcs=false`}, 1},
		// dcctl --build.
		{"backend/cli/bootstrap/brokerimage.go", []string{`var brokerBuildEnv = []string{"GOWORK=off", "GOFLAGS=-buildvcs=false"}`}, 1},
		{"backend/cli/bootstrap/steps.go", []string{`brokerImageName), brokerBuildEnv...)`}, 1},
	} {
		body := read(c.file)
		for _, w := range c.want {
			if n := strings.Count(body, w); n < c.count {
				t.Errorf("%s does not build the broker reproducibly: it lacks %q", c.file, w)
			}
		}
	}
}

// TestToolchainMatchesTheWorkspace: built with GOWORK=off, the broker takes its compiler from its
// own go.mod's toolchain line, not go.work's. The workspace's is the one that moves when a Go patch
// release fixes the standard library (crypto/tls, crypto/x509, net/http), so the broker's must move
// with it, or the one binary every device talks to is the one left on the old compiler. Measured
// before this line existed: a GOWORK=off build on a machine whose default Go was older reported
// dc_broker_info{build="go1.26.0"}.
func TestToolchainMatchesTheWorkspace(t *testing.T) {
	toolchain := func(rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "..", rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "toolchain" {
				return f[1]
			}
		}
		return ""
	}
	work, mod := toolchain("go.work"), toolchain("backend/broker/dc-nats-server/go.mod")
	if work == "" {
		t.Fatal("go.work declares no toolchain; this test has nothing to compare against")
	}
	if mod != work {
		t.Fatalf("the broker's go.mod toolchain is %q, go.work's is %q: move them together", mod, work)
	}
}

// TestImageSmokeBuildsTheBrokerReproducibly runs hack/image-smoke.sh for the broker against stub
// helpers that record the GOWORK and GOFLAGS each ko build is invoked with, and requires both of
// the broker's builds (the generic one and the one the smoke runs) to see the reproducible pair,
// and the other module's build not to.
func TestImageSmokeBuildsTheBrokerReproducibly(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash is required to run hack/image-smoke.sh: %v", err)
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(repo, "hack", "image-smoke.sh"))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(tmp, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(tmp, "builds.log")
	write("hack/image-smoke.sh", string(script))
	write("hack/go-mod-download.sh", "#!/usr/bin/env bash\nexit 0\n")
	write("hack/broker-image-smoke.sh", "#!/usr/bin/env bash\nexit 0\n")
	write("hack/broker-image-reproducible.sh", "#!/usr/bin/env bash\nexit 0\n")
	write("hack/ko-build.sh", "#!/usr/bin/env bash\necho \"$(basename \"$PWD\") GOWORK=${GOWORK-unset} GOFLAGS=${GOFLAGS-unset}\" >> \"$BUILD_LOG\"\necho ko.local/image\n")
	for _, m := range []string{"backend/broker/dc-nats-server", "backend/services/plain"} {
		if err := os.MkdirAll(filepath.Join(tmp, m), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(bash, "hack/image-smoke.sh", "backend/broker/dc-nats-server", "backend/services/plain")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "GITHUB_WORKSPACE="+tmp, "BUILD_LOG="+log, "GOWORK=", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("image-smoke.sh: %v\n%s", err, out)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{
		"dc-nats-server GOWORK=off GOFLAGS=-buildvcs=false",
		"dc-nats-server GOWORK=off GOFLAGS=-buildvcs=false",
		"plain GOWORK= GOFLAGS=",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("ko builds saw %q, want %q", got, want)
	}
}
