// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// The officepulse board (`op-dashboard`): what a facilities manager opens to see whether the
// building is comfortable, what it is costing, and what needs somebody's attention.
//
// The first screen answers "is the building fine?": open alarms, rooms with poor air, electricity
// used over the last day against the day before, the people in the building, the plan of both floors
// with a dot per room, and the room list, whose rows pick the room. The second holds the picked room's temperature and air, the
// air in every room, electricity and water by the hour with the day before drawn beside them, and
// the alarms, which open. From a wide viewport the room list is wider.
//
// Every band is the rule's own constant, so a gauge, a table cell and an alarm cannot disagree
// about where "poor air" or "too hot" starts.
//
// The board is authored for the compressed day (OfficepulseDayLength): its time range is one sim
// day and its hourly bars are one-minute buckets. On a real building the same board would carry a
// 24-hour range and an hour resolution; nothing else about it changes.

const (
	OfficepulseDashboardToken = "op-dashboard"

	officeSlotRoom     = "room"
	officeSlotBuilding = "building"
	officeSlotPower    = "powerMeter"
	officeSlotWater    = "waterMeter"

	// The board's span is one sim day, so "previous period" is the day before and a stat card's sum
	// is the day so far.
	officepulseTimeRangeSeconds = int(OfficepulseDayLength / 1e9)
	// officepulseHourBucket is one sim hour of wall time, the width of an hourly bar, as the
	// chart's bucketResolution spells it.
	officepulseHourBucket = "60"
	// A room that has not reported for this long is marked stale: ten intervals at the demo cadence.
	officepulseStaleSeconds = 60
)

// officeCO2Bands, officeTempBands and officeHumidityBands are the comfort bands, from the rules'
// own numbers. A band starts at its value and runs to the next; the label is what a person reads.
var (
	officeCO2Bands = []widgetThreshold{
		{Value: 0, Level: "normal", Label: "Fresh"},
		{Value: OfficepulseCO2FairPPM, Level: "warning", Label: "Getting stuffy"},
		{Value: OfficepulseCO2PoorPPM, Level: SeverityMinor, Label: "Poor"},
		{Value: OfficepulseCO2VeryPoorPPM, Level: SeverityMajor, Label: "Very poor"},
	}
	officeTempBands = []widgetThreshold{
		{Value: 0, Level: SeverityMinor, Label: "Too cold"},
		{Value: officepulseChillC, Level: "warning", Label: "Cool"},
		{Value: OfficepulseCoolC, Level: "normal", Label: "Comfortable"},
		{Value: OfficepulseWarmC, Level: "warning", Label: "Warm"},
		{Value: OfficepulseTooHotC, Level: SeverityMajor, Label: "Too hot"},
	}
	officeHumidityBands = []widgetThreshold{
		{Value: 0, Level: "warning", Label: "Dry"},
		{Value: 30, Level: "normal", Label: "Comfortable"},
		{Value: 60, Level: "warning", Label: "Humid"},
	}
)

// officePlanRoom is a room's rectangle on the 600 x 400 plan, in plan units. A room with no token is
// drawn and named but carries no sensor, so it has no dot.
type officePlanRoom struct {
	token, label string
	x, y, w, h   float64
}

// officePlanFloor is where a floor's drawing starts on the plan and its rooms. Every floor is 190
// units tall: a row of rooms, a corridor, a row of rooms, with the stairs and the lift in the
// column on the left.
type officePlanFloor struct {
	name  string
	y     float64
	rooms []officePlanRoom
}

const (
	officePlanW        = 600.0
	officePlanH        = 400.0
	officePlanFloorH   = 190.0
	officePlanRowH     = 80.0
	officePlanCorridor = 30.0
	officePlanCore     = 62.0 // the stairs and lift column
)

// officePlanFloors lays out both floors. Rooms run edge to edge across the width, so the drawing
// fills its frame.
func officePlanFloors() []officePlanFloor {
	row := func(oy float64, bottom bool, specs ...officePlanRoom) []officePlanRoom {
		y := oy
		if bottom {
			y = oy + officePlanRowH + officePlanCorridor
		}
		x := 8 + officePlanCore
		out := make([]officePlanRoom, 0, len(specs))
		for _, r := range specs {
			r.x, r.y, r.h = x, y, officePlanRowH
			x += r.w
			out = append(out, r)
		}
		return out
	}
	r := func(token, label string, w float64) officePlanRoom {
		return officePlanRoom{token: token, label: label, w: w}
	}
	ground := officePlanFloor{name: "Ground floor", y: 8}
	ground.rooms = append(row(ground.y, false, r("office-reception", "Reception", 150), r("office-open-plan-a", "Open plan A", 232), r("", "Toilets", 140)),
		row(ground.y, true, r("office-meeting-room-1", "Meeting room 1", 190), r("office-kitchen", "Kitchen", 190), r("", "Stores", 142))...)
	first := officePlanFloor{name: "First floor", y: 8 + officePlanFloorH + 4}
	first.rooms = append(row(first.y, false, r("office-open-plan-b", "Open plan B", 240), r("office-meeting-room-2", "Meeting room 2", 142), r("", "Toilets", 140)),
		row(first.y, true, r("office-meeting-room-3", "Meeting room 3", 190), r("office-quiet-room", "Quiet room", 190), r("", "Stores", 142))...)
	return []officePlanFloor{ground, first}
}

