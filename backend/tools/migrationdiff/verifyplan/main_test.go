// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"maps"
	"slices"
	"strings"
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
	jobs := map[string]job{"discover": {"success", map[string]string{"migrations": "true", "postgres_scope": "full"}}}
	for _, version := range []string{"migrations", "migrations-pg17", "migrations-timescaledb-next"} {
		outputs := map[string]string{
			"schema":             "goldens coverage migration_tests guest rollout_fence instance_logins",
			"replay":             "replay bulk_change claims_journal effect_permit protocol_storage",
			"replay-fleet":       "replay_remaining fleetpg",
			"planner":            "snapshot_planner",
			"replay-count":       "bulk_change=15 fleet_ota=3",
			"replay-fleet-count": "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41",
		}
		jobs[version] = job{"success", outputs}
	}
	if err := complete(jobs); err != nil {
		t.Fatal(err)
	}
	for name, good := range jobs {
		if name == "discover" {
			continue
		}
		for _, result := range []string{"skipped", "cancelled", "failure", "unknown"} {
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
	pg17 := "migrations-pg17"
	next := "migrations-timescaledb-next"
	pinnedOnly := maps.Clone(jobs)
	pinnedOnly[pg17], pinnedOnly[next] = job{Result: "skipped"}, job{Result: "skipped"}
	for _, tc := range []struct {
		name, scope, want string
		jobs              map[string]job
	}{
		{"release PR full", "full-pr", "", jobs},
		{"main PR pinned only", "main-pr", "", pinnedOnly},
		{"full run refuses PR skips", "full", pg17 + ` result "skipped"`, pinnedOnly},
		{"release PR refuses main PR skips", "full-pr", pg17 + ` result "skipped"`, pinnedOnly},
		{"main PR requires explicit skips", "main-pr", pg17 + ` result "success"`, jobs},
		{"missing scope", "", "unexpected PostgreSQL scope", jobs},
		{"cache warm-up", "cache-warm", "unexpected PostgreSQL scope", jobs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := maps.Clone(tc.jobs)
			fixture["discover"] = job{"success", map[string]string{"migrations": "true", "postgres_scope": tc.scope}}
			err := complete(fixture)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("complete returned %v, expected %q", err, tc.want)
			}
		})
	}
	delete(jobs, next)
	if err := complete(jobs); err == nil {
		t.Fatal("merge group passed without a TimescaleDB next result")
	}
}

func TestReplayCompletion(t *testing.T) {
	const witnesses = "bulk_change\nclaims_journal\neffect_permit\nprotocol_storage"
	for _, tc := range []struct {
		name, replayStatus, witnessStatus, replayStages, witnessStages string
		ok                                                             bool
	}{
		{"both workers complete", "0", "0", "replay", witnesses, true},
		{"replay failed", "1", "0", "replay", witnesses, false},
		{"witness failed", "0", "1", "replay", witnesses, false},
		{"witness status missing", "0", "", "replay", witnesses, false},
		{"replay receipt missing", "0", "0", "", witnesses, false},
		{"witness receipt missing", "0", "0", "replay", "", false},
		{"incomplete witnesses", "0", "0", "replay", "bulk_change claims_journal effect_permit", false},
		{"duplicate witness", "0", "0", "replay", witnesses + "\neffect_permit", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := replayComplete(tc.replayStatus, tc.witnessStatus, tc.replayStages, tc.witnessStages)
			if (err == nil) != tc.ok {
				t.Fatalf("replay completion error = %v, success expected: %t", err, tc.ok)
			}
		})
	}
}

func TestFleetPGTotal(t *testing.T) {
	for _, tc := range []struct {
		name, replay, fleet, want string
	}{
		{"both receipts", "bulk_change=15 fleet_ota=3", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41", ""},
		{"missing shard", "", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41", "missing FleetPG counts"},
		{"missing package", "bulk_change=15 fleet_ota=3", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14", "missing FleetPG counts"},
		{"missing OTA suite", "bulk_change=15", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41", "missing FleetPG counts for map[fleet_ota:"},
		{"duplicate package", "bulk_change=15 fleet_ota=3", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41 schema=11", "invalid FleetPG count"},
		{"zero", "bulk_change=0 fleet_ota=3", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41", "invalid FleetPG count"},
		{"malformed", "bulk_change=missing fleet_ota=3", "schema=11 provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41", "invalid FleetPG count"},
		{"wrong shard", "bulk_change=15 fleet_ota=3 schema=11", "provider=23 usage=1 writerslot=59 opjournal=14 commitpoint=41", "invalid FleetPG count"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fleetPGTotal(map[string]string{"replay-count": tc.replay, "replay-fleet-count": tc.fleet})
			if tc.want == "" {
				if err != nil || got != 167 {
					t.Fatalf("got %d, %v; want 167 passes across both replay parts", got, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want %q", err, tc.want)
			}
		})
	}
}
