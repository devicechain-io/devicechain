// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"time"
)

const (
	DroneRaceManifestID = "drone-race"
	droneRaceCount      = 8
	droneRaceLaps       = 3
	droneRaceInterval   = 100 * time.Millisecond
	raceRadius          = 112.0
	raceTurn            = 2 * math.Pi
	raceFaultWidth      = 0.48
	raceSlowWidth       = 0.85
	raceFinishPhase     = droneRaceLaps*raceTurn + 0.05
	raceBattery         = "battery_pct"
	raceMotor           = "motor_temp_c"
	raceSignal          = "signal_dbm"
)

var droneRaceDefects = []string{"missed-gate", "reversed-gate", "jitter", "duplicates", "dropout"}

//go:embed drone_race_course.json
var droneRaceCourseJSON []byte

type racePoint [3]float64

type raceGate struct {
	ID            string    `json:"id"`
	Center        racePoint `json:"centerM"`
	NormalDegrees float64   `json:"normalDegrees"`
	HalfSize      racePoint `json:"halfSizeM"`
}

type raceCourse struct {
	Origin struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Elevation float64 `json:"elevationM"`
	} `json:"origin"`
	Gates      [12]raceGate `json:"gates"`
	SectorEnds [3]string    `json:"sectorEndGates"`
}

type droneRace struct {
	seed      int64
	load      Load
	defects   []string
	course    raceCourse
	drones    [droneRaceCount]raceFlight
	start     time.Time
	recording *json.Encoder
	tick      int
	lastTick  int
}

func newDroneRace(seed int64, load Load) Sim {
	return &droneRace{seed: seed, load: load}
}

func (s *droneRace) Manifest() SimManifest {
	const profile, deviceType = "drone-race-profile", "drone-race-drone"
	return SimManifest{
		Name: DroneRaceManifestID, Seed: s.seed, FixedTopology: true, TickEmitsNonMeasurementEvents: true,
		Profiles: []ProfileSpec{{
			Token: profile, Name: "Race Drone Profile", Category: "vehicle",
			Metrics: []MetricSpec{
				{Key: raceBattery, Name: "Battery", DataType: "DOUBLE", Unit: "%"},
				{Key: raceMotor, Name: "Motor Temperature", DataType: "DOUBLE", Unit: "C"},
				{Key: raceSignal, Name: "Signal", DataType: "DOUBLE", Unit: "dBm"},
			},
		}},
		DeviceTypes: []DeviceTypeSpec{{Token: deviceType, Name: "Race Drone", ProfileToken: profile}},
		Populations: []PopulationSpec{{OfType: deviceType, Count: droneRaceCount,
			TokenPattern: "drone-race-{n:02d}", ExternalIdPattern: "DRONE-{n:02d}"}},
	}
}

func (s *droneRace) ConfigureScenario(o ScenarioOptions) error {
	if o.DayLength != 0 {
		return fmt.Errorf("--day-length does not apply to %s", DroneRaceManifestID)
	}
	defects, err := parseDefects(o.Defects, droneRaceDefects)
	if err != nil {
		return err
	}
	s.defects = defects
	return nil
}

func (s *droneRace) Bootstrap(ctx context.Context, rt *Runtime) error {
	if s.start.IsZero() {
		return fmt.Errorf("%s needs a race start and recording destination", DroneRaceManifestID)
	}
	return Provision(ctx, rt, s.Manifest())
}

// DroneRaceStart parses the required epoch and validates the fixed telemetry cadence.
func DroneRaceStart(epoch string, load Load) (time.Time, error) {
	start, err := time.Parse(time.RFC3339Nano, epoch)
	if err != nil || start.IsZero() {
		return time.Time{}, fmt.Errorf("--race-start needs a nonzero RFC3339 timestamp")
	}
	if load.EmitInterval != 0 && load.EmitInterval != droneRaceInterval {
		return time.Time{}, fmt.Errorf("%s requires a 100ms emit interval", DroneRaceManifestID)
	}
	return start.UTC(), nil
}