// officePlanDataURI draws both floors as one SVG: the outline, the corridor, the stairs and the lift,
// and a rectangle and a name for each room.
//
// A data: URI, like the widget gallery's image, because a board that fetched its plan would fail
// closed behind an air-gapped deploy's egress policy and read as a broken widget. The strokes and
// text are a mid grey that reads on the light and the dark theme alike, and the fills are
// translucent, so the plan takes the board's own background.
func officePlanDataURI() string {
	var b strings.Builder
	const ink = "#7b8794"
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %g %g" font-family="sans-serif">`, officePlanW, officePlanH)
	box := func(x, y, w, h, fill float64, label string, size int) {
		fmt.Fprintf(&b, `<rect x="%g" y="%g" width="%g" height="%g" fill="%s" fill-opacity="%g" stroke="%s" stroke-width="2"/>`, x, y, w, h, ink, fill, ink)
		if label != "" {
			fmt.Fprintf(&b, `<text x="%g" y="%g" font-size="%d" fill="%s">%s</text>`, x+8, y+20, size, ink, label)
		}
	}
	for _, f := range officePlanFloors() {
		fmt.Fprintf(&b, `<rect x="8" y="%g" width="584" height="%g" fill="none" stroke="%s" stroke-width="4"/>`, f.y, officePlanFloorH, ink)
		// the corridor, named for the floor it serves
		fmt.Fprintf(&b, `<rect x="8" y="%g" width="584" height="%g" fill="%s" fill-opacity="0.05" stroke="%s" stroke-width="1" stroke-dasharray="6 4"/>`,
			f.y+officePlanRowH, officePlanCorridor, ink, ink)
		fmt.Fprintf(&b, `<text x="%g" y="%g" font-size="15" font-weight="bold" fill="%s">%s</text>`, 8+officePlanCore+10, f.y+officePlanRowH+20, ink, f.name)
		box(8, f.y, officePlanCore, officePlanRowH, 0.2, "Stairs", 14)
		box(8, f.y+officePlanRowH+officePlanCorridor, officePlanCore, officePlanRowH, 0.2, "Lift", 14)
		for _, r := range f.rooms {
			fill := 0.10
			if r.token == "" {
				fill = 0.04
			}
			box(r.x, r.y, r.w, r.h, fill, r.label, 15)
		}
	}
	b.WriteString(`</svg>`)
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(b.String()))
}

// officeHotspots puts a dot in each sensed room, coloured by the room's CO2, below the room's name.
func officeHotspots() []map[string]any {
	var out []map[string]any
	for _, f := range officePlanFloors() {
		for _, r := range f.rooms {
			if r.token == "" {
				continue
			}
			out = append(out, map[string]any{
				"x":           round3((r.x + 18) / officePlanW),
				"y":           round3((r.y + r.h*0.64) / officePlanH),
				"label":       r.label,
				"deviceToken": r.token,
				"measurement": OfficepulseCO2Key,
				"unit":        "ppm",
				"labelMode":   "value",
				"action":      "device",
			})
		}
	}
	return out
}

// officeAt gives a widget its own placement from the named breakpoint up. Every widget carries one
// at every breakpoint, so each arrangement is a whole one and not a patch on the base.
func officeAt(w dashboardWidget, breakpoint string, b box) dashboardWidget {
	w.Layout[breakpoint] = dashboardPlacement{Mode: "grid", Col: b.col, Row: b.row, Cols: b.cols, Rows: b.rows}
	return w
}

// The viewport widths from which the laptop and the wide arrangements apply.
const (
	officeLaptopMinWidth = 1100
	officeWideMinWidth   = 1500
)

