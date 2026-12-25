// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// DroneRaceTruth is the timing reference, indexed by device, lap and gate.
type DroneRaceTruth struct {
	Version int              `json:"version"`
	Seed    int64            `json:"seed"`
	Epoch   time.Time        `json:"epoch"`
	Defects []string         `json:"defects"`
	Drones  []raceDroneTruth `json:"drones"`
}

type raceDroneTruth struct {
	Device string    `json:"device"`
	Start  racePass  `json:"start"`
	Laps   []raceLap `json:"laps"`
}

type raceLap struct {
	Number     int             `json:"number"`
	Valid      bool            `json:"valid"`
	DurationNS int64           `json:"durationNs"`
	Gates      []raceGateTruth `json:"gates"`
	Sectors    []raceSector    `json:"sectors"`
}

type raceSector struct {
	EndGate    string `json:"endGate"`
	DurationNS int64  `json:"durationNs"`
	Valid      bool   `json:"valid"`
}

type raceGateTruth struct {
	Gate   string     `json:"gate"`
	Passes []racePass `json:"passes"`
}

type racePass struct {
	At        time.Time `json:"at"`
	Direction string    `json:"direction"`
}

func (s *droneRace) truth(devices []DeviceInstance) (*DroneRaceTruth, error) {
	truth := &DroneRaceTruth{Version: 1, Seed: s.seed, Epoch: s.start, Defects: append([]string{}, s.defects...)}
	for i, f := range s.drones {
		start := s.course.Gates[0].traversals(f, 0, s.start)
		if len(start) != 1 || start[0].Direction != "forward" {
			return nil, fmt.Errorf("%s has no unique forward start", devices[i].Token)
		}
		drone := raceDroneTruth{Device: devices[i].Token, Start: start[0]}
		lastLap := start[0].At
		for lap := 1; lap <= droneRaceLaps; lap++ {
			result := raceLap{Number: lap, Valid: true}
			lastSector, sectorValid := lastLap, true
			for n := 1; n <= len(s.course.Gates); n++ {
				gate := s.course.Gates[n%len(s.course.Gates)]
				phase := gate.angle() + float64(lap-1)*raceTurn
				if n == len(s.course.Gates) {
					phase += raceTurn
				}
				passes := gate.traversals(f, phase, s.start)
				clean := len(passes) == 1 && passes[0].Direction == "forward"
				result.Valid = result.Valid && clean
				sectorValid = sectorValid && clean
				result.Gates = append(result.Gates, raceGateTruth{Gate: gate.ID, Passes: passes})

				if len(result.Sectors) < len(s.course.SectorEnds) && gate.ID == s.course.SectorEnds[len(result.Sectors)] {
					if !clean {
						return nil, fmt.Errorf("%s has no unique forward split at %s on lap %d", drone.Device, gate.ID, lap)
					}
					at := passes[0].At
					result.Sectors = append(result.Sectors, raceSector{gate.ID, at.Sub(lastSector).Nanoseconds(), sectorValid})
					lastSector, sectorValid = at, true
				}
			}
			if len(result.Sectors) != len(s.course.SectorEnds) || result.Sectors[len(result.Sectors)-1].EndGate != s.course.Gates[0].ID {
				return nil, fmt.Errorf("race sectors must end at the finish gate")
			}
			result.DurationNS = lastSector.Sub(lastLap).Nanoseconds()
			lastLap = lastSector
			drone.Laps = append(drone.Laps, result)
		}
		truth.Drones = append(truth.Drones, drone)
	}
	return truth, nil
}

// Traversal truth uses the continuous, unperturbed course parameter. Bracket
// face and centre-plane roots inside this gate's window, then time the centre
// root only when the trajectory remains in the opening between opposite faces.
func (g raceGate) traversals(f raceFlight, phase float64, epoch time.Time) []racePass {
	sin, cos := math.Sincos(g.NormalDegrees * math.Pi / 180)
	coordinates := func(p float64) (depth, side, up float64) {
		pos := f.position(p)
		x, y := pos[0]-g.Center[0], pos[1]-g.Center[1]
		return x*cos + y*sin, -x*sin + y*cos, pos[2] - g.Center[2]
	}
	const steps = 512
	const window = math.Pi / 12
	passes := []racePass{}
	forward := [3]float64{-g.HalfSize[0], 0, g.HalfSize[0]}
	reverse := [3]float64{g.HalfSize[0], 0, -g.HalfSize[0]}
	for _, direction := range []string{"forward", "reverse"} {
		planes, sign := forward, 1.0
		if direction == "reverse" {
			planes, sign = reverse, -1
		}
		stage := 0
		var centre float64
		lo := phase - window
		depth0, _, _ := coordinates(lo)
		for i := 1; i <= steps; i++ {
			hi := phase - window + 2*window*float64(i)/steps
			depth1, side, up := coordinates(hi)
			if stage > 0 && (math.Abs(side) > g.HalfSize[1] || math.Abs(up) > g.HalfSize[2] ||
				sign*(depth1-planes[0]) < 0) {
				stage = 0
			}
			plane := planes[stage]
			if sign*(depth0-plane) < 0 && sign*(depth1-plane) >= 0 {
				a, b := lo, hi
				for range 40 {
					mid := (a + b) / 2
					d, _, _ := coordinates(mid)
					if sign*(d-plane) < 0 {
						a = mid
					} else {
						b = mid
					}
				}
				root := (a + b) / 2
				_, side, up := coordinates(root)
				if math.Abs(side) <= g.HalfSize[1] && math.Abs(up) <= g.HalfSize[2] {
					if stage == 1 {
						centre = root
					}
					stage++
					if stage == len(planes) {
						at := epoch.Add(time.Duration(math.Round(f.secondsAt(centre) * 1e9)))
						passes = append(passes, racePass{At: at, Direction: direction})
						stage = 0
					}
				} else {
					stage = 0
				}
			}
			lo, depth0 = hi, depth1
		}
	}
	if len(passes) > 1 {
		// There can be multiple visits to a gate. Report them in event-time order.
		slices.SortFunc(passes, func(a, b racePass) int { return a.At.Compare(b.At) })
	}
	return passes
}
