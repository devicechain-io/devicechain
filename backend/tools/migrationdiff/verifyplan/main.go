// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// verifyplan partitions the stages implemented by migration-diff.sh and checks
// the stage names reported by each completed matrix leg.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

type stage struct {
	part string
	name string
}

// Order is the execution order for local verify. Goldens and coverage share a
// database. The unfiltered integration invocation includes previous-release
// writers, the purge drill and any future integration test in migrationdiff.
var manifest = []stage{
	{"schema", "goldens"},
	{"schema", "coverage"},
	{"replay", "replay"},
	{"replay-fleet", "replay_remaining"},
	{"schema", "migration_tests"},
	{"schema", "guest"},
	{"replay-fleet", "fleetpg"},
	{"replay", "bulk_change"},
	{"planner", "snapshot_planner"},
	{"schema", "rollout_fence"},
	{"replay", "claims_journal"},
	{"replay", "effect_permit"},
	{"replay", "protocol_storage"},
	{"schema", "instance_logins"},
}

func plan(part string, implemented []string) ([]string, error) {
	// Compare with the executable stage functions, including on a partial run.
	var names, selected []string
	for _, s := range manifest {
		names = append(names, "stage_"+s.name)
		if part == "all" || part == s.part {
			selected = append(selected, s.name)
		}
	}
	slices.Sort(names)
	slices.Sort(implemented)
	if !slices.Equal(names, implemented) {
		return nil, fmt.Errorf("stage manifest %v differs from implemented stages %v", names, implemented)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("empty or unknown verify part %q", part)
	}
	return selected, nil
}

func replayComplete(replayStatus, witnessStatus, replayStages, witnessStages string) error {
	if replayStatus != "0" || witnessStatus != "0" {
		return fmt.Errorf("verify workers failed: replay exit %s, witnesses exit %s", replayStatus, witnessStatus)
	}
	var witnesses []string
	for _, s := range manifest {
		if s.part == "replay" && s.name != "replay" {
			witnesses = append(witnesses, s.name)
		}
	}
	if replayStages != "replay" || !slices.Equal(strings.Fields(witnessStages), witnesses) {
		return fmt.Errorf("incomplete verify workers: replay reported %q, witnesses reported %q", replayStages, witnessStages)
	}
	return nil
}

type job struct {
	Result  string
	Outputs map[string]string
}

func complete(jobs map[string]job) error {
	discover := jobs["discover"]
	if discover.Result != "success" || discover.Outputs["migrations"] != "true" {
		return fmt.Errorf("discover did not select migration verification")
	}
	scope := discover.Outputs["postgres_scope"]
	switch scope {
	case "main-pr", "full-pr", "full":
	default:
		return fmt.Errorf("unexpected PostgreSQL scope for migration verification: %q", scope)
	}
	if len(jobs) != 4 {
		return fmt.Errorf("expected discovery and three migration results, got %d results", len(jobs))
	}
	expected := map[string][]string{}
	for _, s := range manifest {
		expected[s.part] = append(expected[s.part], s.name)
	}
	for _, version := range []string{"migrations", "migrations-pg17", "migrations-timescaledb-next"} {
		j := jobs[version]
		want := "success"
		if scope == "main-pr" && version != "migrations" {
			want = "skipped"
		}
		if j.Result != want {
			return fmt.Errorf("%s result %q, expected %q", version, j.Result, want)
		}
		for key, value := range j.Outputs {
			if expected[key] == nil && key != "replay-count" && key != "replay-fleet-count" {
				return fmt.Errorf("%s unexpected receipt %q", version, key)
			}
			if want == "skipped" && value != "" {
				return fmt.Errorf("%s reported a receipt for a skipped matrix", version)
			}
		}
		if want == "skipped" {
			continue
		}
		for part, stages := range expected {
			if got := j.Outputs[part]; got != strings.Join(stages, " ") {
				return fmt.Errorf("%s/%s reported %q, expected %v", version, part, got, stages)
			}
		}
		total, err := fleetPGTotal(j.Outputs)
		if err != nil {
			return fmt.Errorf("%s: %w", version, err)
		}
		fmt.Printf("%s: %d TestFleetPG* passes across replay parts\n", version, total)
	}
	return nil
}

func fleetPGTotal(outputs map[string]string) (uint64, error) {
	// Each count comes from the existing package/prefix check after its floor and
	// any exact top-level count pass. Require every source once across both jobs.
	want := map[string]string{
		"bulk_change": "replay-count",
		"fleet_ota":   "replay-count",
		"schema":      "replay-fleet-count",
		"provider":    "replay-fleet-count",
		"writerslot":  "replay-fleet-count",
		"opjournal":   "replay-fleet-count",
		"commitpoint": "replay-fleet-count",
		"usage":       "replay-fleet-count",
	}
	var total uint64
	for _, key := range []string{"replay-count", "replay-fleet-count"} {
		for _, item := range strings.Fields(outputs[key]) {
			suite, count, _ := strings.Cut(item, "=")
			passed, err := strconv.ParseUint(count, 10, 32)
			if want[suite] != key || err != nil || passed == 0 {
				return 0, fmt.Errorf("unexpected or invalid FleetPG count %q in %s", item, key)
			}
			delete(want, suite)
			total += passed
		}
	}
	if len(want) != 0 {
		return 0, fmt.Errorf("missing FleetPG counts for %v", want)
	}
	return total, nil
}

func run(args []string) error {
	if len(args) >= 2 && args[0] == "plan" {
		stages, err := plan(args[1], args[2:])
		if err == nil {
			fmt.Println(strings.Join(stages, " "))
		}
		return err
	}
	if len(args) == 5 && args[0] == "replay-complete" {
		if err := replayComplete(args[1], args[2], args[3], args[4]); err != nil {
			return err
		}
		fmt.Println(args[3])
		fmt.Println(args[4])
		return nil
	}
	if slices.Equal(args, []string{"complete"}) {
		var jobs map[string]job
		if err := json.Unmarshal([]byte(os.Getenv("NEEDS")), &jobs); err != nil {
			return err
		}
		return complete(jobs)
	}
	return fmt.Errorf("usage: verifyplan plan PART STAGE_FUNCTION... | replay-complete REPLAY_STATUS WITNESS_STATUS REPLAY_STAGES WITNESS_STAGES | complete")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
