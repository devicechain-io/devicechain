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

type job struct {
	Result  string
	Outputs map[string]string
}

func complete(jobs map[string]job) error {
	expected := map[string][]string{}
	for _, s := range manifest {
		expected[s.part] = append(expected[s.part], s.name)
	}
	for _, version := range []string{"migrations", "migrations-pg17", "migrations-timescaledb-next"} {
		j := jobs[version]
		if j.Result != "success" {
			return fmt.Errorf("%s result %q", version, j.Result)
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
		"schema":      "replay-fleet-count",
		"provider":    "replay-fleet-count",
		"writerslot":  "replay-fleet-count",
		"opjournal":   "replay-fleet-count",
		"commitpoint": "replay-fleet-count",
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
	if slices.Equal(args, []string{"complete"}) {
		var jobs map[string]job
		if err := json.Unmarshal([]byte(os.Getenv("NEEDS")), &jobs); err != nil {
			return err
		}
		return complete(jobs)
	}
	return fmt.Errorf("usage: verifyplan plan PART STAGE_FUNCTION... | complete")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
