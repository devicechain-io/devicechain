// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// The officepulse board (`op-dashboard`): what a facilities manager opens to see whether the
// building is comfortable, what it is costing, and what needs somebody's attention.
//
// Top to bottom: four numbers (open alarms, rooms with poor air, electricity and water used with
// the change against the day before); both floors as plans with a dot per room that turns amber
// when the air is poor, beside a table of the selected floor's rooms whose rows pick the room;
// the picked room's temperature, air, humidity and people; one line per room for temperature and
// for CO2; electricity and water by the hour with the day before drawn beside them; and the
// alarms, which open.
//
// Every band is the rule's own constant, so a gauge, a table cell and an alarm cannot disagree
// about where "poor air" or "too hot" starts.
//
// The board is authored for the compressed day (OfficepulseDayLength): its time range is one sim
// day and its hourly bars are one-minute buckets. On a real building the same board would carry a
// 24-hour range and an hour resolution; nothing else about it changes.

const (
	OfficepulseDashboardToken = "op-dashboard"

	officeSlotFloor    = "floor"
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

// officePlan is one floor's drawing and where each room's dot goes on it.
type officePlan struct {
	floor string
	title string
	rooms []officePlanRoom
}

// officePlanRoom is a room's rectangle on a 600 x 300 plan, in plan units.
type officePlanRoom struct {
	token, label string
	x, y, w, h   float64
}

var officePlans = []officePlan{
	{floor: OfficepulseFloorGround, title: "Ground floor · air quality", rooms: []officePlanRoom{
		{"op-room-101", "Reception", 10, 10, 150, 130},
		{"op-room-102", "Open plan A", 160, 10, 290, 170},
		{"op-room-103", "Meeting room 1", 450, 10, 140, 110},
		{"op-room-104", "Kitchen", 450, 120, 140, 170},
	}},
	{floor: OfficepulseFloorFirst, title: "First floor · air quality", rooms: []officePlanRoom{
		{"op-room-201", "Open plan B", 10, 10, 290, 170},
		{"op-room-202", "Meeting room 2", 300, 10, 150, 110},
		{"op-room-203", "Meeting room 3", 450, 10, 140, 110},
		{"op-room-204", "Quiet room", 450, 120, 140, 170},
	}},
}

// officePlanDataURI draws a floor as an SVG: the outline, a rectangle and a name for each room.
//
// A data: URI, like the widget gallery's image, because a board that fetched its plan would fail
// closed behind an air-gapped deploy's egress policy and read as a broken widget. The strokes and
// text are a mid grey that reads on the light and the dark theme alike, and the fills are
// translucent, so the plan takes the board's own background.
func officePlanDataURI(p officePlan) string {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 600 300">`)
	b.WriteString(`<rect x="10" y="10" width="580" height="280" fill="none" stroke="#7b8794" stroke-width="4"/>`)
	for _, r := range p.rooms {
		fmt.Fprintf(&b, `<rect x="%g" y="%g" width="%g" height="%g" fill="#7b8794" fill-opacity="0.10" stroke="#7b8794" stroke-width="2"/>`,
			r.x, r.y, r.w, r.h)
		fmt.Fprintf(&b, `<text x="%g" y="%g" font-family="sans-serif" font-size="17" fill="#7b8794">%s</text>`,
			r.x+10, r.y+26, r.label)
	}
	b.WriteString(`</svg>`)
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(b.String()))
}

// officeHotspots puts one dot at the middle of each room, coloured by the room's CO2.
func officeHotspots(p officePlan) []map[string]any {
	out := make([]map[string]any, 0, len(p.rooms))
	for _, r := range p.rooms {
		out = append(out, map[string]any{
			"x":           round3((r.x + r.w/2) / 600),
			"y":           round3((r.y + r.h/2 + 8) / 300),
			"label":       r.label,
			"deviceToken": r.token,
			"measurement": OfficepulseCO2Key,
			"warningAt":   OfficepulseCO2PoorPPM,
		})
	}
	return out
}

