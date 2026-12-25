// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var raceEpoch = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func testDroneRace(t *testing.T, seed int64, defects ...string) *droneRace {
	t.Helper()
	driver, err := NewSim(DroneRaceManifestID, seed, Load{})
	require.NoError(t, err)
	require.NoError(t, ConfigureScenario(driver, ScenarioOptions{Defects: defects}))
	s := driver.(*droneRace)
	require.NoError(t, s.prepare(raceEpoch))
	return s
}

func TestDroneRaceManifestAndOptions(t *testing.T) {
	s := testDroneRace(t, 1)
	m := s.Manifest()
	require.NoError(t, m.Validate())
	require.Len(t, m.Expand(s.seed), 8)
	require.Empty(t, m.Areas)
	require.Empty(t, m.GeoFences)
	require.Zero(t, m.EnabledDetectionRuleCount())
	_, err := NewSim(DroneRaceManifestID, 1, Load{DeviceCount: 9})
	require.Error(t, err)
	_, err = DroneRaceStart(raceEpoch.Format(time.RFC3339), Load{EmitInterval: time.Second})
	require.Error(t, err)
	at, err := DroneRaceStart(raceEpoch.Format(time.RFC3339), Load{})
	require.NoError(t, err)
	require.Equal(t, raceEpoch, at)
	require.Error(t, s.ConfigureScenario(ScenarioOptions{Defects: []string{"jiter"}}))
	require.Error(t, s.ConfigureScenario(ScenarioOptions{DayLength: time.Hour}))

	heights := map[float64]bool{}
	for _, gate := range s.course.Gates {
		require.NotEmpty(t, gate.ID)
		require.Positive(t, gate.HalfSize[0])
		require.Positive(t, gate.HalfSize[1])
		require.Positive(t, gate.HalfSize[2])
		heights[gate.Center[2]] = true
	}
	require.Len(t, heights, 12)
}

func TestDroneRaceCrossingThroughOpeningBetweenSamples(t *testing.T) {
	// At 10 Hz neither fix is inside the gate. The centre is crossed at 50 ms.
	flight := raceFlight{startPhase: -0.015, rate: 0.3}
	gate := raceGate{Center: flight.position(0), NormalDegrees: 90, HalfSize: racePoint{0.7, 4.5, 3}}
	before := flight.position(flight.phaseAt(0))
	after := flight.position(flight.phaseAt(droneRaceInterval.Seconds()))
	require.Less(t, before[1]-gate.Center[1], -gate.HalfSize[0])
	require.Greater(t, after[1]-gate.Center[1], gate.HalfSize[0])
	crossing := raceEpoch.Add(50 * time.Millisecond)
	require.Equal(t, []racePass{{At: crossing, Direction: "forward"}}, gate.traversals(flight, 0, raceEpoch))

	backwards := gate
	backwards.NormalDegrees += 180
	require.Equal(t, []racePass{{At: crossing, Direction: "reverse"}}, backwards.traversals(flight, 0, raceEpoch))

	offSide := gate
	offSide.Center[0] += 6
	require.Empty(t, offSide.traversals(flight, 0, raceEpoch))
	overhead := gate
	overhead.Center[2] -= 4
	require.Empty(t, overhead.traversals(flight, 0, raceEpoch))
	centreOnly := gate
	centreOnly.HalfSize[2] = 0.02
	require.Empty(t, centreOnly.traversals(flight, 0, raceEpoch))
}

