// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func campusBoardProblems(manifest SimManifest, definition string) []string {
	var board dashboardDefinition
	if err := json.Unmarshal([]byte(definition), &board); err != nil {
		return []string{err.Error()}
	}
	var problems []string
	check := func(ok bool, format string, args ...any) {
		if !ok {
			problems = append(problems, fmt.Sprintf(format, args...))
		}
	}
	metrics := map[string]map[string]bool{}
	for _, p := range manifest.Profiles {
		metrics[p.Token] = map[string]bool{}
		for _, m := range p.Metrics {
			metrics[p.Token][m.Key] = true
		}
	}
	profiles := map[string]string{}
	for _, typ := range manifest.DeviceTypes {
		profiles[typ.Token] = typ.ProfileToken
	}
	devices := map[string]DeviceInstance{}
	for _, d := range manifest.Expand(manifest.Seed) {
		devices[d.Token] = d
	}
	areas := map[string]bool{}
	for _, area := range manifest.Areas {
		areas[area.Token] = true
	}
	for name, slot := range board.Slots {
		if slot.Type == "device" {
			check(slot.DefaultBinding != nil && devices[slot.DefaultBinding.DeviceToken].Token != "",
				"%s binds a missing device", name)
		} else {
			check(slot.DefaultBinding != nil && slot.DefaultBinding.Anchor != nil && areas[slot.DefaultBinding.Anchor.TargetToken],
				"%s binds a missing area", name)
		}
	}
	for _, w := range board.Widgets {
		if ds := w.Datasource; ds != nil {
			var profile string
			if ds.Kind == "fleet" {
				check(ds.Target != nil && ds.Target.Kind == "deviceType" && profiles[ds.Target.Token] != "", "%s has no fleet", w.Id)
				if ds.Target != nil {
					profile = profiles[ds.Target.Token]
				}
			} else {
				slot, ok := board.Slots[ds.Slot]
				check(ok, "%s binds undeclared slot %q", w.Id, ds.Slot)
				if slot.DefaultBinding != nil {
					profile = profiles[devices[slot.DefaultBinding.DeviceToken].DeviceTypeToken]
					if slot.Type == "anchor" {
						profile = profiles[campusMeterType]
					}
				}
			}
			for _, key := range ds.Measurements {
				check(metrics[profile][key], "%s reads undeclared measurement %q", w.Id, key)
			}
		}
		if target, ok := w.Options["selectionTarget"].(string); ok {
			check(board.Slots[target].Type == "device", "%s selects into undeclared device slot %q", w.Id, target)
		}
		if spots, ok := w.Options["hotspots"].([]any); ok {
			seen := map[string]bool{}
			for _, item := range spots {
				spot := item.(map[string]any)
				token, key := spot["deviceToken"].(string), spot["measurement"].(string)
				check(!seen[token] && metrics[profiles[devices[token].DeviceTypeToken]][key],
					"duplicate or unbound pin for %q", token)
				seen[token] = true
			}
			check(len(seen) == len(campusBuildings()), "the plan has %d buildings", len(seen))
		}
	}
	return problems
}

func TestCampuspulseBoardIsConsistentWithItsManifest(t *testing.T) {
	m := NewCampuspulse(1, Load{}).Manifest()
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	definition := m.Dashboards[0].Definition
	if problems := campusBoardProblems(m, definition); len(problems) != 0 {
		t.Fatal(problems)
	}

	// The same checker must turn red when a real plan selection targets a missing slot.
	planted := strings.Replace(definition, `"selectionTarget":"building"`, `"selectionTarget":"missing-building"`, 1)
	problems := campusBoardProblems(m, planted)
	if len(problems) != 1 || !strings.Contains(problems[0], "undeclared device slot") {
		t.Fatalf("planted selection defect produced %v", problems)
	}
}