func (s *droneRace) prepare(start time.Time) error {
	if start.IsZero() {
		return fmt.Errorf("race start is required")
	}
	if err := json.Unmarshal(droneRaceCourseJSON, &s.course); err != nil {
		return fmt.Errorf("decode race course: %w", err)
	}

	s.start, s.tick, s.lastTick = start.UTC(), 0, 0
	random := rand.New(rand.NewPCG(uint64(s.seed), 0))
	for i := range s.drones {
		f := raceFlight{
			startPhase: -0.07 - 0.027*float64(i),
			rate:       0.289 + 0.037*random.Float64(),
			lane:       0.53*(float64(i)-3.5) + 0.15*(random.Float64()-0.5),
			height:     1.9 * (random.Float64() - 0.5),
		}
		switch {
		case i == 0 && slices.Contains(s.defects, "missed-gate"):
			f.miss = raceTurn + s.course.Gates[3].angle()
			f.delay = 3
		case i == 1 && slices.Contains(s.defects, "reversed-gate"):
			f.reverse = raceTurn + s.course.Gates[7].angle()
			f.delay = 8
		}
		f.lastTick = int(math.Ceil(f.secondsAt(raceFinishPhase) / droneRaceInterval.Seconds()))
		s.drones[i] = f
		s.lastTick = max(s.lastTick, f.lastTick)
	}
	return nil
}

// RunDroneRace provisions and runs a finite heat on the ordinary ingress path.
// The returned truth describes the continuous flight before any reporting faults.
func RunDroneRace(ctx context.Context, driver Sim, rt *Runtime, start time.Time, recording io.Writer) (*DroneRaceTruth, error) {
	s, ok := driver.(*droneRace)
	if !ok || recording == nil {
		return nil, fmt.Errorf("a drone race driver and recording writer are required")
	}
	if err := s.prepare(start); err != nil {
		return nil, err
	}
	s.recording = json.NewEncoder(recording)
	truth, err := s.truth(s.Manifest().Expand(s.seed))
	if err != nil {
		return nil, err
	}
	if err := s.Bootstrap(ctx, rt); err != nil {
		return nil, err
	}

	ticker := time.NewTicker(droneRaceInterval)
	defer ticker.Stop()
	for {
		if err := s.Tick(ctx, rt); err != nil {
			return nil, err
		}
		if s.tick > s.lastTick {
			return truth, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

type raceFlight struct {
	startPhase, rate, lane, height float64
	miss, reverse, delay           float64
	lastTick                       int
}

func (g raceGate) angle() float64 {
	return math.Mod(math.Atan2(g.Center[1], g.Center[0])+raceTurn, raceTurn)
}

// Phase is the nominal course angle. A fault maneuver takes extra time in
// its own window. The quintic ramp has zero first and second derivatives at both joins.
func (f raceFlight) secondsAt(phase float64) float64 {
	seconds := (phase - f.startPhase) / f.rate
	if f.delay != 0 {
		center := max(f.miss, f.reverse)
		u := max(0, min(1, (phase-center+raceSlowWidth)/(2*raceSlowWidth)))
		seconds += f.delay * u * u * u * (10 + u*(-15+6*u))
	}
	return seconds
}

func (f raceFlight) phaseAt(seconds float64) float64 {
	upper := f.startPhase + f.rate*seconds
	center := max(f.miss, f.reverse)
	if f.delay == 0 || upper <= center-raceSlowWidth {
		return upper
	}
	lower := upper - f.rate*f.delay
	if lower >= center+raceSlowWidth {
		return lower
	}
	for range 42 {
		mid := (lower + upper) / 2
		if f.secondsAt(mid) < seconds {
			lower = mid
		} else {
			upper = mid
		}
	}
	return (lower + upper) / 2
}

func (f raceFlight) position(phase float64) racePoint {
	radius, angle, height := raceRadius+f.lane, phase, f.height
	if f.miss != 0 {
		v := (phase - f.miss) / raceFaultWidth
		if math.Abs(v) < 1 {
			bump := 1 - v*v
			height += 7 * bump * bump * bump
		}
	}
	if f.reverse != 0 {
		v := (phase - f.reverse) / raceFaultWidth
		if math.Abs(v) < 1 {
			bump := 1 - v*v
			bump = bump * bump * bump
			// Two outward bypasses leave just the middle, backward pass in the opening.
			angle -= 2 * raceFaultWidth * v * bump
			radius += 100 * v * v * bump
		}
	}
	return racePoint{radius * math.Cos(angle), radius * math.Sin(angle),
		31 + 11*math.Sin(2*angle) + 5*math.Sin(3*angle+0.45) + height}
}
