// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "fmt"

// Device-management took 240s on PG16 and 133s on TimescaleDB next in the
// archived Dec 11–12 Actions logs. Pair the fleet suite (120s on TimescaleDB
// next) with the remaining chains. Moving device-state (10–16s) to replay
// balances the smaller gap left by the device-management controls.
var replayParts = map[string][]string{
	"replay": {"device-management", "device-state"},
	"replay-fleet": {
		"ai-inference", "automation", "command-delivery", "dashboard-management",
		"event-management", "event-processing", "notification-management",
		"outbound-connectors", "update-management", "user-management", "fleet",
	},
}

func selectReplayPart(part string, universe []area, parts map[string][]string) ([]area, error) {
	if len(parts) != 2 || len(parts["replay"]) == 0 || len(parts["replay-fleet"]) == 0 {
		return nil, fmt.Errorf("expected exactly the two nonempty scheduled replay parts")
	}
	if _, exists := parts[part]; !exists {
		return nil, fmt.Errorf("unknown replay part %q", part)
	}
	assignment := make(map[string]string, len(universe))
	for name, names := range parts {
		for _, a := range names {
			if previous, exists := assignment[a]; exists {
				return nil, fmt.Errorf("replay area %q assigned twice (%s and %s)", a, previous, name)
			}
			assignment[a] = name
		}
	}
	var selected []area
	for _, a := range universe {
		name, exists := assignment[a.name]
		if !exists {
			return nil, fmt.Errorf("replay area %q has no assignment or is duplicated in the registry", a.name)
		}
		delete(assignment, a.name)
		if name == part {
			selected = append(selected, a)
		}
	}
	if len(assignment) > 0 {
		return nil, fmt.Errorf("replay assignments for unregistered areas: %v", assignment)
	}
	return selected, nil
}