func buildOfficepulseDashboard() (string, error) {
	slots := map[string]dashboardSlot{
		officeSlotBuilding: harborAnchor("Building", "area", OfficepulseBuilding),
		// Not scoped to the building: a scoped slot would offer only the building's own devices, and
		// the meters are not among them. The table rows and the alarm rows pick the room.
		officeSlotRoom: {
			Type:           "device",
			Label:          "Room",
			DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: "office-meeting-room-3"},
		},
		officeSlotPower: {Type: "device", Label: "Electricity meter",
			DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: OfficepulsePowerMeter}},
		officeSlotWater: {Type: "device", Label: "Water meter",
			DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: OfficepulseWaterMeter}},
	}
	on := func(slot string, metrics ...string) widgetSubject {
		return widgetSubject{Slot: slot, Measurements: metrics}
	}
	onBuilding := on(officeSlotBuilding)

	// First screen: is the building fine? Four numbers, the plan, the room list.
	alarms := buildAlarmSeverityWidget("op-alarm-severity", box{0, 3, 0, 3}, onBuilding, "Open alarms", "")
	poorAir := buildFleetCountWidget("op-poor-air", box{3, 3, 0, 3}, on(officeSlotBuilding, OfficepulseCO2Key),
		"Rooms with poor air", "attention", OfficepulseCO2Key,
		[]widgetThreshold{{Value: 0, Level: "normal"}, {Value: OfficepulseCO2PoorPPM, Level: SeverityMinor, Label: "poor air"}})
	energy := buildStatCardWidget("op-energy-total", box{6, 3, 0, 3}, on(officeSlotPower, OfficepulseEnergyKey),
		"Electricity, last 24 hours", OfficepulseEnergyKey, "sum", "kWh", 0, 0, nil)
	energy.Options["sparkline"] = true
	energy.Options["previousPeriodDelta"] = true
	energy.Options["deltaPolarity"] = "lowerIsBetter"
	people := dashboardWidget{
		Id: "op-people-total", Type: "fleet-total", Layout: box{9, 3, 0, 3}.layout(),
		Datasource: &dashboardDatasource{
			Kind:         "fleet",
			Target:       &dashboardFleetTarget{Kind: "deviceType", Token: OfficepulseRoomType},
			Measurements: []string{OfficepulseOccupancyKey},
		},
		Options: map[string]any{"title": "People in the building", "stat": "sum", "precision": 0},
	}

	plan := buildImageWidget("op-plan", box{0, 6, 3, 4}, "Floor plan · air quality in each room",
		officePlanDataURI(), "A plan of both floors with the corridor, stairs and lift, and each room's air quality in ppm, coloured by how good it is", "contain")
	plan.Options["hotspots"] = officeHotspots()
	// The dots take the same bands as the room list's air column, and a click picks the room.
	plan.Options["thresholds"] = officeBandsNamed(OfficepulseCO2Key, officeCO2Bands)
	plan.Options["selectionTarget"] = officeSlotRoom

	rooms := buildFleetTableWidget("op-rooms", box{6, 6, 3, 4}, onBuilding, "Rooms",
		[]map[string]any{
			{"measurement": OfficepulseTemperatureKey, "label": "Temp", "unit": "°C", "precision": 1},
			{"measurement": OfficepulseHumidityKey, "label": "Humidity", "unit": "%", "precision": 0},
			{"measurement": OfficepulseCO2Key, "label": "CO₂", "unit": "ppm", "precision": 0},
			{"measurement": OfficepulseOccupancyKey, "label": "People", "precision": 0},
		},
		append(sitepulseFleetBands(OfficepulseCO2Key, officeCO2Bands), sitepulseFleetBands(OfficepulseTemperatureKey, officeTempBands)...),
		officepulseStaleSeconds, "")
	rooms.Options["selectionTarget"] = officeSlotRoom

	// Second screen: the picked room, then the building's use by the hour, then the alarms.
	temp := buildGaugeWidget("op-room-temp", box{0, 3, 7, 3}, on(officeSlotRoom, OfficepulseTemperatureKey),
		"Room temperature", OfficepulseTemperatureKey, "°C", 10, 35)
	temp = withThresholds(temp, thresholdsOf(officeTempBands)...)
	temp.Options["showBandLabel"] = true
	temp.Options["precision"] = 1
	air := buildGaugeWidget("op-room-air", box{3, 3, 7, 3}, on(officeSlotRoom, OfficepulseCO2Key),
		"Room air quality (CO₂)", OfficepulseCO2Key, "ppm", 400, 2000)
	air = withThresholds(air, thresholdsOf(officeCO2Bands)...)
	air.Options["showBandLabel"] = true
	air.Options["precision"] = 0
	airLines := officeRoomLines("op-air-by-room", box{6, 6, 7, 3}, onBuilding, "Air quality in every room (CO₂)",
		OfficepulseCO2Key, "ppm", 400, 1600, []widgetThreshold{{Value: OfficepulseCO2PoorPPM, Level: SeverityMinor, Label: "Poor"}})

	kwh := officeHourlyBars("op-energy-by-hour", box{0, 4, 10, 3}, on(officeSlotPower, OfficepulseEnergyKey),
		"Electricity used each hour", "kWh")
	litres := officeHourlyBars("op-water-by-hour", box{4, 4, 10, 3}, on(officeSlotWater, OfficepulseWaterKey),
		"Water used each hour", "L")

	table := buildAlarmTableWidget("op-alarms", box{8, 4, 10, 3}, onBuilding, "Alarms", officeSlotRoom)
	table.Options["viewerFilters"] = true

	// Three arrangements. Below a laptop (the base) the alarms take a row of their own, because a
	// table in a third of a phone-sized width clips its value column. From a laptop up the alarms
	// sit beside the two hourly charts, which is what keeps the board to about two screens. From a
	// wide viewport the plan is narrower and the room list wider: a table of five measurements wants
	// the width a 1900-pixel screen has, and the plan does not.
	widgets := []dashboardWidget{alarms, poorAir, energy, people, plan, rooms, temp, air, airLines, kwh, litres, table}
	stacked := map[string]box{
		"op-energy-by-hour": {0, 6, 10, 3}, "op-water-by-hour": {6, 6, 10, 3}, "op-alarms": {0, 12, 13, 3},
	}
	wide := map[string]box{"op-plan": {0, 5, 3, 4}, "op-rooms": {5, 7, 3, 4}}
	for i := range widgets {
		p := widgets[i].Layout["base"] // as authored: the laptop arrangement
		laptop := box{p.Col, p.Cols, p.Row, p.Rows}
		widgets[i] = officeAt(widgets[i], "laptop", laptop)
		if b, ok := stacked[widgets[i].Id]; ok {
			widgets[i].Layout["base"] = dashboardPlacement{Mode: "grid", Col: b.col, Row: b.row, Cols: b.cols, Rows: b.rows}
		}
		b, ok := wide[widgets[i].Id]
		if !ok {
			b = laptop
		}
		widgets[i] = officeAt(widgets[i], "wide", b)
	}

	canvas := widgetlabCanvas()
	canvas.Breakpoints = map[string]int{"base": 0, "laptop": officeLaptopMinWidth, "wide": officeWideMinWidth}
	def := dashboardDefinition{
		SchemaVersion: dashboardSchemaVersion,
		Title:         "Smart office",
		Canvas:        canvas,
		Slots:         slots,
		Widgets:       widgets,
		TimeRange:     &dashboardTimeRange{DefaultSeconds: officepulseTimeRangeSeconds},
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return "", fmt.Errorf("marshal officepulse dashboard definition: %w", err)
	}
	return string(raw), nil
}