func TestDroneRaceFilesRepeatWithSameSeed(t *testing.T) {
	files := func(seed int64) ([]byte, []byte) {
		s := testDroneRace(t, seed, "missed-gate", "reversed-gate", "jitter", "duplicates", "dropout")
		devices := s.Manifest().Expand(seed)
		truth, err := s.truth(devices)
		require.NoError(t, err)
		reference, err := json.MarshalIndent(truth, "", "  ")
		require.NoError(t, err)

		var telemetry bytes.Buffer
		encoder := json.NewEncoder(&telemetry)
		for tick := 0; tick <= s.lastTick; tick++ {
			for i, device := range devices {
				row, ok := s.sample(i, tick)
				if ok {
					row.Device = device.Token
					require.NoError(t, encoder.Encode(row))
				}
			}
		}
		return telemetry.Bytes(), reference
	}
	telemetry, truth := files(42)
	againTelemetry, againTruth := files(42)
	require.True(t, bytes.Equal(telemetry, againTelemetry), "telemetry changed with the same seed")
	require.True(t, bytes.Equal(truth, againTruth), "truth changed with the same seed")
	otherTelemetry, otherTruth := files(43)
	require.False(t, bytes.Equal(telemetry, otherTelemetry), "telemetry ignored the seed")
	require.False(t, bytes.Equal(truth, otherTruth), "truth ignored the seed")
}

func TestDroneRaceTruthHasContinuousTimingAndThreeLaps(t *testing.T) {
	for _, seed := range []int64{1, 42, -11} {
		s := testDroneRace(t, seed)
		first, err := s.truth(s.Manifest().Expand(seed))
		require.NoError(t, err)
		second, err := testDroneRace(t, seed).truth(s.Manifest().Expand(seed))
		require.NoError(t, err)
		require.Equal(t, first, second)
		require.Len(t, first.Drones, 8)

		for i, drone := range first.Drones {
			require.Len(t, drone.Laps, 3)
			prev := drone.Start.At
			period := time.Duration(math.Round(2 * math.Pi / s.drones[i].rate * 1e9))
			for n, lap := range drone.Laps {
				require.Equal(t, n+1, lap.Number)
				require.True(t, lap.Valid)
				require.Len(t, lap.Gates, 12)
				require.Len(t, lap.Sectors, 3)
				require.InDelta(t, period.Nanoseconds(), lap.DurationNS, 1)
				require.Equal(t, lap.DurationNS, lap.Sectors[0].DurationNS+lap.Sectors[1].DurationNS+lap.Sectors[2].DurationNS)
				for j, gate := range lap.Gates {
					require.Len(t, gate.Passes, 1, "%s lap %d %s", drone.Device, lap.Number, gate.Gate)
					pass := gate.Passes[0]
					require.Equal(t, "forward", pass.Direction)
					require.True(t, pass.At.After(prev))
					// The nominal course is circular and the gate normals tangent.
					// Each unperturbed split therefore lands one twelfth of a period later.
					require.InDelta(t, float64(period)/12, float64(pass.At.Sub(prev)), 2, "gate %d", j)
					prev = pass.At
				}
				require.NotZero(t, prev.Sub(raceEpoch)%time.Duration(100*time.Millisecond))
			}
		}
	}
}

func TestDroneRacePlantedFlights(t *testing.T) {
	for _, tc := range []struct {
		fault               string
		drone, gate, sector int
		direction           string
	}{
		{"missed-gate", 0, 2, 0, ""},
		{"reversed-gate", 1, 6, 1, "reverse"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			clean := testDroneRace(t, 81)
			s := testDroneRace(t, 81, tc.fault)
			truth, err := s.truth(s.Manifest().Expand(s.seed))
			require.NoError(t, err)
			for i, drone := range truth.Drones {
				if i != tc.drone {
					require.Equal(t, clean.drones[i], s.drones[i])
				}
				lapStart := drone.Start.At
				for j, lap := range drone.Laps {
					sectorStart := lapStart
					for k, gateIndex := range []int{3, 7, 11} {
						gate := lap.Gates[gateIndex]
						sector := lap.Sectors[k]
						require.Equal(t, gate.Gate, sector.EndGate)
						require.Len(t, gate.Passes, 1)
						end := gate.Passes[0].At
						require.Equal(t, end.Sub(sectorStart).Nanoseconds(), sector.DurationNS)
						sectorStart = end
					}
					require.Equal(t, sectorStart.Sub(lapStart).Nanoseconds(), lap.DurationNS)
					lapStart = sectorStart
					affected := i == tc.drone && j == 1
					require.Equal(t, !affected, lap.Valid)
					for k, sector := range lap.Sectors {
						require.Equal(t, !affected || k != tc.sector, sector.Valid)
					}
					for k, gate := range lap.Gates {
						if !affected || k != tc.gate {
							require.Len(t, gate.Passes, 1)
							require.Equal(t, "forward", gate.Passes[0].Direction)
						} else if tc.direction == "" {
							require.Empty(t, gate.Passes)
						} else {
							require.Len(t, gate.Passes, 1)
							require.Equal(t, tc.direction, gate.Passes[0].Direction)
							f := s.drones[i]
							want := raceEpoch.Add(time.Duration(math.Round(((f.reverse-f.startPhase)/f.rate + 4) * 1e9)))
							require.WithinDuration(t, want, gate.Passes[0].At, time.Nanosecond)
						}
					}
				}
			}
		})
	}
}

