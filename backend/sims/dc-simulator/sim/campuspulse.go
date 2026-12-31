// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"fmt"
	"math"
	"time"
)

// Campuspulse uses the same wall-clock day as Officepulse (one sim hour per minute).
// Every other day the three incidents occur, leaving a normal day for comparison.
const (
	campusArea         = "cp-campus"
	campusAreaType     = "cp-campus-area"
	campusMeterType    = "cp-building-meter"
	campusSummary      = "cp-electricity-summary"
	campusSolar        = "cp-solar-roof"
	campusBattery      = "cp-battery"
	campusPool         = "cp-pool"
	campusLibrary      = "cp-library"
	campusWorkshop     = "cp-workshop"
	campusWaterMain    = "cp-water-main"
	campusLoadKey      = "electric_demand"
	campusLimitKey     = "demand_limit"
	campusHeatKey      = "heat_demand"
	campusWaterKey     = "water_flow"
	campusWaterUsedKey = "water_used"
	campusEnergyKey    = "electricity_used"
	campusSolarShare   = "solar_share"
	campusSolarOutput  = "solar_output"
	campusSolarTarget  = "solar_expected"
	campusChargeKey    = "battery_charge"
	campusLeakKey      = "after_hours_flow"
	campusExcessKey    = "above_limit"
	campusFaultKey     = "solar_output_lost"
	campusStatusKey    = "building_status"
	campusLeakLimit    = 450
	CampusLeakRule     = "cp-night-water"
	CampusPeakRule     = "cp-morning-demand"
	CampusInverterRule = "cp-inverter-trip"

	// A constant distribution loss upstream of the building meters, in L per campus hour.
	campusMainLossLPH = 24
)

type campusBuilding struct {
	token, name                        string
	base, occupied, limit, heat, water float64
	start, finish                      float64
}

func campusBuildings() []campusBuilding {
	return []campusBuilding{
		{campusLibrary, "Library", 20, 55, 95, 43, 125, 7, 21},
		{"cp-labs", "Science labs", 37, 52, 120, 56, 205, 6, 20},
		{"cp-dining", "Dining hall", 15, 52, 88, 32, 315, 6, 19},
		{campusWorkshop, "Workshop", 12, 40, 69, 29, 90, 8, 17},
		{"cp-arts", "Arts centre", 9, 25, 45, 36, 95, 9, 20},
		{"cp-residence", "Residence", 21, 23, 62, 51, 295, 6, 23},
		{campusPool, "Pool", 28, 23, 69, 77, 240, 5.5, 21},
		{"cp-teaching", "Teaching hall", 13, 44, 75, 40, 160, 7.5, 18},
	}
}

func (b campusBuilding) demand(seed int64, h float64, bucket int64) float64 {
	occupied := window(b.start, b.start+1.25, b.finish-1.25, b.finish, h)
	kw := b.base + b.occupied*occupied*(0.91+0.09*bump(h, 14, 3.1))
	switch b.token {
	case "cp-dining":
		kw += 18*bump(h, 12.3, 0.85) + 11*bump(h, 17.8, 0.8)
	case "cp-residence":
		kw += 13 * bump(h, 20.3, 1.4)
	case campusLibrary:
		if bucket/1000%2 == 0 {
			// An early air-handler restart overlaps opening demand.
			kw += 71 * window(7.6, 8.1, 9.2, 10.0, h)
		}
	}
	return round1(kw * (1 + officeNoise(seed, b.token, bucket/1000, 0.05) +
		officeNoise(seed, b.token, bucket, 0.018)))
}

// campusSolarPower models a clear-sky roof. In the incident the inverter trips and
// resets around midday, while expected power still follows the clear-sky curve.
func campusSolarPower(h float64, incidentDay bool) (output, expected float64, tripped bool) {
	daylight := math.Max(0, math.Sin(math.Pi*(h-6.2)/13.1))
	expected = round1(165 * math.Pow(daylight, 1.35))
	tripped = incidentDay && h >= 12.15 && h < 14.25
	if tripped {
		return 0, expected, true
	}
	return round1(expected * 0.96), expected, false
}

