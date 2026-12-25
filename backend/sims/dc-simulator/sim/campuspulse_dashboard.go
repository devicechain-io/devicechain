// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const (
	CampusDashboardToken = "cp-dashboard"
	campusSelectedSlot   = "building"
	campusAreaSlot       = "campus"
	campusSummarySlot    = "electricity"
	campusSolarSlot      = "roof"
	campusBatterySlot    = "battery"
	campusPoolSlot       = "pool"
)

// The campus drawing every campus board shows. It names the buildings itself.
//
//go:embed campus_plan.svg
var campusPlanSVG []byte

// Where a building's pin stands, as fractions of the drawing, in campusBuildings order: at the left
// of its roof, so a value beside the pin covers that roof and not the next building's name.
var campusPins = [...][2]float64{
	{0.598, 0.274}, {0.74, 0.435}, {0.468, 0.458}, {0.611, 0.597},
	{0.46, 0.186}, {0.14, 0.42}, {0.323, 0.617}, {0.306, 0.308},
}

func campusPlan(id string, b box, title, alt, measurement string, bands []widgetThreshold) dashboardWidget {
	w := buildImageWidget(id, b, title, "data:image/svg+xml;base64,"+base64.StdEncoding.EncodeToString(campusPlanSVG), alt, "contain")
	spots := make([]map[string]any, 0, len(campusPins))
	for i, b := range campusBuildings() {
		spots = append(spots, map[string]any{
			"x": campusPins[i][0], "y": campusPins[i][1], "label": b.name, "deviceToken": b.token, "measurement": measurement,
		})
	}
	w.Options["hotspots"] = spots
	levels := make([]map[string]any, 0, len(bands))
	for _, band := range bands {
		level := map[string]any{"measurement": measurement, "value": band.Value, "level": band.Level}
		if band.Label != "" {
			level["label"] = band.Label
		}
		levels = append(levels, level)
	}
	w.Options["thresholds"] = levels
	return w
}

// campusSelects makes a click on a building choose it for the rest of the board.
func campusSelects(plan dashboardWidget) dashboardWidget {
	for _, spot := range plan.Options["hotspots"].([]map[string]any) {
		spot["action"] = "device"
	}
	plan.Options["selectionTarget"] = campusSelectedSlot
	return plan
}

