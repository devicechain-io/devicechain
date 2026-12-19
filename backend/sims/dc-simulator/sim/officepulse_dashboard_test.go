// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// officeBoardProblems holds a published board to the manifest it was built from and returns every
// way it is wrong, so one function judges the real board and the planted defects alike (a check is
// worth nothing until it has been shown to fail).
//
// The questions are the ones a parser cannot ask: does every measurement a widget reads exist on the
// profile of what it is bound to, does every slot, selection target and scope resolve, does every
// device and area a slot or a plan names exist, is every band list ascending, do the plans' dots sit on
// the floor they are drawn on, and does anything overlap.
func officeBoardProblems(m SimManifest, definition string) []string {
	var b struct {
		Slots map[string]struct {
			Type           string `json:"type"`
			DefaultBinding struct {
				DeviceToken string `json:"deviceToken"`
				Anchor      struct {
					TargetType  string `json:"targetType"`
					TargetToken string `json:"targetToken"`
				} `json:"anchor"`
			} `json:"defaultBinding"`
			Scope *struct {
				Parent string `json:"parent"`
			} `json:"scope"`
		} `json:"slots"`
		Widgets []struct {
			ID         string `json:"id"`
			Type       string `json:"type"`
			Datasource *struct {
				Kind   string `json:"kind"`
				Slot   string `json:"slot"`
				Target *struct {
					Kind  string `json:"kind"`
					Token string `json:"token"`
				} `json:"target"`
				Measurements []string `json:"measurements"`
			} `json:"datasource"`
			Layout  map[string]dashboardPlacement `json:"layout"`
			Options map[string]any                `json:"options"`
		} `json:"widgets"`
	}
	if err := json.Unmarshal([]byte(definition), &b); err != nil {
		return []string{"the definition does not parse: " + err.Error()}
	}

	profileOf := map[string]string{}
	for _, dt := range m.DeviceTypes {
		profileOf[dt.Token] = dt.ProfileToken
	}
	declared := map[string]map[string]bool{}
	for _, p := range m.Profiles {
		declared[p.Token] = map[string]bool{}
		for _, mx := range p.Metrics {
			declared[p.Token][mx.Key] = true
		}
	}
	devices := map[string]DeviceInstance{}
	byArea := map[string][]DeviceInstance{}
	for _, d := range m.Expand(m.Seed) {
		devices[d.Token] = d
		for _, a := range d.Assignments {
			if a.TargetType == "area" {
				byArea[a.TargetToken] = append(byArea[a.TargetToken], d)
			}
		}
	}
	areas := map[string]bool{}
	for _, a := range m.Areas {
		areas[a.Token] = true
	}

	var problems []string
	addf := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	// What a slot's subject can report: one device's profile, or the union over an area's devices.
	reports := func(slot string) map[string]bool {
		s, ok := b.Slots[slot]
		if !ok {
			return nil
		}
		out := map[string]bool{}
		switch s.Type {
		case "device":
			for k := range declared[profileOf[devices[s.DefaultBinding.DeviceToken].DeviceTypeToken]] {
				out[k] = true
			}
		case "anchor":
			for _, d := range byArea[s.DefaultBinding.Anchor.TargetToken] {
				for k := range declared[profileOf[d.DeviceTypeToken]] {
					out[k] = true
				}
			}
		}
		return out
	}

	for name, s := range b.Slots {
		switch s.Type {
		case "device":
			if _, ok := devices[s.DefaultBinding.DeviceToken]; !ok {
				addf("slot %s binds device %q, which the scenario does not have", name, s.DefaultBinding.DeviceToken)
			}
		case "anchor":
			if a := s.DefaultBinding.Anchor; a.TargetType != "area" || !areas[a.TargetToken] {
				addf("slot %s anchors on %+v, not an area the scenario has", name, a)
			}
		}
		if s.Scope != nil {
			if _, ok := b.Slots[s.Scope.Parent]; !ok {
				addf("slot %s is scoped to undeclared %q", name, s.Scope.Parent)
			}
		}
	}

	type rect struct{ c0, c1, r0, r1 int }
	var placed []rect
	var placedID []string
	for _, w := range b.Widgets {
		var keys []string
		if w.Datasource != nil && w.Datasource.Kind == "fleet" {
			// a total over a device type: the type must exist and its profile report what is read
			t := w.Datasource.Target
			found := false
			for _, d := range devices {
				if t != nil && t.Kind == "deviceType" && d.DeviceTypeToken == t.Token {
					found = true
					for _, k := range w.Datasource.Measurements {
						if !declared[profileOf[d.DeviceTypeToken]][k] {
							addf("%s reads %q, which the profile of %s does not declare", w.ID, k, t.Token)
						}
					}
					break
				}
			}
			if !found {
				addf("%s totals device type %+v, which has no device in the scenario", w.ID, t)
			}
		} else if w.Datasource != nil {
			if _, ok := b.Slots[w.Datasource.Slot]; !ok {
				addf("%s binds undeclared slot %q", w.ID, w.Datasource.Slot)
			}
			keys = append(keys, w.Datasource.Measurements...)
		}
		if mm, ok := w.Options["measurement"].(string); ok {
			keys = append(keys, mm)
		}
		if cols, ok := w.Options["columns"].([]any); ok {
			for _, c := range cols {
				keys = append(keys, c.(map[string]any)["measurement"].(string))
			}
		}
		if th, ok := w.Options["thresholds"].([]any); ok {
			prev := -1e18
			for _, e := range th {
				entry := e.(map[string]any)
				if mm, ok := entry["measurement"].(string); ok {
					keys = append(keys, mm)
					continue // a fleet table's list interleaves columns; ascent is per column
				}
				v := entry["value"].(float64)
				if v <= prev {
					addf("%s: thresholds do not ascend (%v after %v)", w.ID, v, prev)
				}
				prev = v
			}
		}
		if w.Datasource != nil && w.Datasource.Kind != "fleet" {
			have := reports(w.Datasource.Slot)
			for _, k := range keys {
				if !have[k] {
					addf("%s reads %q, which nothing under slot %s reports", w.ID, k, w.Datasource.Slot)
				}
			}
		}
		if target, ok := w.Options["selectionTarget"].(string); ok {
			if _, declared := b.Slots[target]; !declared {
				addf("%s selects into undeclared slot %q", w.ID, target)
			}
		}
		if spots, ok := w.Options["hotspots"].([]any); ok {
			for _, sp := range spots {
				h := sp.(map[string]any)
				token, _ := h["deviceToken"].(string)
				d, ok := devices[token]
				if !ok {
					addf("%s: a dot reads device %q, which the scenario does not have", w.ID, token)
					continue
				}
				if mm, _ := h["measurement"].(string); !declared[profileOf[d.DeviceTypeToken]][mm] {
					addf("%s: the dot for %s reads %q, which its profile does not declare", w.ID, token, mm)
				}
				// the plan stacks the floors: the floor a dot sits on is the one whose band holds its y
				y, _ := h["y"].(float64)
				floor := ""
				for i, f := range officePlanFloors() {
					if y*officePlanH >= f.y && y*officePlanH < f.y+officePlanFloorH {
						floor = []string{OfficepulseFloorGround, OfficepulseFloorFirst}[i]
					}
				}
				onFloor := false
				for _, a := range d.Assignments {
					onFloor = onFloor || (a.TargetType == "area" && a.TargetToken == floor)
				}
				if !onFloor {
					addf("%s: the dot for %s is drawn on a floor the room is not on", w.ID, token)
				}
			}
		}
		p := w.Layout["base"]
		if p.Col < 0 || p.Col+p.Cols > dashboardGridColumns || p.Cols < 1 || p.Rows < 1 {
			addf("%s is off the grid: %+v", w.ID, p)
		}
		r := rect{p.Col, p.Col + p.Cols, p.Row, p.Row + p.Rows}
		for i, o := range placed {
			if r.c0 < o.c1 && o.c0 < r.c1 && r.r0 < o.r1 && o.r0 < r.r1 {
				addf("%s overlaps %s", w.ID, placedID[i])
			}
		}
		placed = append(placed, r)
		placedID = append(placedID, w.ID)
	}
	sort.Strings(problems)
	return problems
}