func (b campusBuilding) readings(seed int64, h float64, bucket int64, inverterLoss float64) map[string]float64 {
	kw := b.demand(seed, h, bucket)
	water := 9 + b.water*(0.65*bump(h, 8.4, 1.05)+bump(h, 12.55, 1.3)+0.8*bump(h, 18.3, 1.5))
	if b.token == campusPool && bucket/1000%2 == 0 {
		water += 820 * window(1.75, 2.0, 4.9, 5.35, h)
	}
	water = math.Round(water)
	var nightWater, lost, status float64
	if h < 5.5 || h >= 23 {
		nightWater = water
	}
	excess := math.Max(0, round1(kw-b.limit))
	switch {
	case b.token == campusWorkshop && inverterLoss > 0:
		lost, status = inverterLoss, 3
	case excess > 0:
		status = 2
	case nightWater > campusLeakLimit:
		status = 1
	}
	heat := b.heat * (0.27 + 0.59*bump(h, 6.8, 2.1) + 0.23*bump(h, 18.3, 3))
	return map[string]float64{
		campusLoadKey: kw, campusLimitKey: b.limit, campusHeatKey: round1(heat), campusWaterKey: water,
		campusLeakKey: nightWater, campusExcessKey: excess, campusFaultKey: lost, campusStatusKey: status,
	}
}

// campusReadings is the complete tick, including the summary meter derived from the
// same rounded building readings that Fleet total sums. dt is in simulated hours.
func campusReadings(seed int64, at time.Time, dt float64) map[string]map[string]float64 {
	h, bucket := officeHour(at), officeBucket(at)
	incidentDay := officeDay(at)%2 == 0
	output, expected, tripped := campusSolarPower(h, incidentDay)
	var inverterLoss float64
	if tripped {
		inverterLoss = expected - output
	}
	readings := make(map[string]map[string]float64)
	var demand, buildingLitres float64
	for _, b := range campusBuildings() {
		values := b.readings(seed, h, bucket, inverterLoss)
		readings[b.token] = values
		demand += values[campusLoadKey]
		// A campus hour lasts one minute. Give the diagram amounts to sum so
		// it never integrates campus rates over wall-clock hours.
		values[campusWaterUsedKey] = values[campusWaterKey] * dt
		buildingLitres += values[campusWaterUsedKey]
	}
	readings[campusWaterMain] = map[string]float64{campusWaterUsedKey: buildingLitres + campusMainLossLPH*dt}
	readings[campusSummary] = map[string]float64{
		campusEnergyKey:  math.Round(demand*dt*100) / 100,
		campusSolarShare: round1(100 * output / demand),
	}
	readings[campusSolar] = map[string]float64{campusSolarOutput: output, campusSolarTarget: expected}
	// Storage supports the morning start and the evening peak. On the trip day its
	// midday recharge pauses until the roof is back online.
	charge := 48 - 23*smoothstep(7.3, 10, h) + 35*smoothstep(10, 12.15, h) - 43*smoothstep(17.75, 21.5, h) + 14*smoothstep(21.5, 24, h)
	if incidentDay {
		charge += 17 * smoothstep(14.25, 17.5, h)
	} else {
		charge += 17 * smoothstep(12.15, 15.4, h)
	}
	readings[campusBattery] = map[string]float64{campusChargeKey: round1(charge)}
	return readings
}

type campuspulse struct {
	seed int64
	load Load
	now  func() time.Time
}

func NewCampuspulse(seed int64, load Load) Sim {
	return &campuspulse{seed: seed, load: load, now: time.Now}
}