func TestDroneRaceSamplesStayWithinFlightEnvelope(t *testing.T) {
	for _, seed := range []int64{1, 42, 81} {
		s := testDroneRace(t, seed, "missed-gate", "reversed-gate")
		var peak, climb, dive, bank float64
		for i, drone := range s.drones {
			var prev, before raceRecord
			for tick := 0; tick <= drone.lastTick; tick++ {
				row, ok := s.sample(i, tick)
				require.True(t, ok)
				require.Equal(t, raceEpoch.Add(time.Duration(tick)*100*time.Millisecond), row.At)
				require.InDelta(t, s.course.Origin.Elevation, row.Elevation-row.Local[2], 1e-9)
				require.Greater(t, row.Speed, 5.0)
				require.LessOrEqual(t, row.Speed, 40.0)
				require.GreaterOrEqual(t, row.Heading, 0.0)
				require.Less(t, row.Heading, 360.0)
				peak = max(peak, row.Speed)
				bank = max(bank, math.Abs(row.Roll))
				if tick > 0 {
					climb = max(climb, (row.Local[2]-prev.Local[2])*10)
					dive = min(dive, (row.Local[2]-prev.Local[2])*10)
				}
				if tick >= 2 {
					var a2 float64
					for axis := range row.Local {
						a := (row.Local[axis] - 2*prev.Local[axis] + before.Local[axis]) * 100
						a2 += a * a
					}
					require.Less(t, math.Sqrt(a2), 30.0, "drone %d tick %d", i, tick)
				}
				before, prev = prev, row
			}
			_, ok := s.sample(i, drone.lastTick+1)
			require.False(t, ok)
		}
		require.Greater(t, peak, 36.0)
		require.Greater(t, climb, 6.0)
		require.Less(t, dive, -6.0)
		require.Greater(t, bank, 30.0)
		require.Less(t, bank, 65.0)
	}
}

func TestDroneRaceReportingFaultsDoNotMoveTruth(t *testing.T) {
	const seed = 42
	clean := testDroneRace(t, seed)
	want, err := clean.truth(clean.Manifest().Expand(seed))
	require.NoError(t, err)
	for _, fault := range []string{"jitter", "duplicates", "dropout"} {
		t.Run(fault, func(t *testing.T) {
			s := testDroneRace(t, seed, fault)
			same := testDroneRace(t, seed, fault)
			got, err := s.truth(s.Manifest().Expand(seed))
			require.NoError(t, err)
			require.Equal(t, want.Drones, got.Drones)
			changes := 0
			for i, flight := range s.drones {
				for tick := 0; tick <= flight.lastTick; tick++ {
					row, ok := s.sample(i, tick)
					repeated, repeatedOK := same.sample(i, tick)
					require.Equal(t, ok, repeatedOK)
					require.Equal(t, row, repeated)
					baseline, _ := clean.sample(i, tick)
					dropCentre := want.Drones[4].Laps[1].Gates[9].Passes[0].At
					require.Equal(t, !(fault == "dropout" && i == 4 &&
						baseline.At.Sub(dropCentre).Abs() < 600*time.Millisecond), ok)
					if !ok {
						changes++
						continue
					}
					switch fault {
					case "jitter":
						require.NotEqual(t, row.Local, baseline.Local)
						require.WithinDuration(t, baseline.At, row.At, 30*time.Millisecond)
						require.InDelta(t, baseline.Local[0], row.Local[0], 0.7)
						require.InDelta(t, baseline.Local[1], row.Local[1], 0.7)
						require.InDelta(t, baseline.Local[2], row.Local[2], 0.9)
						require.Equal(t, baseline.Speed, row.Speed)
						require.Equal(t, baseline.Heading, row.Heading)
						require.Equal(t, baseline.Roll, row.Roll)
						require.Equal(t, baseline.Measurements, row.Measurements)
						require.Equal(t, baseline.LocationUploads, row.LocationUploads)
						if !row.At.Equal(baseline.At) {
							changes++
						}
					case "duplicates":
						duplicate := i == 3 && tick%97 == 43
						require.Equal(t, duplicate, row.LocationUploads == 2)
						if duplicate {
							row.LocationUploads = 1
							changes++
						}
						require.Equal(t, baseline, row)
					case "dropout":
						require.Equal(t, baseline, row)
					}
				}
			}
			require.Positive(t, changes)
		})
	}

	other := testDroneRace(t, seed+1, "jitter")
	a, _ := clean.sample(0, 10)
	b, _ := other.sample(0, 10)
	require.NotEqual(t, a.Speed, b.Speed)
}

