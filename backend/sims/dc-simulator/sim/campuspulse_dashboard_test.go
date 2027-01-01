// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/json"
	"fmt"
	"image"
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

func checkDemoGrid(t *testing.T, board dashboardDefinition) {
	t.Helper()
	for i, w := range board.Widgets {
		p := w.Layout["base"]
		if p.Mode != "grid" || p.Col < 0 || p.Row < 0 || p.Cols < 1 || p.Rows < 1 || p.Col+p.Cols > board.Canvas.Grid.Columns {
			t.Errorf("%s off grid: %+v", w.Id, p)
		}
		footprint := image.Rect(p.Col, p.Row, p.Col+p.Cols, p.Row+p.Rows)
		for _, other := range board.Widgets[:i] {
			q := other.Layout["base"]
			if footprint.Overlaps(image.Rect(q.Col, q.Row, q.Col+q.Cols, q.Row+q.Rows)) {
				t.Errorf("%s overlaps %s", w.Id, other.Id)
			}
		}
	}
}

func TestCampuspulseWaterWidgets(t *testing.T) {
	m := NewCampuspulse(1, Load{}).Manifest()
	var board dashboardDefinition
	for _, d := range m.Dashboards {
		if d.Token == CampusWaterBoardToken {
			if err := json.Unmarshal([]byte(d.Definition), &board); err != nil {
				t.Fatal(err)
			}
		}
	}
	checkDemoGrid(t, board)
	if !board.Canvas.FullPage || board.Canvas.Grid.Columns != 18 || len(board.States) != 1 ||
		board.States[0].DeviceSlot != campusSelectedSlot || widgetByID(t, board, "buildings").PushState != board.States[0].Id {
		t.Fatal("water board lost its full page or building drill-down")
	}
	flow := widgetByID(t, board, "water-balance")
	heat := widgetByID(t, board, "water-heat")
	for _, w := range []dashboardWidget{flow, heat} {
		if w.Widget == nil || *w.Widget != (dashboardWidgetRef{"1.0.0", 1, 1}) || w.Layout["base"].Row < 10 {
			t.Fatalf("%s needs its registered version and space below the original widgets", w.Id)
		}
	}

	// Resolve the actual devices and their profile units, including the meters
	// named in options, which have no datasource for the fixture gate to walk.
	units := map[string]map[string]string{}
	slot := board.Slots[campusAreaSlot]
	if slot.Type != "anchor" || slot.DefaultBinding == nil || slot.DefaultBinding.Kind != "anchor" || slot.DefaultBinding.Anchor == nil {
		t.Fatal("heat map needs the campus area")
	}
	area := slot.DefaultBinding.Anchor
	members := map[string]bool{}
	for _, d := range m.Expand(m.Seed) {
		for _, typ := range m.DeviceTypes {
			if typ.Token == d.DeviceTypeToken {
				units[d.Token] = map[string]string{}
				for _, metric := range profileByToken(t, m, typ.ProfileToken).Metrics {
					units[d.Token][metric.Key] = metric.Unit
				}
			}
		}
		for _, a := range d.Assignments {
			if a.TargetType == "area" && a.TargetToken == campusArea {
				members[d.Token] = true
			}
		}
	}
	ds := heat.Datasource
	if heat.Type != "devicechain/fleet-heatmap" || ds == nil || ds.Kind != "slot" || ds.Slot != campusAreaSlot ||
		area.Relationship != assignmentRelationshipType || area.TargetType != "area" || area.TargetToken != campusArea || !slices.Equal(ds.Measurements, []string{"water_flow"}) ||
		heat.Options["measurement"] != "water_flow" || heat.Options["bucketStatistic"] != "avg" || heat.Options["unit"] != "L/h" ||
		heat.Options["maxRows"] != nil || len(members) != 8 || members[campusWaterMain] {
		t.Fatalf("heat map needs the eight building flows: %+v, members %v", heat, members)
	}
	entries, _ := flow.Options["entries"].([]any)
	if flow.Type != "devicechain/flow-diagram" || flow.Datasource != nil || flow.Options["unit"] != "L" || len(entries) != 9 {
		t.Fatalf("flow needs nine meters in litres: %+v", flow)
	}
	// Nine entries in two levels fit the diagram's 24 entries and four levels.
	names := map[string]bool{}
	for i, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("meter %d: %v", i, raw)
		}
		token, _ := entry["deviceToken"].(string)
		key, _ := entry["measurement"].(string)
		name, _ := entry["name"].(string)
		if token == "" || units[token] == nil {
			t.Fatalf("undeclared meter %q", token)
		}
		if strings.TrimSpace(name) == "" || names[name] || entry["reads"] != "amount" || key != "water_used" || units[token][key] != "L" {
			t.Fatalf("invalid or duplicate meter %v, profile units %v", entry, units[token])
		}
		names[name] = true
		if i == 0 {
			if token != campusWaterMain || entry["parent"] != nil || name != "Water main" {
				t.Fatalf("source must be the main meter: %v", entry)
			}
			continue
		}
		if entry["parent"] != "Water main" || !members[token] || units[token]["water_flow"] != "L/h" {
			t.Fatalf("expected a distinct building below the main: %v", entry)
		}
		delete(members, token)
	}
}