func (s *campuspulse) Manifest() SimManifest {
	manifest := SimManifest{
		Name: "campuspulse", Seed: s.seed, FixedTopology: true,
		AreaTypes: []AreaTypeSpec{{Token: campusAreaType, Name: "Campus"}},
		Areas:     []AreaSpec{{Token: campusArea, Name: "Alderbank Campus", AreaTypeToken: campusAreaType}},
	}
	metric := func(key, name, unit string) MetricSpec {
		return MetricSpec{Key: key, Name: name, Unit: unit, DataType: "DOUBLE"}
	}
	add := func(token, name string, instances []InstanceSpec, metrics []MetricSpec, rules ...DetectionRuleSpec) {
		profile := token + "-profile"
		manifest.Profiles = append(manifest.Profiles, ProfileSpec{
			Token: profile, Name: name, Category: "energy", Metrics: metrics, DetectionRules: rules,
		})
		manifest.DeviceTypes = append(manifest.DeviceTypes, DeviceTypeSpec{Token: token, Name: name, ProfileToken: profile})
		manifest.Populations = append(manifest.Populations, PopulationSpec{
			OfType: token, Count: len(instances), FixedCount: true, Instances: instances,
		})
	}
	buildings := campusBuildings()
	meters := make([]InstanceSpec, 0, len(buildings))
	for i, b := range buildings {
		meters = append(meters, InstanceSpec{
			Token: b.token, Name: b.name, ExternalId: fmt.Sprintf("CP-B%02d", i+1), Areas: []string{campusArea},
		})
	}
	add(campusMeterType, "Building meters", meters, []MetricSpec{
		metric(campusLoadKey, "Demand", "kW"), metric(campusLimitKey, "Agreed limit", "kW"),
		metric(campusHeatKey, "Heat", "kW"), metric(campusWaterKey, "Water flow", "L/h"),
		metric(campusWaterUsedKey, "Water used", "L"),
		metric(campusLeakKey, "After-hours water flow", "L/h"), metric(campusExcessKey, "Demand above limit", "kW"),
		metric(campusFaultKey, "Solar output lost", "kW"), metric(campusStatusKey, "Building status", ""),
	},
		ThresholdAlarmRule{Token: CampusLeakRule, Name: "Possible water leak", Metric: campusLeakKey,
			Op: OpGt, Threshold: campusLeakLimit, Severity: SeverityMajor, AlarmKey: "water-leak", Enabled: true}.Spec(),
		ThresholdAlarmRule{Token: CampusPeakRule, Name: "Extra demand above agreed limit", Metric: campusExcessKey,
			Op: OpGt, Threshold: 0, Severity: SeverityMajor, AlarmKey: "demand-limit", Enabled: true}.Spec(),
		ThresholdAlarmRule{Token: CampusInverterRule, Name: "Solar inverter tripped", Metric: campusFaultKey,
			Op: OpGt, Threshold: 0, Severity: SeverityMinor, AlarmKey: "inverter-trip", Enabled: true}.Spec(),
	)
	add(campusSummary, "Campus electricity", []InstanceSpec{{Token: campusSummary, Name: "Campus electricity", ExternalId: "CP-E01"}},
		[]MetricSpec{metric(campusEnergyKey, "Electricity used", "kWh"), metric(campusSolarShare, "Solar share", "%")})
	add(campusSolar, "Workshop solar roof", []InstanceSpec{{Token: campusSolar, Name: "Workshop solar roof", ExternalId: "CP-S01"}},
		[]MetricSpec{metric(campusSolarOutput, "Generated", "kW"), metric(campusSolarTarget, "Expected in clear sun", "kW")})
	add(campusBattery, "Campus battery", []InstanceSpec{{Token: campusBattery, Name: "Campus battery", ExternalId: "CP-S02"}},
		[]MetricSpec{metric(campusChargeKey, "Charge", "%")})
	add(campusWaterMain, "Main water meter", []InstanceSpec{{Token: campusWaterMain, Name: "Main water meter", ExternalId: "CP-W01"}},
		[]MetricSpec{metric(campusWaterUsedKey, "Water used", "L")})

	definition, err := buildCampuspulseDashboard()
	if err != nil {
		panic(fmt.Sprintf("campuspulse: build dashboard definition: %v", err))
	}
	water, err := buildCampusWaterBoard()
	if err != nil {
		panic(fmt.Sprintf("campuspulse: build water board: %v", err))
	}
	night, err := buildCampusNightDesk()
	if err != nil {
		panic(fmt.Sprintf("campuspulse: build night desk: %v", err))
	}
	manifest.Dashboards = []DashboardSpec{{
		Token: CampusDashboardToken, Name: "Alderbank Campus energy",
		Description: "Campus electricity, heat and water, with a site plan and alarms for building operators.",
		Definition:  definition,
	}, {
		Token: CampusWaterBoardToken, Name: "Alderbank Campus water",
		Description: "See where the campus uses its water, and open a building to compare it with the day before.",
		Definition:  water,
	}, {
		Token: CampusNightDeskToken, Name: "Night desk",
		Description: "A wall screen that goes round the campus by itself and turns to a building when an alarm is raised.",
		Definition:  night,
	}}
	return resize(s.load, manifest)
}

func (s *campuspulse) Bootstrap(ctx context.Context, rt *Runtime) error {
	return Provision(ctx, rt, s.Manifest())
}

func (s *campuspulse) Tick(ctx context.Context, rt *Runtime) error {
	readings := campusReadings(s.seed, s.now(), officeIntervalHours(rt.Load.Interval()))
	return EmitAll(ctx, rt, rt.Load.Workers(len(rt.Devices)),
		func(_ int, d DeviceInstance) map[string]float64 { return readings[d.Token] })
}