func buildOfficepulseDashboard() (string, error) {
	slots := map[string]dashboardSlot{
		officeSlotBuilding: harborAnchor("Building", "area", OfficepulseBuilding),
		officeSlotFloor:    withCandidates(harborAnchor("Floor", "area", OfficepulseFloorFirst), OfficepulseFloorTypeToken),
		officeSlotRoom: {
			Type:           "device",
			Label:          "Room",
			DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: "op-room-203"},
			Scope:          &dashboardScope{Parent: officeSlotFloor, Strategy: "manual"},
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
	onFloor := on(officeSlotFloor)

	// The four numbers.
	alarms := buildAlarmSeverityWidget("op-alarm-severity", box{0, 3, 1, 3}, onBuilding, "Open alarms", "")
	poorAir := buildFleetCountWidget("op-poor-air", box{3, 3, 1, 3}, on(officeSlotFloor, OfficepulseCO2Key),
		"Rooms with poor air", "attention", OfficepulseCO2Key,
		[]widgetThreshold{{Value: 0, Level: "normal"}, {Value: OfficepulseCO2PoorPPM, Level: SeverityMinor}})
	energy := buildStatCardWidget("op-energy-total", box{6, 3, 1, 3}, on(officeSlotPower, OfficepulseEnergyKey),
		"Electricity used", OfficepulseEnergyKey, "sum", "kWh", 0, 0, nil)
	energy.Options["sparkline"] = true
	energy.Options["previousPeriodDelta"] = true
	water := buildStatCardWidget("op-water-total", box{9, 3, 1, 3}, on(officeSlotWater, OfficepulseWaterKey),
		"Water used", OfficepulseWaterKey, "sum", "L", 0, 0, nil)
	water.Options["sparkline"] = true
	water.Options["previousPeriodDelta"] = true

	// The floors.
	widgets := []dashboardWidget{
		buildEntitySelectorWidget("op-floor-select", box{0, 6, 0, 1}, "Floor", officeSlotFloor),
		buildEntitySelectorWidget("op-room-select", box{6, 6, 0, 1}, "Room", officeSlotRoom),
		alarms, poorAir, energy, water,
	}
	for i, p := range officePlans {
		w := buildImageWidget("op-plan-"+strconv.Itoa(i+1), box{0, 6, 4 + 3*i, 3}, p.title,
			officePlanDataURI(p), p.title+": a plan of the rooms, each with a dot that turns amber when its air is poor", "contain")
		w.Options["hotspots"] = officeHotspots(p)
		widgets = append(widgets, w)
	}

	rooms := buildFleetTableWidget("op-rooms", box{6, 6, 4, 3}, onFloor, "Rooms on this floor",
		[]map[string]any{
			{"measurement": OfficepulseTemperatureKey, "label": "Temp", "unit": "°C", "precision": 1},
			{"measurement": OfficepulseHumidityKey, "label": "Humidity", "unit": "%", "precision": 0},
			{"measurement": OfficepulseCO2Key, "label": "CO₂", "unit": "ppm", "precision": 0},
			{"measurement": OfficepulseOccupancyKey, "label": "People", "precision": 0},
		},
		append(sitepulseFleetBands(OfficepulseCO2Key, officeCO2Bands), sitepulseFleetBands(OfficepulseTemperatureKey, officeTempBands)...),
		officepulseStaleSeconds, "")
	rooms.Options["selectionTarget"] = officeSlotRoom
	// Who is where, a bar for each room of the floor.
	whoIsWhere := buildDeviceBarChartWidget("op-people-by-room", box{6, 6, 7, 3}, on(officeSlotFloor, OfficepulseOccupancyKey),
		"People in each room", OfficepulseOccupancyKey, "people", "none")
	whoIsWhere.Options["precision"] = 0
	widgets = append(widgets, rooms, whoIsWhere)

	// The picked room.
	temp := buildGaugeWidget("op-room-temp", box{0, 3, 10, 3}, on(officeSlotRoom, OfficepulseTemperatureKey),
		"Temperature", OfficepulseTemperatureKey, "°C", 10, 35)
	temp = withThresholds(temp, thresholdsOf(officeTempBands)...)
	temp.Options["showBandLabel"] = true
	temp.Options["precision"] = 1
	air := buildGaugeWidget("op-room-air", box{3, 3, 10, 3}, on(officeSlotRoom, OfficepulseCO2Key),
		"Air quality (CO₂)", OfficepulseCO2Key, "ppm", 400, 2000)
	air = withThresholds(air, thresholdsOf(officeCO2Bands)...)
	air.Options["showBandLabel"] = true
	air.Options["precision"] = 0
	humidity := buildGaugeWidget("op-room-humidity", box{6, 3, 10, 3}, on(officeSlotRoom, OfficepulseHumidityKey),
		"Humidity", OfficepulseHumidityKey, "%", 0, 100)
	humidity = withThresholds(humidity, thresholdsOf(officeHumidityBands)...)
	humidity.Options["showBandLabel"] = true
	humidity.Options["precision"] = 0
	people := buildStatCardWidget("op-room-people", box{9, 3, 10, 3}, on(officeSlotRoom, OfficepulseOccupancyKey),
		"People in the room", OfficepulseOccupancyKey, "last", "", 0, 0, nil)
	people.Options["sparkline"] = true
	widgets = append(widgets, temp, air, humidity, people)

	// One line per room of the floor.
	tempLines := officeRoomLines("op-temp-by-room", box{0, 6, 13, 4}, onFloor, "Temperature by room",
		OfficepulseTemperatureKey, "°C", 14, 30, []widgetThreshold{{Value: OfficepulseTooHotC, Level: SeverityMajor, Label: "Too hot"}})
	airLines := officeRoomLines("op-air-by-room", box{6, 6, 13, 4}, onFloor, "Air quality by room (CO₂)",
		OfficepulseCO2Key, "ppm", 400, 1600, []widgetThreshold{{Value: OfficepulseCO2PoorPPM, Level: SeverityMinor, Label: "Poor"}})
	widgets = append(widgets, tempLines, airLines)

	// The building's electricity and water by the hour, with the day before beside it.
	kwh := officeHourlyBars("op-energy-by-hour", box{0, 6, 17, 4}, on(officeSlotPower, OfficepulseEnergyKey),
		"Electricity used each hour", "kWh")
	litres := officeHourlyBars("op-water-by-hour", box{6, 6, 17, 4}, on(officeSlotWater, OfficepulseWaterKey),
		"Water used each hour", "L")
	widgets = append(widgets, kwh, litres)

	// The alarms, newest first, where a room's name opens it in the cards above.
	table := buildAlarmTableWidget("op-alarms", box{0, 12, 21, 4}, onBuilding, "Alarms", officeSlotRoom)
	table.Options["viewerFilters"] = true
	widgets = append(widgets, table)

	def := dashboardDefinition{
		SchemaVersion: dashboardSchemaVersion,
		Title:         "Smart office",
		Canvas:        widgetlabCanvas(),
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
	w.Options["maxSeries"] = 6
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