func officeBoard(t *testing.T) (SimManifest, string) {
	t.Helper()
	m := NewOfficepulse(1, Load{}).Manifest()
	if err := m.Validate(); err != nil {
		t.Fatalf("the officepulse manifest does not validate: %v", err)
	}
	for _, d := range m.Dashboards {
		if d.Token == OfficepulseDashboardToken {
			return m, d.Definition
		}
	}
	t.Fatalf("the manifest declares no %s", OfficepulseDashboardToken)
	return m, ""
}

// The board binds only what the scenario provisions and reads only what its subjects report.
func TestOfficepulseBoardIsConsistentWithItsManifest(t *testing.T) {
	m, definition := officeBoard(t)
	if problems := officeBoardProblems(m, definition); len(problems) != 0 {
		t.Fatalf("the board has %d problems:\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
}

// 🔴 THE NEGATIVE CONTROL. The checker above is worth nothing until it has been shown to fail, so each
// planted defect is applied to the real board and must turn exactly the check that names it red.
func TestOfficepulseBoardCheckerFailsOnEachPlantedDefect(t *testing.T) {
	m, definition := officeBoard(t)
	for _, tc := range []struct {
		name, from, to, want string
	}{
		{"a misspelled measurement", `"measurement":"co2"`, `"measurement":"co2_ppm"`, "co2_ppm"},
		{"a card bound to a device that is not there", `"deviceToken":"office-water-meter"`, `"deviceToken":"op-meter-wxter"`, "op-meter-wxter"},
		{"a dot drawn on the wrong floor", `"deviceToken":"office-reception"`, `"deviceToken":"office-open-plan-b"`, "a floor the room is not on"},
		{"a selection into a slot nobody declared", `"selectionTarget":"room"`, `"selectionTarget":"rooom"`, "undeclared slot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(definition, tc.from) {
				t.Fatalf("the board has no %s to plant the defect in: the control is blind", tc.from)
			}
			broken := strings.Replace(definition, tc.from, tc.to, 1)
			problems := officeBoardProblems(m, broken)
			if len(problems) == 0 {
				t.Fatalf("the checker passed a board with %s", tc.name)
			}
			if !strings.Contains(strings.Join(problems, "\n"), tc.want) {
				t.Errorf("the checker failed for another reason than %s: %v", tc.name, problems)
			}
		})
	}
}

