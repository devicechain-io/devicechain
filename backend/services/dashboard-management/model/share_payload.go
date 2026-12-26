// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/google/uuid"
	"gorm.io/datatypes"
)

// shareWidgetTypes are the widgets a public link can carry: static text, and the numeric widgets
// that read explicit device and measurement pairs. Anything else (alarms, commands, maps, tables,
// fleet and group widgets, custom code, images) needs a read the public endpoint does not serve,
// so a version that holds one is refused rather than published without it.
var shareWidgetTypes = map[string]bool{
	"label": true, "latest-card": true, "gauge": true, "timeseries-chart": true,
}

const (
	maxShareWidgets  = 50
	maxShareText     = 2048
	maxShareShortTxt = 256
	maxShareGrid     = 100
	maxShareRow      = 500
	// maxShareStateDepth is how many detail views deep a public link can go. It equals the
	// viewer's MAX_STATE_DEPTH (frontend/packages/dashboards/src/dashboard-states.ts); a view past
	// it is unreachable there, so the link is refused instead of carrying it.
	maxShareStateDepth = 12
)

// sharePayload is what an anonymous viewer is shown, version 1. It is built field by field from
// an allow-list: nothing of the stored definition reaches it by being copied whole. Text values
// are the author's own and are to be rendered as text, never as markup.
type sharePayload struct {
	SchemaVersion int                        `json:"schemaVersion"`
	Title         string                     `json:"title"`
	Depth         string                     `json:"depth,omitempty"`
	FullPage      bool                       `json:"fullPage,omitempty"`
	Preset        sharelink.Preset           `json:"preset,omitempty"` // the window the link opens on
	States        []shareState               `json:"states,omitempty"`
	Columns       int                        `json:"columns"`
	Breakpoints   map[string]shareBreakpoint `json:"breakpoints"`
	Widgets       []shareWidget              `json:"widgets"`
}

type shareState struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Widgets []shareWidget `json:"widgets"`
}

type shareStateIn struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	DeviceSlot string          `json:"deviceSlot"`
	Widgets    []shareWidgetIn `json:"widgets"`
}

type shareBreakpoint struct {
	MinWidth float64 `json:"minWidth"`
	Columns  int     `json:"columns"`
}