func TestDroneRaceTickUsesAuthenticatedDeviceIngressAndRecordsAltitude(t *testing.T) {
	s := testDroneRace(t, 42, "duplicates")
	ing := newCaptureIngress(t, 8)
	ing.rt.Devices = s.Manifest().Expand(s.seed)
	var trace bytes.Buffer
	s.recording = json.NewEncoder(&trace)
	s.tick = 43
	require.NoError(t, s.Tick(t.Context(), ing.rt))
	require.Equal(t, 44, s.tick)
	require.Len(t, ing.bodies, 17)
	close(ing.bodies)
	var duplicate []byte
	type envelope struct {
		Device       string
		CredentialId string
		OccurredTime string
		EventType    string
	}
	for body := range ing.bodies {
		var e envelope
		require.NoError(t, json.Unmarshal(body, &e))
		require.Equal(t, raceEpoch.Add(4300*time.Millisecond).Format(time.RFC3339Nano), e.OccurredTime)
		require.Contains(t, string(rawEntry(t, body)["occurredTime"]), e.OccurredTime)
		var index int
		for i, d := range ing.rt.Devices {
			if d.Token == e.Device {
				index = i
				require.Equal(t, d.CredentialId, e.CredentialId)
			}
		}
		row, _ := s.sample(index, 43)
		entry := rawEntry(t, body)
		switch e.EventType {
		case "Location":
			for key, value := range map[string]float64{"latitude": row.Latitude, "longitude": row.Longitude,
				"elevation": row.Elevation, "speed": row.Speed, "heading": row.Heading} {
				require.Equal(t, "\""+formatFixValue(value)+"\"", string(entry[key]))
			}
			if index == 3 {
				if duplicate == nil {
					duplicate = body
				} else {
					require.Equal(t, duplicate, body)
				}
			}
		case "Measurement":
			var measurements map[string]string
			require.NoError(t, json.Unmarshal(entry["measurements"], &measurements))
			require.Equal(t, wireMeasurements(row.Measurements), measurements)
			require.Contains(t, measurements, "battery_pct")
			require.Contains(t, measurements, "motor_temp_c")
			require.Contains(t, measurements, "signal_dbm")
		default:
			t.Fatalf("unexpected event: %s", e.EventType)
		}
	}
	decoder := json.NewDecoder(&trace)
	for i, d := range ing.rt.Devices {
		var row raceRecord
		require.NoError(t, decoder.Decode(&row))
		require.Equal(t, d.Token, row.Device)
		require.Greater(t, row.Elevation, 800.0)
		if i == 3 {
			require.Equal(t, 2, row.LocationUploads)
		}
	}

	refused := fakeIngress(t, 8, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	var noTrace bytes.Buffer
	s.recording = json.NewEncoder(&noTrace)
	require.ErrorContains(t, s.Tick(t.Context(), refused), "ingress acknowledged 0 of 8")
	require.Empty(t, noTrace.String())
}
