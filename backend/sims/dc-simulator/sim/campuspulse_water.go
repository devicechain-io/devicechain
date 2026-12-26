// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/json"
	"fmt"
)

// The board that follows the campus's water. The v2.0 dashboards video films this same
// definition at normal speed, so one title says how long a day takes here and no other depends on it.
const (
	CampusWaterBoardToken = "cp-water"
	campusMainSlot        = "main"
	campusBuildingState   = "building"
)

func campusWaterCanvas() dashboardCanvas {
	canvas := widgetlabCanvas()
	canvas.Depth = "glass"
	canvas.Grid = dashboardGrid{Columns: 18, MinCellSize: 56, Gutter: 12, Padding: 14}
	return canvas
}

func campusDeviceSlot(label, token string) dashboardSlot {
	return dashboardSlot{Type: "device", Label: label, DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: token}}
}

// The level a building's water reaches when it runs in the night. Daytime use stays below it.
func campusWaterBands() []widgetThreshold {
	return []widgetThreshold{{Value: 0, Level: "normal"}, {Value: campusLeakLimit + 1, Level: SeverityMajor, Label: "Water at night"}}
}

func campusWaterPlan(b box) dashboardWidget {
	plan := campusPlan("plan", b, "Water flowing now",
		"Alderbank Campus from above: eight buildings, each marked with the water flowing into it.", campusWaterKey, campusWaterBands())
	for _, spot := range plan.Options["hotspots"].([]map[string]any) {
		spot["labelMode"], spot["unit"] = "value", "L/h"
	}
	return plan
}

// campusLine is a chart over the board's own time range.
func campusLine(id string, b box, slot, title, measurement, unit string) dashboardWidget {
	w := buildTimeSeriesChartWidget(id, b, widgetSubject{Slot: slot, Measurements: []string{measurement}}, title)
	delete(w.Options, "windowSeconds")
	w.Options["unit"], w.Options["min"] = unit, 0
	return w
}

func campusWaterByBuilding(b box) dashboardWidget {
	w := campusLine("by-building", b, campusAreaSlot, "Water by building", campusWaterKey, "L/h")
	w.Options["groupBy"], w.Options["measurement"], w.Options["maxSeries"] = "device", campusWaterKey, len(campusBuildings())
	return w
}

func campusFlowGauge(id string, b box, slot string) dashboardWidget {
	w := buildGaugeWidget(id, b, widgetSubject{Slot: slot, Measurements: []string{campusWaterKey}}, "Flowing now", campusWaterKey, "L/h", 0, 1000)
	w.Options["precision"], w.Options["thresholds"] = 0, campusWaterBands()
	return w
}

func buildCampusWaterBoard() (string, error) {
	used := buildStatCardWidget("used", box{12, 6, 0, 4}, widgetSubject{Slot: campusMainSlot, Measurements: []string{campusWaterUsedKey}},
		"Water used in one campus day (24 minutes)", campusWaterUsedKey, "sum", "L", 0, 0, nil)
	used.Options["sparkline"], used.Options["previousPeriodDelta"] = true, true
	used.Options["deltaPolarity"], used.Options["bucketResolution"] = "lowerIsBetter", officepulseHourBucket
	buildings := buildFleetTableWidget("buildings", box{12, 6, 4, 6},
		widgetSubject{Slot: campusAreaSlot, Measurements: []string{campusWaterKey}}, "Buildings",
		[]map[string]any{{"measurement": campusWaterKey, "label": "Water", "unit": "L/h", "precision": 0}}, nil, 0, campusWaterKey)
	buildings.Options["ageLagSeconds"] = officepulseStaleSeconds
	buildings.Options["selectionTarget"] = campusSelectedSlot
	buildings.PushState = campusBuildingState

	hours := officeHourlyBars("b-hours", box{0, 12, 0, 6}, widgetSubject{Slot: campusSelectedSlot, Measurements: []string{campusWaterKey}},
		"Water, beside the day before", "L/h")
	hours.Options["bucketStatistic"], hours.Options["min"] = "avg", 0
	peak := buildStatCardWidget("b-peak", box{12, 6, 0, 2}, widgetSubject{Slot: campusSelectedSlot, Measurements: []string{campusWaterKey}},
		"Highest", campusWaterKey, "max", "L/h", 0, 0, nil)

	canvas := campusWaterCanvas()
	canvas.FullPage = true
	return campusBoard(dashboardDefinition{
		Title: "Alderbank Campus water", Canvas: canvas,
		Slots: map[string]dashboardSlot{
			campusAreaSlot:     harborAnchor("Alderbank Campus", "area", campusArea),
			campusSelectedSlot: campusDeviceSlot("Building", campusPool),
			campusMainSlot:     campusDeviceSlot("Main water meter", campusWaterMain),
		},
		Widgets:   []dashboardWidget{campusSelects(campusWaterPlan(box{0, 12, 0, 6})), used, buildings, campusWaterByBuilding(box{0, 12, 6, 4})},
		TimeRange: &dashboardTimeRange{DefaultSeconds: officepulseTimeRangeSeconds},
		States: []dashboardState{{Id: campusBuildingState, Name: "Building", DeviceSlot: campusSelectedSlot, Widgets: []dashboardWidget{
			hours, peak, campusFlowGauge("b-now", box{12, 6, 2, 4}, campusSelectedSlot),
			campusLine("b-heat", box{0, 9, 6, 3}, campusSelectedSlot, "Heat", campusHeatKey, "kW"),
			campusLine("b-power", box{9, 9, 6, 3}, campusSelectedSlot, "Power", campusLoadKey, "kW"),
		}}},
	})
}

func campusBoard(def dashboardDefinition) (string, error) {
	def.SchemaVersion = dashboardSchemaVersion
	if len(def.States) > 0 {
		def.SchemaVersion = dashboardStatesSchemaVersion
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return "", fmt.Errorf("marshal the %s board: %w", def.Title, err)
	}
	return string(raw), nil
}