// thresholdsOf converts the shared band type to the one withThresholds takes.
func thresholdsOf(bands []widgetThreshold) []dashboardThreshold {
	out := make([]dashboardThreshold, 0, len(bands))
	for _, b := range bands {
		out = append(out, dashboardThreshold{Value: b.Value, Level: b.Level, Label: b.Label})
	}
	return out
}

// officeRoomLines is a chart of one measurement with a line for each room of the floor.
func officeRoomLines(id string, b box, s widgetSubject, title, measurement, unit string, min, max float64, bands []widgetThreshold) dashboardWidget {
	w := buildTimeSeriesChartWidget(id, b, widgetSubject{Slot: s.Slot, Measurements: []string{measurement}}, title)
	delete(w.Options, "windowSeconds")
	w.Options["groupBy"] = "device"
	w.Options["measurement"] = measurement
	w.Options["maxSeries"] = 8
	w.Options["unit"] = unit
	w.Options["min"] = min
	w.Options["max"] = max
	w.Options["thresholds"] = bands
	return w
}

// officeHourlyBars is the amount used in each sim hour as a bar, with the day before drawn beside it.
// The measurement is the amount used in each reading interval, so a bucket's sum is the hour's use.
func officeHourlyBars(id string, b box, s widgetSubject, title, unit string) dashboardWidget {
	w := buildTimeSeriesChartWidget(id, b, s, title)
	delete(w.Options, "windowSeconds")
	w.Options["seriesType"] = "bar"
	w.Options["bucketStatistic"] = "sum"
	w.Options["bucketResolution"] = officepulseHourBucket
	w.Options["compareTo"] = "previousPeriod"
	w.Options["unit"] = unit
	w.Options["precision"] = 0
	return w
}

// officeBandsNamed is the comfort bands as the image widget's thresholds: a band for a measurement,
// named for the tooltip and the accessible text.
func officeBandsNamed(measurement string, bands []widgetThreshold) []map[string]any {
	out := make([]map[string]any, 0, len(bands))
	for _, b := range bands {
		out = append(out, map[string]any{"measurement": measurement, "value": b.Value, "level": b.Level, "label": b.Label})
	}
	return out
}