type shareBox struct {
	Col  int `json:"col"`
	Row  int `json:"row"`
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type shareWidget struct {
	ID        string              `json:"id"`
	PushState string              `json:"pushState,omitempty"`
	Type      string              `json:"type"`
	Layout    map[string]shareBox `json:"layout"`
	Options   map[string]any      `json:"options"`
	Series    []string            `json:"series"`
}

// The stored definition as the compiler reads it. Fields it does not name are not read, and so
// cannot reach the payload.
type shareDefinitionIn struct {
	Title  string `json:"title"`
	Canvas struct {
		Grid struct {
			Columns int `json:"columns"`
		} `json:"grid"`
		Breakpoints map[string]json.RawMessage `json:"breakpoints"`
		Depth       json.RawMessage            `json:"depth"`
		FullPage    json.RawMessage            `json:"fullPage"`
	} `json:"canvas"`
	TimeRange json.RawMessage        `json:"timeRange"`
	States    []shareStateIn         `json:"states"`
	Slots     map[string]shareSlotIn `json:"slots"`
	Widgets   []shareWidgetIn        `json:"widgets"`
}

type shareSlotIn struct {
	Type           string          `json:"type"`
	Scope          json.RawMessage `json:"scope"`
	DefaultBinding *struct {
		Kind        string `json:"kind"`
		DeviceToken string `json:"deviceToken"`
	} `json:"defaultBinding"`
}

type shareWidgetIn struct {
	ID         string                     `json:"id"`
	PushState  string                     `json:"pushState"`
	Type       string                     `json:"type"`
	Layout     map[string]json.RawMessage `json:"layout"`
	Options    map[string]json.RawMessage `json:"options"`
	Datasource *struct {
		Kind         string          `json:"kind"`
		DeviceToken  string          `json:"deviceToken"`
		Slot         string          `json:"slot"`
		Measurements []string        `json:"measurements"`
		Location     json.RawMessage `json:"location"`
	} `json:"datasource"`
}

func shareRefusal(format string, args ...any) error {
	return integrity.NewRefusal(integrity.ClassInvalid, "this version cannot be published as a public link: "+fmt.Sprintf(format, args...))
}

// compileSharePayload turns a pinned version's definition into the public payload and the
// series manifest. Device ids in the manifest are left zero; the caller pins them once
// device-management has said the devices are the customer's.
func compileSharePayload(raw []byte) (datatypes.JSON, []shareSeries, error) {
	var def shareDefinitionIn
	if err := json.Unmarshal(raw, &def); err != nil {
		return nil, nil, shareRefusal("the definition could not be read")
	}
	if len(def.Title) > maxShareShortTxt {
		return nil, nil, shareRefusal("the title is too long")
	}
	columns := def.Canvas.Grid.Columns
	if columns < 1 || columns > maxShareGrid {
		return nil, nil, shareRefusal("the grid has no column count")
	}
	if len(def.Widgets) > maxShareWidgets {
		return nil, nil, shareRefusal("more than %d widgets", maxShareWidgets)
	}
	payload := sharePayload{SchemaVersion: 1, Title: def.Title, Columns: columns,
		Breakpoints: map[string]shareBreakpoint{}}
	// Match the signed-in parser: only the two known looks opt in to Depth.
	var depth string
	if json.Unmarshal(def.Canvas.Depth, &depth) == nil && (depth == "solid" || depth == "glass") {
		payload.Depth = depth
	}
	payload.FullPage = string(def.Canvas.FullPage) == "true"
	payload.Preset = sharePreset(def.TimeRange)
	for label, rawBP := range def.Canvas.Breakpoints {
		bp, err := compileBreakpoint(label, rawBP, columns)
		if err != nil {
			return nil, nil, err
		}
		payload.Breakpoints[label] = bp
	}
	if _, ok := payload.Breakpoints["base"]; !ok {
		payload.Breakpoints["base"] = shareBreakpoint{MinWidth: 0, Columns: columns}
	}

	manifest := make([]shareSeries, 0)
	byPair := map[[2]string]string{}
	rootSeries := func(device, measurement string) (string, error) {
		pair := [2]string{device, measurement}
		if id, ok := byPair[pair]; ok {
			return id, nil
		}
		if len(manifest) == sharelink.MaxManifestSeries {
			return "", shareRefusal("more than %d series", sharelink.MaxManifestSeries)
		}
		id := uuid.NewString()
		byPair[pair] = id
		manifest = append(manifest, shareSeries{ID: id, DeviceToken: device, Measurement: measurement})
		return id, nil
	}
	// Compile only reachable states, and only in the device contexts an exposed
	// widget can open. Both their layouts and edges are frozen into the link.
	type visit struct{ state, token string }
	states := make(map[string]shareStateIn, len(def.States))
	for _, state := range def.States {
		if _, exists := states[state.ID]; state.ID == "" || exists {
			return nil, nil, shareRefusal("a detail view has no id, or a repeated one")
		}
		states[state.ID] = state
	}
	pending := make([]visit, 0)
	depths := make([]int, 0) // depths[i] is how many views deep pending[i] is
	currentDepth := 0        // the depth of the layout being compiled: 0 is the overview
	seen := map[visit]string{}
	widgetCount := len(def.Widgets)
	enqueue := func(id, device string) (string, error) {
		state, exists := states[id]
		if !exists || state.Name == "" || len(state.Name) > maxShareShortTxt || state.Widgets == nil {
			return "", shareRefusal("a widget opens an invalid detail view")
		}
		if state.DeviceSlot == "" {
			device = ""
		} else if slot := def.Slots[state.DeviceSlot]; slot.Type != "device" || isPresent(slot.Scope) || device == "" {
			return "", shareRefusal("a detail view does not have a fixed device for this link")
		}
		entry := visit{id, device}
		if route, ok := seen[entry]; ok {
			return route, nil
		}
		widgetCount += len(state.Widgets)
		if widgetCount > maxShareWidgets || len(pending) == maxShareWidgets {
			return "", shareRefusal("more than %d widgets or detail views", maxShareWidgets)
		}
		if currentDepth+1 > maxShareStateDepth {
			return "", shareRefusal("detail views are nested more than %d deep", maxShareStateDepth)
		}
		route := "s" + strconv.Itoa(len(pending)+1)
		seen[entry] = route
		pending = append(pending, entry)
		depths = append(depths, currentDepth+1)
		return route, nil
	}
	var err error
	payload.Widgets, err = compileShareWidgets(def.Widgets, def.Slots, "", "", payload.Breakpoints, rootSeries, enqueue)
	if err != nil {
		return nil, nil, err
	}
	detailSeries := func(device, measurement string) (string, error) {
		if id, ok := byPair[[2]string{device, measurement}]; ok {
			return id, nil
		}
		return "", shareRefusal("a detail view reads a device or measurement outside the overview")
	}
	for i := 0; i < len(pending); i++ {
		entry := pending[i]
		currentDepth = depths[i]
		state := states[entry.state]
		widgets, err := compileShareWidgets(state.Widgets, def.Slots, state.DeviceSlot, entry.token, payload.Breakpoints, detailSeries, enqueue)
		if err != nil {
			return nil, nil, err
		}
		payload.States = append(payload.States, shareState{ID: seen[entry], Name: state.Name, Widgets: widgets})
	}
	if len(manifest) == 0 {
		return nil, nil, shareRefusal("it shows no device readings")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	if len(body) > sharelink.MaxResponseBytes/2 {
		return nil, nil, shareRefusal("it is too large")
	}
	return body, manifest, nil
}

// sharePreset is the public window for a board's own time range, or none when it names no usable one.
func sharePreset(raw json.RawMessage) sharelink.Preset {
	var in struct {
		DefaultSeconds float64 `json:"defaultSeconds"`
	}
	if json.Unmarshal(raw, &in) != nil || in.DefaultSeconds <= 0 {
		return ""
	}
	// Capped before the conversion, so no stored number can overflow a duration.
	return sharelink.PresetFor(time.Duration(min(in.DefaultSeconds, 1e6) * float64(time.Second)))
}

func compileShareWidgets(
	widgets []shareWidgetIn, slots map[string]shareSlotIn, deviceSlot, deviceToken string,
	breakpoints map[string]shareBreakpoint, seriesOf, enqueue func(string, string) (string, error),
) ([]shareWidget, error) {
	compiled := make([]shareWidget, 0, len(widgets))
	seenIDs := map[string]bool{}
	for _, w := range widgets {
		if w.ID == "" || len(w.ID) > 128 || seenIDs[w.ID] {
			return nil, shareRefusal("a widget has no id, or a repeated one")
		}
		seenIDs[w.ID] = true
		if !shareWidgetTypes[w.Type] {
			if w.Type == "fleet-total" {
				// Said in its own words: a fleet total is the total over the devices the VIEWER may see,
				// and a public link has no viewer. It stays out of the allow-list by name, so it is
				// refused for this reason and never by the general one.
				return nil, shareRefusal("widget %q is a fleet total, which totals what a signed-in viewer may see and so cannot be shown on a public link", w.ID)
			}
			return nil, shareRefusal("widget %q is a %q, which a public link cannot show", w.ID, w.Type)
		}
		out := shareWidget{ID: w.ID, Type: w.Type, Layout: map[string]shareBox{}, Series: []string{}}
		for label, rawBox := range w.Layout {
			if _, known := breakpoints[label]; !known {
				return nil, shareRefusal("widget %q is placed at an unknown breakpoint", w.ID)
			}
			box, err := compileBox(rawBox)
			if err != nil {
				return nil, shareRefusal("widget %q: %v", w.ID, err)
			}
			out.Layout[label] = box
		}
		if _, ok := out.Layout["base"]; !ok {
			return nil, shareRefusal("widget %q has no base placement", w.ID)
		}
		device, measurements, err := shareSelector(w, slots, deviceSlot, deviceToken)
		if err != nil {
			return nil, err
		}
		options, err := compileOptions(w, measurements)
		if err != nil {
			return nil, err
		}
		out.Options = options
		for _, measurement := range measurements {
			id, err := seriesOf(device, measurement)
			if err != nil {
				return nil, err
			}
			out.Series = append(out.Series, id)
		}
		if w.PushState != "" {
			if w.Type != "latest-card" {
				return nil, shareRefusal("widget %q cannot open a public detail view", w.ID)
			}
			out.PushState, err = enqueue(w.PushState, device)
			if err != nil {
				return nil, err
			}
		}
		compiled = append(compiled, out)
	}
	return compiled, nil
}

func compileBreakpoint(label string, raw json.RawMessage, columns int) (shareBreakpoint, error) {
	if label == "" || len(label) > 32 {
		return shareBreakpoint{}, shareRefusal("a breakpoint has no name, or too long a one")
	}
	var width float64
	if err := json.Unmarshal(raw, &width); err == nil {
		if !shareFinite(width, 0, 100000) {
			return shareBreakpoint{}, shareRefusal("breakpoint %q has an invalid width", label)
		}
		return shareBreakpoint{MinWidth: width, Columns: columns}, nil
	}
	var bp struct {
		MinWidth *float64 `json:"minWidth"`
		Columns  int      `json:"columns"`
	}
	if err := json.Unmarshal(raw, &bp); err != nil || bp.MinWidth == nil || !shareFinite(*bp.MinWidth, 0, 100000) ||
		bp.Columns < 1 || bp.Columns > maxShareGrid {
		return shareBreakpoint{}, shareRefusal("breakpoint %q cannot be read", label)
	}
	return shareBreakpoint{MinWidth: *bp.MinWidth, Columns: bp.Columns}, nil
}

func compileBox(raw json.RawMessage) (shareBox, error) {
	var box struct {
		Mode string `json:"mode"`
		Col  int    `json:"col"`
		Row  int    `json:"row"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if err := json.Unmarshal(raw, &box); err != nil || box.Mode != "grid" {
		return shareBox{}, fmt.Errorf("only grid placement can be published")
	}
	if box.Col < 0 || box.Col >= maxShareGrid || box.Cols < 1 || box.Cols > maxShareGrid ||
		box.Row < 0 || box.Row > maxShareRow || box.Rows < 1 || box.Rows > maxShareGrid {
		return shareBox{}, fmt.Errorf("its placement is out of range")
	}
	return shareBox{Col: box.Col, Row: box.Row, Cols: box.Cols, Rows: box.Rows}, nil
}

// shareSelector resolves a widget's data to ONE explicit device and its measurements. Only a
// device selector, or a device slot whose default binding is a device, resolves that way: an
// anchor, a group, a relationship walk, a scoped slot or a location series has no fixed answer,
// and is refused.
func shareSelector(w shareWidgetIn, slots map[string]shareSlotIn, deviceSlot, deviceToken string) (string, []string, error) {
	ds := w.Datasource
	if w.Type == "label" {
		if ds != nil && (len(ds.Measurements) > 0 || isPresent(ds.Location)) {
			return "", nil, shareRefusal("label %q reads data", w.ID)
		}
		return "", nil, nil
	}
	if ds == nil {
		return "", nil, shareRefusal("widget %q reads no device", w.ID)
	}
	if isPresent(ds.Location) {
		return "", nil, shareRefusal("widget %q reads a location", w.ID)
	}
	device := ""
	switch ds.Kind {
	case "device":
		device = ds.DeviceToken
	case "slot":
		if deviceSlot != "" && ds.Slot == deviceSlot {
			device = deviceToken
			break
		}
		slot, ok := slots[ds.Slot]
		if !ok || slot.Type != "device" || isPresent(slot.Scope) || slot.DefaultBinding == nil ||
			slot.DefaultBinding.Kind != "device" {
			return "", nil, shareRefusal("widget %q reads a slot with no fixed device", w.ID)
		}
		device = slot.DefaultBinding.DeviceToken
	case "fleet":
		// A fleet total is computed over the devices the VIEWER may see, which a public link has no
		// viewer to ask about: it would total whatever the link's customer owns today, under no one's
		// authority. It is refused here, with the reason, rather than left to the general refusal below.
		return "", nil, shareRefusal("widget %q totals a group of devices, which a public link cannot show", w.ID)
	default:
		return "", nil, shareRefusal("widget %q reads %q, which has no fixed device", w.ID, ds.Kind)
	}
	if core.ValidateToken(device) != nil {
		return "", nil, shareRefusal("widget %q names no valid device", w.ID)
	}
	n := len(ds.Measurements)
	if n == 0 || (w.Type != "timeseries-chart" && n != 1) || n > sharelink.MaxRequestSeries {
		return "", nil, shareRefusal("widget %q names no measurement, or more than it can show", w.ID)
	}
	seen := map[string]bool{}
	for _, m := range ds.Measurements {
		if !sharelink.ValidMeasurement(m) || seen[m] {
			return "", nil, shareRefusal("widget %q names an invalid or repeated measurement", w.ID)
		}
		seen[m] = true
	}
	return device, ds.Measurements, nil
}

func isPresent(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// compileOptions keeps the presentation options a public widget understands and drops every
// other one. Dropping is safe because no option can widen what the endpoint reads: the
// manifest alone decides that. An option that names the measurement must agree with it.
func compileOptions(w shareWidgetIn, measurements []string) (map[string]any, error) {
	out := map[string]any{}
	for name, raw := range w.Options {
		switch name {
		case "text":
			if w.Type != "label" {
				continue
			}
			var s string
			if json.Unmarshal(raw, &s) != nil || len(s) > maxShareText {
				return nil, shareRefusal("label %q has unreadable text", w.ID)
			}
			out[name] = s
		case "title", "subtitle", "unit", "label", "align", "variant":
			var s string
			if json.Unmarshal(raw, &s) != nil || len(s) > maxShareShortTxt {
				return nil, shareRefusal("widget %q option %q cannot be read", w.ID, name)
			}
			out[name] = s
		case "min", "max", "precision", "decimals":
			var f float64
			if json.Unmarshal(raw, &f) != nil || !shareFinite(f, -1e12, 1e12) ||
				((name == "precision" || name == "decimals") && (f < 0 || f > 12 || f != math.Trunc(f))) {
				return nil, shareRefusal("widget %q option %q cannot be read", w.ID, name)
			}
			out[name] = f
		case "showLegend", "flashOnChange", "sparkline":
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return nil, shareRefusal("widget %q option %q cannot be read", w.ID, name)
			}
			out[name] = b
		case "measurement":
			var s string
			if json.Unmarshal(raw, &s) != nil || len(measurements) != 1 || s != measurements[0] {
				return nil, shareRefusal("widget %q names a measurement it does not read", w.ID)
			}
		}
	}
	if w.Type == "timeseries-chart" {
		// The public viewer draws one line per measurement using the public history's
		// bucket averages and width. Refuse settings it cannot represent before issuing a link.
		for _, option := range []struct{ key, supported, label string }{
			{"seriesType", "line", "chart type"},
			{"compareTo", "", "period comparison"},
			{"groupBy", "measurement", "device grouping"},
			{"bucketStatistic", "avg", "bucket statistic"},
			{"bucketResolution", "", "bucket width"},
		} {
			raw := w.Options[option.key]
			if !isPresent(raw) {
				continue
			}
			var value string
			if json.Unmarshal(raw, &value) != nil || (value != "" && value != option.supported) {
				widget := fmt.Sprintf("widget %q", w.ID)
				if title, _ := out["title"].(string); title != "" {
					widget += fmt.Sprintf(" (%q)", title)
				}
				return nil, shareRefusal("%s uses a %s that a public link cannot show", widget, option.label)
			}
		}
	}
	return out, nil
}

func shareFinite(f, lo, hi float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0) && f >= lo && f <= hi
}
