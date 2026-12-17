// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cidiagnostics

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIntegrationFailureDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the integration runner uses Linux shell tools")
	}

	root := t.TempDir()
	for _, dir := range []string{"hack", "fixture"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"integration-tests.sh", "list-workspace-modules.sh", "ci-test-inventory.py", "silent-skip-allowlist.txt"} {
		path := filepath.Join("hack", name)
		data, err := os.ReadFile(filepath.Join("../../../..", path))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		"go.work":                           "go 1.27\nuse ./fixture\n",
		"fixture/go.mod":                    "module example.com/ci-diagnostics\ngo 1.27\n",
		"fixture/fixture.go":                "package fixture\n",
		"fixture/integration_plant_test.go": integrationPlant,
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "git", "init", "-q", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("initializing the test workspace: %v\n%s", err, out)
	}
	t.Setenv("GOWORK", filepath.Join(root, "go.work"))
	t.Setenv("GOFLAGS", "")
	t.Setenv("DC_IT_PGHOST", "127.0.0.1")
	if plan, ok := os.LookupEnv("DC_IT_PLAN"); ok {
		t.Cleanup(func() { _ = os.Setenv("DC_IT_PLAN", plan) })
		if err := os.Unsetenv("DC_IT_PLAN"); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		plant string
		code  int
		want  []string
	}{
		{"failure", 1, []string{"failed: example.com/ci-diagnostics TestPlanted/failure", "First test failure:\n--- FAIL: TestPlanted (", "planted assertion"}},
		{"hang", 1, []string{"unfinished: example.com/ci-diagnostics TestPlanted/hang", "First panic or runtime fatal error:\npanic: test timed out"}},
		{"green", 0, []string{"INTEGRATION_OVERALL_RC=0"}},
	} {
		t.Run(tc.plant, func(t *testing.T) {
			t.Setenv("DC_DIAGNOSTICS_PLANT", tc.plant)
			cmd := exec.CommandContext(t.Context(), "bash", "hack/integration-tests.sh", "--no-container", "--modules", "fixture")
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); (err == nil && tc.code != 0) || (err != nil && (!ok || exit.ExitCode() != tc.code)) {
				t.Fatalf("runner error = %v, want exit %d\n%s", err, tc.code, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("missing %q in runner output:\n%s", want, out)
				}
			}
			if tc.code == 0 && strings.Contains(string(out), "---- failures in") {
				t.Errorf("green run printed failure diagnostics:\n%s", out)
			}
			for _, line := range strings.Split(string(out), "\n") {
				if strings.HasPrefix(line, "  failed: ") || strings.HasPrefix(line, "  unfinished: ") || strings.HasPrefix(line, "  First ") || strings.HasPrefix(line, "INTEGRATION_OVERALL_RC=") {
					t.Log(line)
				}
			}
		})
	}
}

const integrationPlant = `// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package fixture

import (
	"flag"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	flag.Parse()
	if os.Getenv("DC_DIAGNOSTICS_PLANT") == "hang" {
		if err := flag.Set("test.timeout", "200ms"); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

func TestPlanted(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		if os.Getenv("DC_DIAGNOSTICS_PLANT") == "failure" {
			t.Fatal("planted assertion")
		}
	})
	t.Run("hang", func(t *testing.T) {
		if os.Getenv("DC_DIAGNOSTICS_PLANT") == "hang" {
			<-make(chan struct{})
		}
	})
}
`
