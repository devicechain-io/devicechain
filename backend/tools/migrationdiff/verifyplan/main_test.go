// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"testing"
)

func TestStagePartition(t *testing.T) {
	var implemented []string
	parts := map[string]bool{}
	for _, s := range manifest {
		implemented = append(implemented, "stage_"+s.name)
		parts[s.part] = true
	}
	var union []string
	for part := range parts {
		stages, err := plan(part, slices.Clone(implemented))
		if err != nil {
			t.Fatal(err)
		}
		union = append(union, stages...)
	}
	all, err := plan("all", slices.Clone(implemented))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(union)
	slices.Sort(all)
	if !slices.Equal(all, union) || len(slices.Compact(union)) != len(all) {
		t.Fatalf("parts %v do not partition local verify %v", union, all)
	}
	if _, err := plan("schema", append(slices.Clone(implemented), "stage_new")); err == nil {
		t.Fatal("accepted an implemented stage missing from the manifest")
	}
	if _, err := plan("schema", slices.Clone(implemented[:len(implemented)-1])); err == nil {
		t.Fatal("accepted a missing implementation")
	}
	if _, err := plan("absent", implemented); err == nil {
		t.Fatal("accepted a part with no work")
	}
}

func TestCompletedParts(t *testing.T) {
	jobs := map[string]job{}
	for _, version := range []string{"migrations", "migrations-pg17", "migrations-timescaledb-next"} {
		outputs := map[string]string{}
		for _, s := range manifest {
			if outputs[s.part] != "" {
				outputs[s.part] += " "
			}
			outputs[s.part] += s.name
		}
		jobs[version] = job{"success", outputs}
	}
	if err := complete(jobs); err != nil {
		t.Fatal(err)
	}
	for name, good := range jobs {
		for _, result := range []string{"skipped", "cancelled", "failure"} {
			jobs[name] = job{result, good.Outputs}
			if err := complete(jobs); err == nil {
				t.Fatalf("accepted %s result %s", name, result)
			}
		}
		jobs[name] = good
		for part, stages := range good.Outputs {
			good.Outputs[part] = ""
			if err := complete(jobs); err == nil {
				t.Fatalf("accepted a successful matrix with %s/%s missing", name, part)
			}
			good.Outputs[part] = stages + " " + stages
			if err := complete(jobs); err == nil {
				t.Fatalf("accepted repeated stages for %s/%s", name, part)
			}
			good.Outputs[part] = stages
		}
	}
}
