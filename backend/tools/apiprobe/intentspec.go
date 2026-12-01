// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
)

// The publishable target the seed leaves behind, and the two intent specs aimed at it.
//
// The seed already writes everything a publishIntent needs from device-management: the dynamic
// group entity-group-dynamic, published once (so its only version is 1), whose frozen selector
// matches the probe device through the SHARED facet attribute; and the probe profile, whose
// published version declares probeConfigKey as probeValueType, adopted by the device's type. The
// seed does not publish an intent itself (publishesNotCovered says why); the upgrade drill's
// automation stage publishes one at this target on the UPGRADED instance, and these specs are what
// it publishes, printed by `apiprobe intentspec`, so the rig never spells a token the table owns.
//
//	publishable  the declared key at the declared type: device-management observes the target and
//	             the publish goes through, writing one intent_versions row.
//	mismatched   the same group, key and class at a type the members do NOT declare: refused
//	             DECLARED_TYPE_MISMATCH. An EMPTY target would publish it (an empty target is a
//	             status, not a refusal), so the refusal is device-management's word that the group
//	             has at least one member, and that its members declare the key.
const (
	intentSpecPublishable = "publishable"
	intentSpecMismatched  = "mismatched"
)

// probeIntentGroupVersion is the seeded dynamic group's only version: the publish table publishes it
// once (TestThePublishableIntentAimsAtTheSeededTarget holds that).
const probeIntentGroupVersion = 1

// publishableIntentSpec prints the spec of that kind, or an error naming the kinds there are.
func publishableIntentSpec(kind string) (string, error) {
	var value map[string]any
	switch kind {
	case intentSpecPublishable:
		value = map[string]any{"valueType": probeValueType, "value": probeConfigValue}
	case intentSpecMismatched:
		// LONG, which the probe profile does not declare the key as.
		value = map[string]any{"valueType": "LONG", "value": "40"}
	default:
		return "", fmt.Errorf("unknown intent spec %q: want %s or %s", kind, intentSpecPublishable, intentSpecMismatched)
	}
	spec := map[string]any{
		"target": map[string]any{
			"groupToken":   (&state{}).tok("entity-group-dynamic"),
			"groupVersion": probeIntentGroupVersion,
		},
		"point": map[string]any{"configKey": probeConfigKey},
		"value": value,
		"class": "SCHEDULE",
		// Well over the one member the seed matches, and small enough that the tenant's
		// observed-devices quota never refuses it.
		"ceiling": map[string]any{"maxDevices": 10},
		"reconcile": map[string]any{
			"minIntervalSeconds": 60, "maxLinesPerReconcile": 500,
			"maxActuationsPerDevicePerDay": 4, "manualDwellSeconds": 3600,
		},
	}
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func runIntentSpec(argv []string) error {
	if len(argv) != 1 {
		return fmt.Errorf("usage: apiprobe intentspec %s|%s", intentSpecPublishable, intentSpecMismatched)
	}
	s, err := publishableIntentSpec(argv[0])
	if err != nil {
		return err
	}
	fmt.Println(s)
	return nil
}