// The board shows the stories: the widgets that carry them are on it, configured for them.
func TestOfficepulseBoardCarriesTheStory(t *testing.T) {
	_, definition := officeBoard(t)
	var b struct {
		TimeRange struct {
			DefaultSeconds int `json:"defaultSeconds"`
		} `json:"timeRange"`
		Widgets []struct {
			ID      string         `json:"id"`
			Type    string         `json:"type"`
			Options map[string]any `json:"options"`
		} `json:"widgets"`
	}
	if err := json.Unmarshal([]byte(definition), &b); err != nil {
		t.Fatal(err)
	}
	if b.TimeRange.DefaultSeconds != 24*60 {
		t.Errorf("time range = %d s, want one sim day (1440 s): the bars compare a day with the day before", b.TimeRange.DefaultSeconds)
	}
	opts := map[string]map[string]any{}
	for _, w := range b.Widgets {
		opts[w.ID] = w.Options
	}
	for _, id := range []string{"op-energy-by-hour", "op-water-by-hour"} {
		o := opts[id]
		if o["seriesType"] != "bar" || o["compareTo"] != "previousPeriod" || o["bucketStatistic"] != "sum" || o["bucketResolution"] != "60" {
			t.Errorf("%s is not an hourly sum drawn as bars beside the day before: %v", id, o)
		}
	}
	if opts["op-alarms"]["viewerFilters"] != true || opts["op-alarms"]["selectionTarget"] != "room" {
		t.Errorf("the alarm table cannot be filtered or opened onto a room: %v", opts["op-alarms"])
	}
	if opts["op-rooms"]["selectionTarget"] != "room" {
		t.Errorf("a row of the rooms table does not pick the room: %v", opts["op-rooms"])
	}
	for _, id := range []string{"op-room-temp", "op-room-air"} {
		if opts[id]["showBandLabel"] != true {
			t.Errorf("%s does not say in words what its band is", id)
		}
	}
}
