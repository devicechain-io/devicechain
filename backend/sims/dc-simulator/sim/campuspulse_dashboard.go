// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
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

const campusPlanW, campusPlanH = 620, 350

type campusFootprint struct {
	x, y, width, height int
}

// In campusBuildings order. Roofs and pins share coordinates so the action is always
// drawn on the building it selects.
var campusFootprints = [...]campusFootprint{
	{234, 38, 125, 52}, {399, 40, 144, 65}, {223, 238, 108, 49}, {433, 226, 138, 63},
	{50, 91, 115, 53}, {39, 228, 113, 73}, {442, 132, 116, 51}, {211, 126, 154, 53},
}

func campusPlanDataURI() string {
	var plan strings.Builder
	fmt.Fprintf(&plan, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="system-ui,sans-serif">
<rect x="12" y="12" width="596" height="326" rx="19" fill="#64826b" fill-opacity=".09" stroke="#829487" stroke-opacity=".46"/>
<path d="M16 187H175Q194 187 194 215H377Q384 215 384 199V14M377 215H604M175 187V332" fill="none" stroke="#929e96" stroke-width="13" stroke-opacity=".25"/>
<path d="M16 187H175Q194 187 194 215H377Q384 215 384 199V14M377 215H604M175 187V332" fill="none" stroke="#829487" stroke-width="1.5" stroke-dasharray="5 7" stroke-opacity=".65"/>
<path d="M30 31H166V70H30ZM43 187H154V210H43ZM239 307H383V326H239Z" fill="#729372" fill-opacity=".16"/>
<path d="M571 58V32m-5 9 5-9 5 9" stroke="#849588" stroke-width="1.8" fill="none"/>
<text x="571" y="74" text-anchor="middle" fill="#849588" font-size="14">N</text>
<g fill="#729372" fill-opacity=".32"><circle cx="44" cy="50" r="8"/><circle cx="64" cy="47" r="6"/><circle cx="88" cy="51" r="9"/><circle cx="116" cy="44" r="7"/><circle cx="139" cy="54" r="8"/><circle cx="186" cy="104" r="7"/><circle cx="411" cy="139" r="9"/><circle cx="412" cy="163" r="6"/><circle cx="368" cy="249" r="9"/><circle cx="390" cy="259" r="7"/><circle cx="377" cy="277" r="8"/><circle cx="581" cy="143" r="8"/><circle cx="579" cy="165" r="7"/></g>`,
		campusPlanW, campusPlanH, campusPlanW, campusPlanH)
	for i, building := range campusBuildings() {
		p := campusFootprints[i]
		fmt.Fprintf(&plan, `<rect x="%d" y="%d" width="%d" height="%d" rx="6" fill="#668085" fill-opacity=".22" stroke="#819396" stroke-width="1.5"/>`, p.x, p.y, p.width, p.height)
		if building.token == campusWorkshop {
			for panel := range 4 {
				fmt.Fprintf(&plan, `<rect x="%d" y="%d" width="22" height="11" rx="1" fill="#4e7f8a" fill-opacity=".65"/>`, p.x+16+28*panel, p.y+7)
			}
		}
		fmt.Fprintf(&plan, `<text x="%d" y="%d" text-anchor="middle" fill="#7c9187" font-size="17" font-weight="650">%s</text>`,
			p.x+p.width/2, p.y+p.height+20, building.name)
	}
	plan.WriteString(`</svg>`)
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(plan.String()))
}

func campusHotspots() []map[string]any {
	spots := make([]map[string]any, 0, len(campusFootprints))
	for i, b := range campusBuildings() {
		p := campusFootprints[i]
		spots = append(spots, map[string]any{
			"x": round3(float64(p.x+p.width/2) / campusPlanW), "y": round3(float64(p.y+p.height*3/5) / campusPlanH),
			"label": b.name, "deviceToken": b.token, "action": "device",
			"measurement": campusStatusKey,
		})
	}
	return spots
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

	plan := buildImageWidget("cp-plan", box{0, 7, 4, 5}, "Alderbank Campus · select a building",
		campusPlanDataURI(), "A campus plan with eight buildings. The pins show building status.", "contain")
	plan.Options["hotspots"] = campusHotspots()
	plan.Options["selectionTarget"] = campusSelectedSlot
	plan.Options["thresholds"] = []map[string]any{
		{"measurement": campusStatusKey, "value": 0, "level": "normal", "label": "Normal"},
		{"measurement": campusStatusKey, "value": 1, "level": SeverityMajor, "label": "Possible water leak"},
		{"measurement": campusStatusKey, "value": 2, "level": SeverityMajor, "label": "Demand above agreed limit"},
		{"measurement": campusStatusKey, "value": 3, "level": SeverityMinor, "label": "Solar inverter tripped"},
	}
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
