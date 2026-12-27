// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// raceFixturePath is the recording that proves event-processing's gate crossings against this
// simulator's reference times: internal/runtime/crossing_race_test.go reads it.
const raceFixturePath = "../../../services/event-processing/internal/runtime/testdata/drone-race.json.gz"

type raceFixture struct {
	Course json.RawMessage    `json:"course"`
	Epoch  time.Time          `json:"epoch"`
	Drones []raceFixtureDrone `json:"drones"`
	Rows   [][5]float64       `json:"fixes"` // drone, milliseconds after epoch, latitude, longitude, elevation
}

type raceFixtureDrone struct {
	Device string            `json:"device"`
	Laps   []int64           `json:"lapsNs"`
	Passes []raceFixturePass `json:"passes"`
}

type raceFixturePass struct {
	Gate      string    `json:"gate"`
	At        time.Time `json:"at"`
	Direction string    `json:"direction"`
}

// TestDroneRaceFixtureIsCurrent fails when the recording no longer matches this simulator. Run it
// with DC_UPDATE_RACE_FIXTURE=1 to write a new one. The three drones are one that misses a gate, one
// that passes a gate backwards, and one that flies clean.
func TestDroneRaceFixtureIsCurrent(t *testing.T) {
	s := testDroneRace(t, 7, "missed-gate", "reversed-gate")
	truth, err := s.truth(s.Manifest().Expand(s.seed))
	require.NoError(t, err)
	f := raceFixture{Epoch: s.start}
	require.NoError(t, json.Unmarshal(droneRaceCourseJSON, &f.Course))
	for _, d := range truth.Drones[:3] {
		out := raceFixtureDrone{Device: d.Device, Passes: []raceFixturePass{{s.course.Gates[0].ID, d.Start.At, d.Start.Direction}}}
		for _, lap := range d.Laps {
			out.Laps = append(out.Laps, lap.DurationNS)
			for _, g := range lap.Gates {
				for _, p := range g.Passes {
					out.Passes = append(out.Passes, raceFixturePass{g.Gate, p.At, p.Direction})
				}
			}
		}
		f.Drones = append(f.Drones, out)
	}
	for tick := 0; tick <= s.lastTick; tick++ {
		for i := range f.Drones {
			if r, ok := s.sample(i, tick); ok {
				f.Rows = append(f.Rows, [5]float64{float64(i), float64(r.At.Sub(s.start).Milliseconds()), r.Latitude, r.Longitude, r.Elevation})
			}
		}
	}
	want, err := json.Marshal(f)
	require.NoError(t, err)

	if os.Getenv("DC_UPDATE_RACE_FIXTURE") == "1" {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		_, err = z.Write(want)
		require.NoError(t, err)
		require.NoError(t, z.Close())
		require.NoError(t, os.WriteFile(raceFixturePath, b.Bytes(), 0o644))
	}
	file, err := os.Open(raceFixturePath)
	require.NoError(t, err)
	defer file.Close()
	z, err := gzip.NewReader(file)
	require.NoError(t, err)
	var got raceFixture
	require.NoError(t, json.NewDecoder(z).Decode(&got))
	require.Equal(t, f.Drones, got.Drones)
	require.Equal(t, len(f.Rows), len(got.Rows))
	for i := range f.Rows {
		require.InDeltaSlice(t, f.Rows[i][:], got.Rows[i][:], 1e-6, "fix %d", i)
	}
}
