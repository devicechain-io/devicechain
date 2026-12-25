// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"fmt"
	"time"
)

// Airpulse follows twelve outdoor stations over the same wall-clock day as Officepulse.
// The afternoon plume reaches the east bank, morning traffic queues at Market Junction,
// and the South Lock station stops transmitting after lunch.
const (
	AirpulseDayLength = OfficepulseDayLength

	AirpulseStationProfile = "ap-station-profile"
	AirpulseStationType    = "ap-air-station"
	AirpulseCity           = "ap-city"
	airpulseCityName       = "Brackenford"
	airpulseCityType       = "ap-city-area"
	airpulseDistrictType   = "ap-district"

	airpulseNorth   = "ap-north"
	airpulseCentral = "ap-central"
	airpulseEast    = "ap-east"
	airpulseSouth   = "ap-south"

	airpulseJunction = "air-market-junction"
	airpulseMeadow   = "air-east-meadow"
	airpulseLock     = "air-south-lock"

	AirpulsePM25Key        = "pm25"
	AirpulsePM10Key        = "pm10"
	AirpulseNO2Key         = "no2"
	AirpulseOzoneKey       = "ozone"
	AirpulseTemperatureKey = "temperature"
	AirpulseHumidityKey    = "humidity"
	AirpulseWindKey        = "wind_speed"
	AirpulseScoreKey       = "air_score"

	AirpulseOzoneRule = "ap-high-ozone"
	AirpulseNO2Rule   = "ap-high-no2"
	AirpulseQuietRule = "ap-station-silent"

	airpulseOzoneAlarm = "High ozone"
	airpulseNO2Alarm   = "High nitrogen dioxide"
	airpulseQuietAlarm = "Station stopped reporting"

	// These are operating thresholds on demo samples, in µg/m³. They are also
	// the denominators of the board's station score.
	airpulsePM25Limit  = 25
	airpulsePM10Limit  = 50
	airpulseNO2Limit   = 100
	airpulseOzoneLimit = 120
	airpulseUnit       = "µg/m³"

	airpulseSilence  = time.Minute
	airpulseQuietAt  = 13.25
	airpulseQuietEnd = 20.5
)

type airStation struct {
	token, name, district string
	x, y                  int
	road, plume, shelter  float64
}

func airStations() []airStation {
	return []airStation{
		{"air-ridge-park", "Ridge Park", airpulseNorth, 92, 70, 0.12, 0.27, 0.1},
		{"air-hill-reservoir", "Hill Reservoir", airpulseNorth, 244, 48, 0.05, 0.39, 0.2},
		{"air-north-gate", "North Gate", airpulseNorth, 353, 124, 0.55, 0.42, 0.4},
		{airpulseJunction, "Market Junction", airpulseCentral, 103, 152, 2.90, 0.16, 1.0},
		{"air-tram-depot", "Tram Depot", airpulseCentral, 251, 211, 0.73, 0.29, 0.6},
		{"air-civic-square", "Civic Square", airpulseCentral, 64, 238, 0.46, 0.32, 0.8},
		{airpulseMeadow, "East Meadow", airpulseEast, 530, 86, 0.09, 1.00, 0.0},
		{"air-reed-point", "Reed Point", airpulseEast, 452, 185, 0.18, 0.66, 0.1},
		{"air-orchard-lane", "Orchard Lane", airpulseEast, 538, 259, 0.26, 0.53, 0.3},
		{"air-canal-bridge", "Canal Bridge", airpulseSouth, 103, 319, 0.81, 0.25, 0.4},
		{airpulseLock, "South Lock", airpulseSouth, 340, 309, 0.22, 0.37, 0.1},
		{"air-waterworks", "Waterworks", airpulseSouth, 201, 382, 0.33, 0.46, 0.3},
	}
}

// airStationReading models a sunny day with a morning inversion and a stronger
// breeze by evening. The score uses the highest fraction of any pollutant limit.
func airStationReading(seed int64, s airStation, h float64, bucket int64) map[string]float64 {
	if s.token == airpulseLock && h >= airpulseQuietAt && h < airpulseQuietEnd {
		return nil
	}
	jitter := func(offset int64, amplitude float64) float64 {
		return officeNoise(seed, s.token, bucket+offset, amplitude)
	}
	morning := bump(h, 8.25, 1.15)
	evening := bump(h, 17.6, 1.55)
	sun := window(6.5, 14.5, 16, 22, h)
	dry := bump(h, 15.8, 3.7)
	traffic := s.road * (0.20 + 0.97*morning + 0.36*evening)
	pm25 := round1(6.8 + 3.1*bump(h, 5.4, 3.9) + 6.5*traffic + 2.1*dry + jitter(0, 0.55))
	pm10 := round1(13 + 2.4*bump(h, 6.5, 3.5) + 12*traffic + 6*dry + jitter(7, 1.1))
	no2 := round1(10 + 4*bump(h, 6, 3.0) + 40*traffic + jitter(11, 1.7))
	ozone := round1(25 + 36*sun + 82*s.plume*bump(h, 16.2, 2.7) - 4*traffic + jitter(19, 1.8))
	temperature := round1(14.8 + 11.8*sun + 1.4*s.shelter - 1.1*bump(h, 4.8, 2.3) + jitter(23, 0.2))
	humidity := round1(81 - 40*sun - 3*s.shelter + jitter(29, 1.25))
	wind := round1(1.2 + 2.5*sun + 1.3*bump(h, 18.2, 2.3) - 0.8*s.shelter + jitter(37, 0.24))

	return map[string]float64{
		AirpulsePM25Key: pm25, AirpulsePM10Key: pm10, AirpulseNO2Key: no2, AirpulseOzoneKey: ozone,
		AirpulseTemperatureKey: temperature, AirpulseHumidityKey: humidity, AirpulseWindKey: wind,
		AirpulseScoreKey: round1(100 * max(pm25/airpulsePM25Limit, pm10/airpulsePM10Limit, no2/airpulseNO2Limit, ozone/airpulseOzoneLimit)),
	}
}

