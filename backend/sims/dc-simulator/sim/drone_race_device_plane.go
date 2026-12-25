// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"
)

// raceRecord records a fix acknowledged by ingress together with its telemetry.
// Local coordinates and roll are available to a scene; the wire remains Location.
type raceRecord struct {
	Device          string             `json:"device"`
	At              time.Time          `json:"at"`
	Local           racePoint          `json:"localM"`
	Latitude        float64            `json:"latitude"`
	Longitude       float64            `json:"longitude"`
	Elevation       float64            `json:"elevation"`
	Speed           float64            `json:"speed"`
	Heading         float64            `json:"heading"`
	Roll            float64            `json:"rollDegrees"`
	Measurements    map[string]float64 `json:"measurements"`
	LocationUploads int                `json:"locationUploads"`
}

func (s *droneRace) sample(i, tick int) (raceRecord, bool) {
	f := s.drones[i]
	elapsed := time.Duration(tick) * droneRaceInterval
	seconds := elapsed.Seconds()
	// Drone 5 goes silent around lap 2, gate 11. This window is tied to its
	// flight clock, so it covers the pass at any seed.
	dropAt := f.secondsAt(raceTurn + s.course.Gates[10].angle())
	if tick > f.lastTick || (i == 4 && slices.Contains(s.defects, "dropout") && math.Abs(seconds-dropAt) < 0.6) {
		return raceRecord{}, false
	}

	const dt = 0.001
	phase := f.phaseAt(seconds)
	p := f.position(phase)
	signal := -57 + 9*math.Cos(phase) - 0.06*p[2]
	before, after := f.position(f.phaseAt(seconds-dt)), f.position(f.phaseAt(seconds+dt))
	east, north, up := (after[0]-before[0])/(2*dt), (after[1]-before[1])/(2*dt), (after[2]-before[2])/(2*dt)
	accelE, accelN := (after[0]+before[0]-2*p[0])/(dt*dt), (after[1]+before[1]-2*p[1])/(dt*dt)
	lateral := (east*accelN - north*accelE) / math.Hypot(east, north)
	at := s.start.Add(elapsed)
	if slices.Contains(s.defects, "jitter") {
		jitter := rand.New(rand.NewPCG(uint64(s.seed), uint64(tick*droneRaceCount+i)))
		at = at.Add(time.Duration(jitter.IntN(60001)-30000) * time.Microsecond)
		p[0] += 1.4 * (jitter.Float64() - 0.5)
		p[1] += 1.4 * (jitter.Float64() - 0.5)
		p[2] += 1.8 * (jitter.Float64() - 0.5)
	}

	// First-order WGS84 tangent-plane conversion over a course a few hundred
	// metres across. The origin's height and curvature scales are ellipsoidal.
	const a, e2 = 6378137.0, 0.00669437999014
	origin := s.course.Origin
	sin, cos := math.Sincos(origin.Latitude * math.Pi / 180)
	w := math.Sqrt(1 - e2*sin*sin)
	eastScale := (a/w + origin.Elevation) * cos
	northScale := a*(1-e2)/(w*w*w) + origin.Elevation
	uploads := 1
	if i == 3 && tick%97 == 43 && slices.Contains(s.defects, "duplicates") {
		uploads = 2
	}

	return raceRecord{
		At: at, Local: p,
		Latitude:  origin.Latitude + p[1]/northScale*180/math.Pi,
		Longitude: origin.Longitude + p[0]/eastScale*180/math.Pi,
		Elevation: origin.Elevation + p[2],
		Speed:     math.Sqrt(east*east + north*north + up*up),
		Heading:   canonicalHeading(math.Atan2(east, north) * 180 / math.Pi),
		Roll:      math.Atan2(lateral, 9.80665) * 180 / math.Pi,
		Measurements: map[string]float64{
			raceBattery: 100 - 0.36*seconds,
			raceMotor:   31 + 40*(1-math.Exp(-seconds/26)) + 2.5*math.Sin(seconds/4+float64(i)),
			raceSignal:  signal,
		},
		LocationUploads: uploads,
	}, true
}

func (s *droneRace) Tick(ctx context.Context, rt *Runtime) error {
	if s.recording == nil || s.tick > s.lastTick {
		return fmt.Errorf("no active drone race")
	}
	devices := rt.deviceSnapshot()
	if len(devices) != droneRaceCount {
		return fmt.Errorf("race needs %d provisioned drones, got %d", droneRaceCount, len(devices))
	}
	var rows [droneRaceCount]raceRecord
	var offered int64
	for i, device := range devices {
		row, ok := s.sample(i, s.tick)
		if ok {
			row.Device = device.Token
			rows[i] = row
			offered++
		}
	}
	before := rt.Stats.Emitted.Load()
	if err := emitEach(ctx, rt, s.load.Workers(len(devices)), func(i int, d DeviceInstance) (bool, error) {
		row := rows[i]
		if row.LocationUploads == 0 {
			return false, nil
		}
		at := row.At.Format(time.RFC3339Nano)
		fix := wireFix(Fix{Latitude: row.Latitude, Longitude: row.Longitude, Elevation: &row.Elevation,
			Speed: &row.Speed, Heading: &row.Heading})
		for range row.LocationUploads {
			if err := emitLocationAt(ctx, rt, d, at, fix); err != nil {
				return true, err
			}
		}
		return true, emitMeasurementsAt(ctx, rt, d, at, wireMeasurements(row.Measurements))
	}); err != nil {
		return err
	}
	if accepted := rt.Stats.Emitted.Load() - before; accepted != offered {
		return fmt.Errorf("race tick %d: ingress acknowledged %d of %d reporting drones", s.tick, accepted, offered)
	}
	for _, row := range rows {
		if row.LocationUploads > 0 {
			if err := s.recording.Encode(row); err != nil {
				return fmt.Errorf("record race tick %d: %w", s.tick, err)
			}
		}
	}
	s.tick++
	return nil
}
