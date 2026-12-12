// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cleanPlan(t *testing.T) (plan, map[string]any) {
	t.Helper()
	want := map[string]any{
		"cluster_id":   "projects/example-project/locations/us-central1-a/clusters/dcf-example",
		"cluster_name": "dcf-example",
		"location":     "us-central1-a",
		"pool_names":   []any{"database", "services"},
	}
	p := plan{
		Resources: []resourceChange{
			{Address: cluster, Mode: "managed", Change: change{Actions: []string{"no-op"}}},
			{Address: database, Mode: "managed", Change: change{Actions: []string{"no-op"}}},
			{Address: services, Mode: "managed", Change: change{Actions: []string{"no-op"}}},
		},
	}
	p.Planned.Outputs = make(map[string]struct {
		Value json.RawMessage `json:"value"`
	})
	for key, value := range want {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		p.Planned.Outputs[key] = struct {
			Value json.RawMessage `json:"value"`
		}{Value: raw}
	}
	return p, want
}

func TestJudgeRequiresCompleteNoOp(t *testing.T) {
	p, want := cleanPlan(t)
	if err := judge(p, 0, want); err != nil {
		t.Fatalf("clean plan failed: %v", err)
	}
	cases := []struct {
		name string
		edit func(*plan)
		exit int
		want string
	}{
		{"in-place-update", func(p *plan) { p.Resources[1].Change.Actions = []string{"update"} }, 0, database + " has actions"},
		{"replacement-path", func(p *plan) { p.Resources[1].Change.ReplacePaths = json.RawMessage(`[["node_config"]]`) }, 0, "replacement paths"},
		{"null-replacement-paths", func(p *plan) { p.Resources[1].Change.ReplacePaths = json.RawMessage(`null`) }, 0, "replacement paths"},
		{"previous-address", func(p *plan) { p.Resources[1].PreviousAddress = json.RawMessage(`"google_container_node_pool.old"`) }, 0, "moved"},
		{"missing-resource", func(p *plan) { p.Resources = p.Resources[:2] }, 0, "missing resource"},
		{"extra-resource", func(p *plan) {
			p.Resources = append(p.Resources, resourceChange{Address: "terraform_data.extra", Mode: "managed"})
		}, 0, "unexpected"},
		{"duplicate-resource", func(p *plan) { p.Resources = append(p.Resources, p.Resources[1]) }, 0, "duplicate"},
		{"data-resource", func(p *plan) { p.Resources[1].Mode = "data" }, 0, "data resource"},
		{"empty-plan", func(p *plan) { *p = plan{} }, 0, "missing resource"},
		{"removed-output", func(p *plan) { delete(p.Planned.Outputs, "location") }, 0, "outputs"},
		{"added-output", func(p *plan) { p.Planned.Outputs["extra"] = p.Planned.Outputs["location"] }, 0, "outputs"},
		{"renamed-output", func(p *plan) {
			p.Planned.Outputs["renamed"] = p.Planned.Outputs["location"]
			delete(p.Planned.Outputs, "location")
		}, 0, "output location"},
		{"changed-output", func(p *plan) { p.Planned.Outputs["location"] = p.Planned.Outputs["cluster_name"] }, 0, "output location"},
		{"changed-exit", func(*plan) {}, 2, "exited 2"},
		{"error-exit", func(*plan) {}, 1, "exited 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, want := cleanPlan(t)
			tc.edit(&p)
			if err := judge(p, tc.exit, want); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("judge = %v, want rejection naming %q", err, tc.want)
			}
		})
	}
}

func TestNegativeControlRequiresPlantedDrift(t *testing.T) {
	p, want := cleanPlan(t)
	p.Resources[1].Change = change{
		Actions: []string{"update"},
		Before:  map[string]any{"node_count": float64(3)},
		After:   map[string]any{"node_count": float64(4)},
	}
	if err := negativeControl(p, 2, want); err != nil {
		t.Fatalf("3 -> 4 plant failed: %v", err)
	}
	p.Resources[2].Change.Actions = []string{"update"}
	if err := negativeControl(p, 2, want); err == nil {
		t.Error("an unrelated update passed the negative control")
	}
	p.Resources[2].Change.Actions = []string{"no-op"}
	if err := negativeControl(p, 1, want); err == nil {
		t.Error("planning error passed the negative control")
	}
	other := p.Resources[2]
	p.Resources[2].Change = p.Resources[1].Change
	p.Resources[1].Change = other.Change
	if err := negativeControl(p, 2, want); err == nil {
		t.Error("services pool update passed the negative control")
	}
	p.Resources[1].Change = p.Resources[2].Change
	p.Resources[2] = other
	p.Resources[1].Change.After["node_count"] = float64(5)
	if err := negativeControl(p, 2, want); err == nil {
		t.Error("3 -> 5 passed the negative control")
	}
	p.Resources[1].Change.After["node_count"] = float64(4)
	p.Resources[1].Change.Actions = []string{"delete", "create"}
	if err := negativeControl(p, 2, want); err == nil {
		t.Error("replacement passed the negative control")
	}
}