type airpulse struct {
	seed int64
	load Load
	now  func() time.Time
}

// NewAirpulse returns the airpulse reference Sim seeded from the handshake. Prefer NewSim.
func NewAirpulse(seed int64, load Load) Sim {
	return &airpulse{seed: seed, load: load, now: time.Now}
}

func (s *airpulse) Manifest() SimManifest {
	stations := airStations()
	instances := make([]InstanceSpec, 0, len(stations))
	for i, station := range stations {
		instances = append(instances, InstanceSpec{
			Token: station.token, Name: station.name, ExternalId: fmt.Sprintf("AP-%02d", i+1),
			Areas: []string{station.district, AirpulseCity},
		})
	}
	definition, err := buildAirpulseDashboard()
	if err != nil {
		panic(fmt.Sprintf("airpulse: build dashboard definition: %v", err))
	}
	return resize(s.load, SimManifest{
		Name: "airpulse", Seed: s.seed, FixedTopology: true,
		AreaTypes: []AreaTypeSpec{
			{Token: airpulseCityType, Name: "City"},
			{Token: airpulseDistrictType, Name: "District"},
		},
		Areas: []AreaSpec{
			{Token: AirpulseCity, Name: airpulseCityName, AreaTypeToken: airpulseCityType},
			{Token: airpulseNorth, Name: "North Ridge", AreaTypeToken: airpulseDistrictType},
			{Token: airpulseCentral, Name: "Old Town", AreaTypeToken: airpulseDistrictType},
			{Token: airpulseEast, Name: "East Bank", AreaTypeToken: airpulseDistrictType},
			{Token: airpulseSouth, Name: "South Quays", AreaTypeToken: airpulseDistrictType},
		},
		Profiles:    []ProfileSpec{airpulseStationProfile()},
		DeviceTypes: []DeviceTypeSpec{{Token: AirpulseStationType, Name: "Outdoor air station", ProfileToken: AirpulseStationProfile}},
		Populations: []PopulationSpec{{OfType: AirpulseStationType, Count: len(instances), FixedCount: true, Instances: instances}},
		Dashboards: []DashboardSpec{{
			Token: AirpulseDashboardToken, Name: airpulseBoardTitle, Definition: definition,
			Description: "District map, reporting coverage, station rankings and the last simulated day of outdoor air readings.",
		}},
	})
}

func airpulseStationProfile() ProfileSpec {
	return ProfileSpec{
		Token: AirpulseStationProfile, Name: "Outdoor air station", Category: "sensor",
		Metrics: []MetricSpec{
			{Key: AirpulsePM25Key, Name: "PM₂.₅", DataType: "DOUBLE", Unit: airpulseUnit},
			{Key: AirpulsePM10Key, Name: "PM₁₀", DataType: "DOUBLE", Unit: airpulseUnit},
			{Key: AirpulseNO2Key, Name: "Nitrogen dioxide", DataType: "DOUBLE", Unit: airpulseUnit},
			{Key: AirpulseOzoneKey, Name: "Ozone", DataType: "DOUBLE", Unit: airpulseUnit},
			{Key: AirpulseTemperatureKey, Name: "Temperature", DataType: "DOUBLE", Unit: "°C"},
			{Key: AirpulseHumidityKey, Name: "Relative humidity", DataType: "DOUBLE", Unit: "%"},
			{Key: AirpulseWindKey, Name: "Wind speed", DataType: "DOUBLE", Unit: "m/s"},
			{Key: AirpulseScoreKey, Name: "Air score", DataType: "DOUBLE"},
		},
		DetectionRules: []DetectionRuleSpec{
			ThresholdAlarmRule{
				Token: AirpulseOzoneRule, Name: airpulseOzoneAlarm, Metric: AirpulseOzoneKey,
				Op: OpGt, Threshold: airpulseOzoneLimit, Severity: SeverityMajor, AlarmKey: "high-ozone", Enabled: true,
			}.Spec(),
			ThresholdAlarmRule{
				Token: AirpulseNO2Rule, Name: airpulseNO2Alarm, Metric: AirpulseNO2Key,
				Op: OpGt, Threshold: airpulseNO2Limit, Severity: SeverityMajor, AlarmKey: "high-nitrogen-dioxide", Enabled: true,
			}.Spec(),
			AbsenceAlarmRule{
				Token: AirpulseQuietRule, Name: airpulseQuietAlarm, Metric: AirpulseScoreKey,
				Timeout: airpulseSilence, Severity: SeverityMinor, AlarmKey: "station-stopped-reporting", Enabled: true,
			}.Spec(),
		},
	}
}

func (s *airpulse) Bootstrap(ctx context.Context, rt *Runtime) error {
	return Provision(ctx, rt, s.Manifest())
}

func (s *airpulse) Tick(ctx context.Context, rt *Runtime) error {
	at := s.now()
	h, bucket := officeHour(at), officeBucket(at)
	stations := map[string]airStation{}
	for _, station := range airStations() {
		stations[station.token] = station
	}
	return EmitAll(ctx, rt, rt.Load.Workers(len(rt.Devices)), func(_ int, d DeviceInstance) map[string]float64 {
		if station, ok := stations[d.Token]; ok {
			return airStationReading(s.seed, station, h, bucket)
		}
		return nil
	})
}
