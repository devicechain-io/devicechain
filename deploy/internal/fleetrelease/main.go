// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// fleetrelease judges fixture evidence for the fleet OpenTofu replay scripts.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
)

const (
	cluster  = "module.gke_cluster.google_container_cluster.this"
	database = `module.gke_cluster.google_container_node_pool.this["database"]`
	services = `module.gke_cluster.google_container_node_pool.this["services"]`
)

var (
	addresses = []string{cluster, database, services}
	outputs   = []string{"cluster_id", "cluster_name", "location", "pool_names"}
	files     = []string{"cluster.state.json", "inputs.vars.json", "addresses.json", "outputs.json"}
)

type change struct {
	Actions      []string        `json:"actions"`
	ReplacePaths json.RawMessage `json:"replace_paths"`
	Before       map[string]any  `json:"before"`
	After        map[string]any  `json:"after"`
}

type resourceChange struct {
	Address         string          `json:"address"`
	Mode            string          `json:"mode"`
	PreviousAddress json.RawMessage `json:"previous_address"`
	Change          change          `json:"change"`
}

type plan struct {
	Resources []resourceChange `json:"resource_changes"`
	Planned   struct {
		Outputs map[string]struct {
			Value json.RawMessage `json:"value"`
		} `json:"outputs"`
	} `json:"planned_values"`
}

type actionError struct {
	address string
	actions []string
}

func (e *actionError) Error() string {
	return fmt.Sprintf("%s has actions %q, want [\"no-op\"]", e.address, e.actions)
}

func readJSON[T any](path string) (T, error) {
	var data T
	raw, err := os.ReadFile(path)
	if err != nil {
		return data, err
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return data, fmt.Errorf("%s: %w", path, err)
	}
	return data, nil
}

func expectedEvidence(dir string) (map[string]any, error) {
	got, err := readJSON[[]string](filepath.Join(dir, "addresses.json"))
	if err != nil {
		return nil, err
	}
	slices.Sort(got)
	if !slices.Equal(got, addresses) {
		return nil, fmt.Errorf("fixture addresses %q, want %q", got, addresses)
	}
	want, err := readJSON[map[string]any](filepath.Join(dir, "outputs.json"))
	if err != nil {
		return nil, err
	}
	if len(want) != len(outputs) {
		return nil, fmt.Errorf("fixture must record exactly %q", outputs)
	}
	for _, name := range outputs {
		if want[name] == nil {
			return nil, fmt.Errorf("missing fixture output %s", name)
		}
	}
	return want, nil
}

func judge(p plan, planExit int, wantOutputs map[string]any) error {
	seen := map[string]bool{}
	for _, resource := range p.Resources {
		address := resource.Address
		if resource.Mode != "managed" || !slices.Contains(addresses, address) || seen[address] {
			return fmt.Errorf("unexpected or duplicate %s resource %s with actions %q", resource.Mode, address, resource.Change.Actions)
		}
		seen[address] = true
		if !slices.Equal(resource.Change.Actions, []string{"no-op"}) {
			return &actionError{address: address, actions: resource.Change.Actions}
		}
		if len(resource.Change.ReplacePaths) != 0 {
			var paths []json.RawMessage
			if json.Unmarshal(resource.Change.ReplacePaths, &paths) != nil || paths == nil || len(paths) != 0 {
				return fmt.Errorf("%s has replacement paths %s", address, resource.Change.ReplacePaths)
			}
		}
		if len(resource.PreviousAddress) != 0 {
			return fmt.Errorf("%s moved from %s", address, resource.PreviousAddress)
		}
	}
	for _, address := range addresses {
		if !seen[address] {
			return fmt.Errorf("missing resource %s", address)
		}
	}
	if len(p.Planned.Outputs) != len(wantOutputs) {
		return fmt.Errorf("plan has %d outputs, want exactly %q", len(p.Planned.Outputs), outputs)
	}
	for _, name := range outputs {
		var got any
		if err := json.Unmarshal(p.Planned.Outputs[name].Value, &got); err != nil || !reflect.DeepEqual(got, wantOutputs[name]) {
			return fmt.Errorf("output %s differs from the release fixture", name)
		}
	}
	if planExit != 0 {
		return fmt.Errorf("OpenTofu plan exited %d, want 0", planExit)
	}
	return nil
}