func putJSON(t *testing.T, file string, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func TestVerifyFixtureEvidence(t *testing.T) {
	release := t.TempDir()
	root := filepath.Join(release, "gke-gcs")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	_, want := cleanPlan(t)
	hashes := map[string]string{}
	envelope := map[string]string{"encryption_version": "v0", "encrypted_data": "evidence"}
	for name, data := range map[string]any{
		"addresses.json": addresses, "outputs.json": want,
		"cluster.state.json": envelope, "inputs.vars.json": map[string]any{"database_node_count": 3},
	} {
		hashes[name] = putJSON(t, filepath.Join(root, name), data)
	}
	m := manifest{"v1.15.0", "baseline-commit", "1.10.10", "8.4.0", map[string]map[string]string{"gke-gcs": hashes}}
	manifestPath := filepath.Join(release, "manifest.json")
	putJSON(t, manifestPath, m)
	check := func(tag, commit, tofu, google string, roots []string, message string) {
		t.Helper()
		err := verifyFixtures(release, tag, commit, tofu, google, roots)
		if message == "" {
			if err != nil {
				t.Fatalf("valid fixture failed: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("fixture verdict = %v, want %q", err, message)
		}
	}
	roots := []string{"gke-gcs"}
	check(m.Tag, m.Commit, m.Tofu, m.Google, roots, "")
	check("v1.16.0", m.Commit, m.Tofu, m.Google, roots, "stale")
	check(m.Tag, "retagged", m.Tofu, m.Google, roots, "stale")
	check(m.Tag, m.Commit, "1.10.9", m.Google, roots, "stale")
	check(m.Tag, m.Commit, m.Tofu, "8.3.0", roots, "stale")
	check(m.Tag, m.Commit, m.Tofu, m.Google, []string{"gke-gcs", "gke-pg"}, "coverage")
	check(m.Tag, m.Commit, m.Tofu, m.Google, []string{"gke-pg"}, "gke-pg")

	inputs := filepath.Join(root, "inputs.vars.json")
	putJSON(t, inputs, map[string]any{"database_node_count": 4})
	check(m.Tag, m.Commit, m.Tofu, m.Google, roots, "SHA-256")
	if err := os.Remove(inputs); err != nil {
		t.Fatal(err)
	}
	check(m.Tag, m.Commit, m.Tofu, m.Google, roots, "must record exactly")
	hashes["inputs.vars.json"] = putJSON(t, inputs, map[string]any{"database_node_count": 3})

	state := filepath.Join(root, "cluster.state.json")
	hashes["cluster.state.json"] = putJSON(t, state, map[string]any{"serial": 1})
	putJSON(t, manifestPath, m)
	check(m.Tag, m.Commit, m.Tofu, m.Google, roots, "encryption envelope")
	hashes["cluster.state.json"] = putJSON(t, state, envelope)
	hashes["addresses.json"] = putJSON(t, filepath.Join(root, "addresses.json"), addresses[:2])
	putJSON(t, manifestPath, m)
	check(m.Tag, m.Commit, m.Tofu, m.Google, roots, "fixture addresses")
}

func TestRunRejectsUnparsablePlan(t *testing.T) {
	dir := t.TempDir()
	_, want := cleanPlan(t)
	putJSON(t, filepath.Join(dir, "addresses.json"), addresses)
	putJSON(t, filepath.Join(dir, "outputs.json"), want)
	path := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"plan", dir, path, "0"}); err == nil || !strings.Contains(err.Error(), "unexpected end") {
		t.Fatalf("unparsable plan verdict = %v", err)
	}
}
