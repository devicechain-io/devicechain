// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestCIHandsOneBaselineToShallowJobs(t *testing.T) {
	src, err := os.ReadFile("../../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Env     map[string]string
			Outputs map[string]string
			Needs   any
			Steps   []struct {
				ID   string
				Uses string
				If   string
				Run  string
				With map[string]string
			}
		}
	}
	if err := yaml.Unmarshal(src, &workflow); err != nil {
		t.Fatal(err)
	}
	discover := workflow.Jobs["discover"]
	if got := discover.Outputs["baseline_tag"]; got != "${{ steps.baseline.outputs.tag }}" {
		t.Errorf("discover baseline_tag output = %q", got)
	}
	resolutions := 0
	fullHistory := false
	for name, job := range workflow.Jobs {
		for _, step := range job.Steps {
			if name == "discover" && strings.HasPrefix(step.Uses, "actions/checkout@") {
				fullHistory = step.With["fetch-depth"] == "0"
			}
			if !strings.Contains(step.Run, "hack/fleet-baseline-tag.sh") {
				continue
			}
			resolutions += strings.Count(step.Run, "hack/fleet-baseline-tag.sh")
			if name != "discover" || step.ID != "baseline" || !fullHistory {
				t.Errorf("baseline resolved by %s/%s without the discover full-history checkout", name, step.ID)
			}
			got := strings.Join(strings.Fields(step.If), " ")
			// The guarantee: an explicit DC_BASELINE_TAG wins, and the resolver only
			// runs when something selected needs it - not the exact expression.
			if !strings.Contains(got, "vars.DC_BASELINE_TAG == ''") || !strings.Contains(got, "steps.select.outputs") {
				t.Errorf("baseline resolver condition = %q must honour DC_BASELINE_TAG and depend on the selection", got)
			}
			if name == "discover" && step.ID == "baseline" {
				t.Run("discover publishes only a successful selection", func(t *testing.T) {
					testBaselineStep(t, step.Run)
				})
			}
		}
	}
	if resolutions != 1 {
		t.Errorf("CI resolves the baseline %d times, want once", resolutions)
	}
	for _, name := range []string{"go", "integration", "integration-pg17"} {
		job := workflow.Jobs[name]
		if !needsDiscover(job.Needs) {
			t.Errorf("%s needs = %v, want discover", name, job.Needs)
		}
		const want = "${{ vars.DC_BASELINE_TAG || needs.discover.outputs.baseline_tag }}"
		if got := job.Env["DC_BASELINE_TAG"]; got != want {
			t.Errorf("%s DC_BASELINE_TAG = %q, want %q", name, got, want)
		}
		fetchTags := false
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/checkout@") {
				fetchTags = step.With["fetch-tags"] == "true"
			}
		}
		if !fetchTags {
			t.Errorf("%s checkout must fetch the tag ref selected by discover", name)
		}
	}
}

func testBaselineStep(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the discover job runs Bash in Linux CI")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "hack"), 0o755); err != nil {
		t.Fatal(err)
	}
	selector := filepath.Join(dir, "hack", "fleet-baseline-tag.sh")
	output := filepath.Join(dir, "outputs")
	t.Setenv("GITHUB_OUTPUT", output)
	for _, tt := range []struct {
		name, command, output string
		fails                 bool
	}{
		{name: "selection succeeds", command: "printf 'v1.12.3\\n'", output: "tag=v1.12.3\n"},
		{name: "selector fails", command: "exit 1", fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(selector, []byte("#!/usr/bin/env bash\n"+tt.command+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(output, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Dir = dir
			log, err := cmd.CombinedOutput()
			if (err != nil) != tt.fails {
				t.Fatalf("resolver error = %v, want failure %t\n%s", err, tt.fails, log)
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != tt.output {
				t.Fatalf("discover output = %q, want %q", data, tt.output)
			}
		})
	}
}

func needsDiscover(needs any) bool {
	switch v := needs.(type) {
	case string:
		return v == "discover"
	case []any:
		for _, n := range v {
			if n == "discover" {
				return true
			}
		}
	}
	return false
}
