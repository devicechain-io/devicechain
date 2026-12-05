// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/google/uuid"
	"gorm.io/datatypes"
)

const (
	maxShareWidgets = 50
	maxShareSeries  = sharelink.MaxSeries
)

type shareSeries struct {
	ID          string `json:"id"`
	DeviceID    string `json:"deviceId"`
	DeviceToken string `json:"deviceToken"`
	Measurement string `json:"measurement"`
}

type shareLayout struct {
	Mode string `json:"mode"`
	Col  int    `json:"col"`
	Row  int    `json:"row"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

type shareWidget struct {
	ID      string                 `json:"id"`
	Type    string                 `json:"type"`
	Layout  map[string]shareLayout `json:"layout"`
	Options map[string]any         `json:"options,omitempty"`
	Series  []string               `json:"series,omitempty"`
}

type shareInputWidget struct {
	ID         string                     `json:"id"`
	Type       string                     `json:"type"`
	Layout     map[string]shareLayout     `json:"layout"`
	Options    map[string]json.RawMessage `json:"options"`
	Datasource *shareInputDatasource      `json:"datasource"`
	Widget     *shareWidgetVersion        `json:"widget"`
}

type shareInputDatasource struct {
	Kind         string   `json:"kind"`
	DeviceToken  string   `json:"deviceToken"`
	Slot         string   `json:"slot"`
	Measurements []string `json:"measurements"`
}

type shareWidgetVersion struct {
	Version        string `json:"version"`
	OptionsVersion int    `json:"optionsVersion"`
	SDKAPIVersion  int    `json:"sdkApiVersion,omitempty"`
}

type shareInputCanvas struct {
	Grid        shareInputGrid   `json:"grid"`
	Sizing      json.RawMessage  `json:"sizing"`
	Breakpoints json.RawMessage  `json:"breakpoints"`
	Density     string           `json:"density,omitempty"`
	Palette     json.RawMessage  `json:"palette,omitempty"`
	Frame       json.RawMessage  `json:"frame,omitempty"`
	Background  *shareBackground `json:"background,omitempty"`
}

type shareInputGrid struct {
	Columns     int             `json:"columns"`
	MinCellSize int             `json:"minCellSize"`
	Gutter      json.RawMessage `json:"gutter"`
	Padding     json.RawMessage `json:"padding"`
}

type shareBreakpoint struct {
	MinWidth *float64 `json:"minWidth"`
	Columns  int      `json:"columns"`
}

type shareBackground struct {
	Color    *string `json:"color"`
	ImageURL *string `json:"imageUrl"`
}

type shareSlot struct {
	Type           string       `json:"type"`
	Label          string       `json:"label,omitempty"`
	DefaultBinding shareBinding `json:"defaultBinding"`
}

type shareBinding struct {
	Kind        string `json:"kind"`
	DeviceToken string `json:"deviceToken"`
}

type shareDefinition struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Title         string               `json:"title"`
	Canvas        shareInputCanvas     `json:"canvas"`
	Slots         map[string]shareSlot `json:"slots,omitempty"`
	Widgets       []shareInputWidget   `json:"widgets"`
	TimeRange     json.RawMessage      `json:"timeRange,omitempty"`
}

func compileSharePayload(ctx context.Context, targets ShareLinkTargets, tenant, customer, customerID string, raw []byte) (datatypes.JSON, datatypes.JSON, error) {
	var definition shareDefinition
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	invalid := func() error {
		return integrity.NewRefusal(integrity.ClassInvalid, "dashboard contains a layout, widget, option, or binding unsupported by public links")
	}
	if err := decoder.Decode(&definition); err != nil || definition.SchemaVersion < 2 || definition.SchemaVersion > 4 ||
		definition.Canvas.Grid.Columns < 1 || definition.Canvas.Grid.Columns > 100 || len(definition.Title) > 256 ||
		len(definition.Widgets) > maxShareWidgets || len(definition.Slots) > maxShareSeries ||
		(definition.Canvas.Background != nil && definition.Canvas.Background.ImageURL != nil && *definition.Canvas.Background.ImageURL != "") {
		return nil, nil, invalid()
	}
	payload := struct {
		SchemaVersion int            `json:"schemaVersion"`
		Title         string         `json:"title"`
		Columns       int            `json:"columns"`
		Breakpoints   map[string]any `json:"breakpoints"`
		Widgets       []shareWidget  `json:"widgets"`
	}{
		SchemaVersion: 1, Title: definition.Title, Columns: definition.Canvas.Grid.Columns,
		Breakpoints: map[string]any{"base": 0}, Widgets: make([]shareWidget, 0, len(definition.Widgets)),
	}
	// Parse the breakpoints as data before copying them. The public renderer
	// receives neither raw theme properties nor arbitrary URLs.
	var breakpoints map[string]json.RawMessage
	if err := json.Unmarshal(definition.Canvas.Breakpoints, &breakpoints); err != nil && len(definition.Canvas.Breakpoints) != 0 {
		return nil, nil, invalid()
	}
	for label, raw := range breakpoints {
		if len(label) > 32 {
			return nil, nil, invalid()
		}
		if raw[0] == '{' {
			var breakpoint shareBreakpoint
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&breakpoint); err != nil || !validShareBreakpointWidth(breakpoint.MinWidth) ||
				breakpoint.Columns < 1 || breakpoint.Columns > 100 ||
				(label == "base" && breakpoint.Columns != payload.Columns) {
				return nil, nil, invalid()
			}
			payload.Breakpoints[label] = breakpoint
			continue
		}
		var width *float64
		if err := json.Unmarshal(raw, &width); err != nil || !validShareBreakpointWidth(width) {
			return nil, nil, invalid()
		}
		payload.Breakpoints[label] = *width
	}
	for _, slot := range definition.Slots {
		if slot.Type != "device" || slot.DefaultBinding.Kind != "device" || core.ValidateToken(slot.DefaultBinding.DeviceToken) != nil {
			return nil, nil, invalid()
		}
	}
	ids := make(map[string]bool)
	manifest := make([]shareSeries, 0)
	type pair struct{ device, measurement string }
	series := make(map[pair]string)
	devices := make(map[string][]string)
	for _, widget := range definition.Widgets {
		if widget.ID == "" || len(widget.ID) > 128 || ids[widget.ID] || len(widget.Layout) == 0 ||
			!shareWidgetVersionSupported(widget) {
			return nil, nil, invalid()
		}
		ids[widget.ID] = true
		for breakpoint, box := range widget.Layout {
			if _, known := payload.Breakpoints[breakpoint]; !known || box.Mode != "grid" || box.Col < 0 ||
				box.Col > 100 || box.Row < 0 || box.Row > 500 || box.Cols < 1 || box.Cols > 100 || box.Rows < 1 || box.Rows > 100 {
				return nil, nil, invalid()
			}
		}
		if _, ok := widget.Layout["base"]; !ok {
			return nil, nil, invalid()
		}
		options, err := publicWidgetOptions(widget.Type, widget.Options)
		if err != nil {
			return nil, nil, invalid()
		}
		out := shareWidget{ID: widget.ID, Type: widget.Type, Layout: widget.Layout, Options: options}
		switch widget.Type {
		case "label":
			if widget.Datasource != nil {
				return nil, nil, invalid()
			}
		case "gauge", "latest-card", "timeseries-chart":
			source := widget.Datasource
			if source == nil || len(source.Measurements) == 0 || len(source.Measurements) > maxShareSeries ||
				(widget.Type != "timeseries-chart" && len(source.Measurements) != 1) {
				return nil, nil, invalid()
			}
			if rawMetric, ok := widget.Options["measurement"]; ok {
				var metric string
				if err := json.Unmarshal(rawMetric, &metric); err != nil || len(source.Measurements) != 1 || metric != source.Measurements[0] {
					return nil, nil, invalid()
				}
			}
			if rawGroup, ok := widget.Options["groupBy"]; ok {
				var group string
				if err := json.Unmarshal(rawGroup, &group); err != nil || group != "measurement" {
					return nil, nil, invalid()
				}
			}
			device := source.DeviceToken
			switch source.Kind {
			case "slot":
				if device != "" {
					return nil, nil, invalid()
				}
				device = definition.Slots[source.Slot].DefaultBinding.DeviceToken
			case "device":
				if source.Slot != "" {
					return nil, nil, invalid()
				}
			default:
				return nil, nil, invalid()
			}
			if core.ValidateToken(device) != nil {
				return nil, nil, invalid()
			}
			for _, measurement := range source.Measurements {
				if measurement == "" || len(measurement) > 128 || strings.TrimSpace(measurement) != measurement {
					return nil, nil, invalid()
				}
				key := pair{device, measurement}
				id := series[key]
				if id == "" {
					if len(manifest) == maxShareSeries {
						return nil, nil, invalid()
					}
					id = uuid.NewString()
					series[key] = id
					manifest = append(manifest, shareSeries{ID: id, DeviceToken: device, Measurement: measurement})
					devices[device] = append(devices[device], measurement)
				}
				out.Series = append(out.Series, id)
			}
		default:
			return nil, nil, invalid()
		}
		payload.Widgets = append(payload.Widgets, out)
	}
	for device, measurements := range devices {
		id, err := targets.EligibleDevice(ctx, tenant, customer, customerID, device, measurements)
		if err != nil || id == "" {
			return nil, nil, integrity.NewRefusal(integrity.ClassInvalid, "a measurement or device could not be verified for this customer")
		}
		for i := range manifest {
			if manifest[i].DeviceToken == device {
				manifest[i].DeviceID = id
			}
		}
	}
	renderJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	if len(renderJSON) > sharelink.MaxResponseBytes-4096 {
		return nil, nil, invalid()
	}
	manifestJSON, err := json.Marshal(manifest)
	return renderJSON, manifestJSON, err
}

func validShareBreakpointWidth(width *float64) bool {
	return width != nil && *width >= 0 && *width <= 10000
}

func shareWidgetVersionSupported(widget shareInputWidget) bool {
	if widget.Widget == nil {
		return true
	}
	current := 1
	if widget.Type == "timeseries-chart" {
		current = 2
	}
	return widget.Widget.SDKAPIVersion <= 1 &&
		widget.Widget.OptionsVersion >= 1 && widget.Widget.OptionsVersion <= current
}

// Public options are scalar presentation data. Options for secondary queries,
// assets, code, and dynamic bindings have no representation here.
func publicWidgetOptions(kind string, raw map[string]json.RawMessage) (map[string]any, error) {
	out := make(map[string]any, len(raw))
	for name, value := range raw {
		switch name {
		case "text", "title", "unit", "label", "subtitle", "align", "variant", "groupBy", "measurement":
			var text string
			if err := json.Unmarshal(value, &text); err != nil || len(text) > 2048 || (name == "text" && kind != "label") {
				return nil, errors.New("invalid public widget text option")
			}
			if name == "measurement" || name == "groupBy" {
				// Both are resolved into the server-owned series list.
				continue
			}
			out[name] = text
		case "min", "max", "decimals", "precision", "fontSize", "maxSeries", "staleAfterSeconds", "window", "windowSeconds":
			var number float64
			if err := json.Unmarshal(value, &number); err != nil || number < -1e12 || number > 1e12 ||
				((name == "decimals" || name == "precision") && (number < 0 || number > 12)) {
				return nil, errors.New("invalid public widget numeric option")
			}
			out[name] = number
		case "showLegend", "flashOnChange", "sparkline":
			var flag bool
			if err := json.Unmarshal(value, &flag); err != nil {
				return nil, err
			}
			out[name] = flag
		case "markAlarms", "markCommands":
			var flag bool
			if err := json.Unmarshal(value, &flag); err != nil || flag {
				return nil, errors.New("public charts cannot read alarms or commands")
			}
		case "markAlarmsScope":
			// The chart descriptor writes this default even without alarm access.
			var scope string
			if err := json.Unmarshal(value, &scope); err != nil || scope != "series" {
				return nil, errors.New("unsupported public chart option")
			}
		default:
			return nil, errors.New("unsupported public widget option")
		}
	}
	return out, nil
}
