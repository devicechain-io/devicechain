// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/json"
	"fmt"
	"slices"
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
	widgets := board.Widgets
	states := map[string]bool{}
	for _, state := range board.States {
		states[state.Id] = true
		check(board.Slots[state.DeviceSlot].Type == "device", "page %s opens an undeclared device slot %q", state.Id, state.DeviceSlot)
		widgets = append(slices.Clone(widgets), state.Widgets...)
	}
	ids := map[string]bool{}
	for _, w := range widgets {
		check(!ids[w.Id], "two widgets are called %s", w.Id)
		ids[w.Id] = true
		check(w.PushState == "" || states[w.PushState], "%s opens a missing page %q", w.Id, w.PushState)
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
	if board.Broadcast != nil {
		for _, scene := range board.Broadcast.Scenes {
			for _, id := range scene.WidgetIds {
				check(ids[id], "scene %q shows a missing widget %q", scene.Title, id)
			}
		}
	}
	return problems
}

func TestCampuspulseBoardIsConsistentWithItsManifest(t *testing.T) {
	m := NewCampuspulse(1, Load{}).Manifest()
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	boards := map[string]string{}
	for _, board := range m.Dashboards {
		boards[board.Token] = board.Definition
		if problems := campusBoardProblems(m, board.Definition); len(problems) != 0 {
			t.Fatalf("%s: %v", board.Token, problems)
		}
	}

	// The same checker must turn red for each of these planted defects.
	for _, planted := range []struct{ board, from, to, want string }{
		{CampusDashboardToken, `"selectionTarget":"building"`, `"selectionTarget":"missing-building"`, "undeclared device slot"},
		{CampusWaterBoardToken, `"pushState":"building"`, `"pushState":"missing"`, "opens a missing page"},
		{CampusWaterBoardToken, `"measurements":["water_used"]`, `"measurements":["water_usd"]`, "undeclared measurement"},
		{CampusNightDeskToken, `"widgetIds":["plan"]`, `"widgetIds":["plam"]`, "missing widget"},
	} {
		broken := strings.Replace(boards[planted.board], planted.from, planted.to, 1)
		problems := campusBoardProblems(m, broken)
		if len(problems) != 1 || !strings.Contains(problems[0], planted.want) {
			t.Errorf("planted %s on %s produced %v", planted.to, planted.board, problems)
		}
	}
}