func buildCampuspulseDashboard() (string, error) {
	device := func(label, token string) dashboardSlot {
		return dashboardSlot{Type: "device", Label: label,
			DefaultBinding: &dashboardSlotBinding{Kind: "device", DeviceToken: token}}
	}
	slots := map[string]dashboardSlot{
		campusAreaSlot:     harborAnchor("Alderbank Campus", "area", campusArea),
		campusSelectedSlot: device("Selected building", campusLibrary),
		campusSummarySlot:  device("Campus electricity", campusSummary),
		campusSolarSlot:    device("Workshop solar roof", campusSolar),
		campusBatterySlot:  device("Campus battery", campusBattery),
		campusPoolSlot:     device("Pool", campusPool),
	}
	pick := slots[campusSelectedSlot]
	pick.Scope = &dashboardScope{Parent: campusAreaSlot, Strategy: "manual"}
	slots[campusSelectedSlot] = pick
	on := func(slot string, measurements ...string) widgetSubject {
		return widgetSubject{Slot: slot, Measurements: measurements}
	}

	demandLabel := buildLabelWidget("cp-demand-label", box{0, 3, 0, 1}, "Campus demand now", "center", 16)
	demandLabel.Frame = &dashboardFrame{Variant: "none"}
	total := dashboardWidget{
		Id: "cp-demand", Type: "fleet-total", Layout: box{0, 3, 1, 3}.layout(),
		Datasource: &dashboardDatasource{Kind: "fleet",
			Target: &dashboardFleetTarget{Kind: "deviceType", Token: campusMeterType}, Measurements: []string{campusLoadKey}},
		Options: map[string]any{"title": "Campus demand now", "stat": "sum", "precision": 0, "fleetMaxAgeSeconds": 60},
		// The shared label above the card supplies its visible title.
		Frame: &dashboardFrame{Header: "hide", Elevation: "raised"},
	}
	share := buildStatCardWidget("cp-share", box{3, 3, 0, 4}, on(campusSummarySlot, campusSolarShare),
		"Solar share now", campusSolarShare, "last", "%", 0, 0, nil)
	share.Options["sparkline"] = true
	battery := buildLinearGaugeWidget("cp-charge", box{6, 3, 0, 4}, on(campusBatterySlot, campusChargeKey),
		"Battery charge", campusChargeKey, "%", "bar", 0, 100, nil)
	delete(battery.Options, "thresholds")
	battery.Options["precision"] = 0
	alarms := buildAlarmTableWidget("cp-alarms", box{9, 7, 0, 4}, on(campusAreaSlot), "Open alarms", campusSelectedSlot)
	alarms.Options["state"] = AlarmStateActiveWire
	alarms.Options["maxRows"] = 8

	plan := campusSelects(campusPlan("cp-plan", box{0, 7, 4, 5}, "Alderbank Campus · select a building",
		"A campus plan with eight buildings. The pins show building status.", campusStatusKey, []widgetThreshold{
			{Value: 0, Level: "normal", Label: "Normal"},
			{Value: 1, Level: SeverityMajor, Label: "Possible water leak"},
			{Value: 2, Level: SeverityMajor, Label: "Demand above agreed limit"},
			{Value: 3, Level: SeverityMinor, Label: "Solar inverter tripped"},
		}))
	buildings := buildFleetTableWidget("cp-buildings", box{7, 9, 4, 5},
		on(campusAreaSlot, campusLoadKey, campusLimitKey, campusHeatKey, campusWaterKey), "Buildings by electricity demand",
		[]map[string]any{
			{"measurement": campusLoadKey, "label": "Demand", "unit": "kW", "precision": 0},
			{"measurement": campusLimitKey, "label": "Agreed limit", "unit": "kW", "precision": 0},
			{"measurement": campusHeatKey, "label": "Heat", "unit": "kW", "precision": 0},
			{"measurement": campusWaterKey, "label": "Water flow", "unit": "L/h", "precision": 0},
		}, sitepulseFleetBands(campusWaterKey, []widgetThreshold{
			{Value: 0, Level: "normal"}, {Value: campusLeakLimit + 1, Level: SeverityMajor},
		}), officepulseStaleSeconds, campusLoadKey)
	buildings.Options["selectionTarget"] = campusSelectedSlot

	energy := officeHourlyBars("cp-electricity", box{0, 8, 9, 4}, on(campusSummarySlot, campusEnergyKey),
		"Hourly electricity vs previous day", "kWh")
	use := buildStatCardWidget("cp-electricity-change", box{8, 3, 9, 4}, on(campusSummarySlot, campusEnergyKey),
		"Electricity over one day", campusEnergyKey, "sum", "kWh", 0, 0, nil)
	use.Options["previousPeriodDelta"] = true
	use.Options["deltaPolarity"] = "lowerIsBetter"
	use.Options["bucketResolution"] = officepulseHourBucket
	load := buildTimeSeriesChartWidget("cp-building-load", box{11, 5, 9, 4},
		on(campusSelectedSlot, campusLoadKey, campusLimitKey), "Building demand and agreed limit")
	delete(load.Options, "windowSeconds")
	load.Options["seriesType"] = "area"
	load.Options["bucketResolution"] = officepulseHourBucket
	load.Options["unit"] = "kW"
	load.Options["min"] = 0

	water := buildTimeSeriesChartWidget("cp-pool-water", box{0, 8, 13, 3}, on(campusPoolSlot, campusWaterKey), "Pool water flow")
	delete(water.Options, "windowSeconds")
	water.Options["unit"] = "L/h"
	water.Options["min"] = 0
	roof := buildTimeSeriesChartWidget("cp-roof-output", box{8, 8, 13, 3},
		on(campusSolarSlot, campusSolarOutput, campusSolarTarget), "Workshop solar roof output")
	delete(roof.Options, "windowSeconds")
	roof.Options["seriesType"] = "area"
	roof.Options["bucketResolution"] = officepulseHourBucket
	roof.Options["unit"] = "kW"
	roof.Options["min"] = 0

	widgets := []dashboardWidget{
		officeAt(demandLabel, "wide", box{0, 3, 0, 1}),
		officeAt(total, "wide", box{0, 3, 1, 3}), officeAt(share, "wide", box{3, 3, 0, 4}),
		officeAt(battery, "wide", box{6, 3, 0, 4}), officeAt(alarms, "wide", box{9, 7, 0, 4}),
		officeAt(plan, "wide", box{0, 7, 4, 5}), officeAt(buildings, "wide", box{7, 9, 4, 5}),
		officeAt(energy, "wide", box{0, 7, 9, 4}), officeAt(use, "wide", box{7, 3, 9, 4}),
		officeAt(load, "wide", box{10, 6, 9, 4}),
		officeAt(water, "wide", box{0, 8, 13, 3}), officeAt(roof, "wide", box{8, 8, 13, 3}),
	}
	canvas := widgetlabCanvas()
	canvas.Depth = "solid"
	canvas.Breakpoints = map[string]int{"base": 0, "wide": officeWideMinWidth}
	canvas.Grid.Columns = 16
	canvas.Grid.Padding = 12
	def := dashboardDefinition{
		SchemaVersion: dashboardSchemaVersion,
		Title:         "Alderbank Campus energy",
		Canvas:        canvas, Slots: slots, Widgets: widgets,
		TimeRange: &dashboardTimeRange{DefaultSeconds: officepulseTimeRangeSeconds},
	}
	raw, err := json.Marshal(def)
	if err != nil {
		return "", fmt.Errorf("marshal campuspulse dashboard definition: %w", err)
	}
	return string(raw), nil
}