func negativeControl(p plan, planExit int, wantOutputs map[string]any) error {
	if planExit != 2 {
		return fmt.Errorf("negative control: OpenTofu plan exited %d, want 2", planExit)
	}
	i := slices.IndexFunc(p.Resources, func(r resourceChange) bool { return r.Address == database })
	if i < 0 {
		return fmt.Errorf("negative control: missing %s", database)
	}
	c := p.Resources[i].Change
	if !slices.Equal(c.Actions, []string{"update"}) || c.Before["node_count"] != float64(3) || c.After["node_count"] != float64(4) {
		return fmt.Errorf("negative control: %s has actions %q and node_count %v -> %v, want update 3 -> 4",
			database, c.Actions, c.Before["node_count"], c.After["node_count"])
	}
	var drift *actionError
	err := judge(p, planExit, wantOutputs)
	if !errors.As(err, &drift) || drift.address != database || !slices.Equal(drift.actions, []string{"update"}) {
		return fmt.Errorf("negative control: judge must reject the database pool update, got %v", err)
	}
	p.Resources = slices.Clone(p.Resources)
	p.Resources[i].Change.Actions = []string{"no-op"}
	if err := judge(p, 0, wantOutputs); err != nil {
		return fmt.Errorf("negative control: unexpected additional change: %w", err)
	}
	fmt.Printf("negative control: plan exit 2, node_count 3 -> 4, judge rejected: %s\n", drift)
	return nil
}

type manifest struct {
	Tag    string                       `json:"tag"`
	Commit string                       `json:"commit"`
	Tofu   string                       `json:"opentofu"`
	Google string                       `json:"google"`
	Roots  map[string]map[string]string `json:"roots"`
}

func verifyFixtures(dir, tag, commit, tofu, google string, roots []string) error {
	m, err := readJSON[manifest](filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	if m.Tag != tag || m.Commit != commit || m.Tofu != tofu || m.Google != google {
		return fmt.Errorf("stale fixture manifest for %s (%s), OpenTofu %s / Google %s", tag, commit, tofu, google)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(roots) == 0 || len(m.Roots) != len(roots) || len(entries) != len(roots)+1 {
		return fmt.Errorf("fixture coverage must match discovered fleet roots %q", roots)
	}
	for i, root := range roots {
		if slices.Index(roots, root) != i {
			return fmt.Errorf("duplicate discovered fleet root %s", root)
		}
		hashes := m.Roots[root]
		fixture := filepath.Join(dir, root)
		entries, err := os.ReadDir(fixture)
		if err != nil {
			return err
		}
		if len(hashes) != len(files) || len(entries) != len(files) {
			return fmt.Errorf("%s must record exactly %q", root, files)
		}
		for _, name := range files {
			raw, err := os.ReadFile(filepath.Join(fixture, name))
			if err != nil {
				return err
			}
			if len(raw) == 0 || fmt.Sprintf("%x", sha256.Sum256(raw)) != hashes[name] {
				return fmt.Errorf("%s/%s is empty or has the wrong SHA-256", root, name)
			}
		}
		envelope, err := readJSON[struct {
			Version string `json:"encryption_version"`
			Data    string `json:"encrypted_data"`
		}](filepath.Join(fixture, "cluster.state.json"))
		if err != nil {
			return err
		}
		if envelope.Version == "" || envelope.Data == "" {
			return fmt.Errorf("%s state is missing its encryption envelope", root)
		}
		if _, err := expectedEvidence(fixture); err != nil {
			return fmt.Errorf("%s: %w", root, err)
		}
	}
	return nil
}

func run(args []string) error {
	if len(args) >= 6 && args[0] == "fixtures" {
		return verifyFixtures(args[1], args[2], args[3], args[4], args[5], args[6:])
	}
	if len(args) != 4 || (args[0] != "plan" && args[0] != "negative") {
		return errors.New("expected fixtures DIR TAG COMMIT TOFU GOOGLE ROOT... or plan|negative FIXTURE PLAN_JSON PLAN_EXIT")
	}
	wantOutputs, err := expectedEvidence(args[1])
	if err != nil {
		return err
	}
	p, err := readJSON[plan](args[2])
	if err != nil {
		return err
	}
	planExit, err := strconv.Atoi(args[3])
	if err != nil {
		return err
	}
	if args[0] == "negative" {
		return negativeControl(p, planExit, wantOutputs)
	}
	return judge(p, planExit, wantOutputs)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}
