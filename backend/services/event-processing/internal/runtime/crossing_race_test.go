// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

// raceRecording is the drone race simulator's recording: what the drones reported, and when the
// simulator's own continuous flight went through each gate. sims/dc-simulator writes it
// (TestDroneRaceFixtureIsCurrent).
type raceRecording struct {
	Course struct {
		Origin struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
			Elevation float64 `json:"elevationM"`
		} `json:"origin"`
		Gates []struct {
			ID     string     `json:"id"`
			Center [3]float64 `json:"centerM"`
			Normal float64    `json:"normalDegrees"`
			Half   [3]float64 `json:"halfSizeM"`
		} `json:"gates"`
	} `json:"course"`
	Epoch  time.Time `json:"epoch"`
	Drones []struct {
		Device string     `json:"device"`
		Laps   []int64    `json:"lapsNs"`
		Passes []racePass `json:"passes"`
	} `json:"drones"`
	Fixes [][5]float64 `json:"fixes"`
}

type racePass struct {
	Gate      string    `json:"gate"`
	At        time.Time `json:"at"`
	Direction string    `json:"direction"`
}

const raceTenant, raceProfile = "acme", "racer@1"

func loadRace(t *testing.T) (raceRecording, *geofence.FenceSet, *RuleRegistry) {
	t.Helper()
	rules.SetCrossings(true)
	t.Cleanup(func() { rules.SetCrossings(false) })
	file, err := os.Open("testdata/drone-race.json.gz")
	require.NoError(t, err)
	defer file.Close()
	z, err := gzip.NewReader(file)
	require.NoError(t, err)
	var rec raceRecording
	require.NoError(t, json.NewDecoder(z).Decode(&rec))
	require.Len(t, rec.Drones, 3)
	require.Greater(t, len(rec.Fixes), 1500)

	var fences []geofence.SnapshotFence
	var scoped []ScopedRule
	o := rec.Course.Origin
	for _, g := range rec.Course.Gates {
		heading := math.Mod(90-g.Normal+360, 360) // the course gives the normal counter-clockwise from east
		doc := fmt.Sprintf(`{"kind":"BOX_3D","geometry":{},"box":{"frame":{"token":"course","revision":1,"latitude":%v,"longitude":%v,"elevationMeters":%v,"yawDegrees":0},`+
			`"center":{"x":%v,"y":%v,"z":%v},"headingDegrees":%v,"size":{"depth":%v,"width":%v,"height":%v}}}`,
			o.Latitude, o.Longitude, o.Elevation, g.Center[0], g.Center[1], g.Center[2], heading, 2*g.Half[0], 2*g.Half[1], 2*g.Half[2])
		fences = append(fences, geofence.SnapshotFence{Token: g.ID, Geometry: json.RawMessage(doc)})
		compiled, err := rules.Compile(rules.Rule{ID: raceTenant + "/" + raceProfile + "/" + g.ID, Name: g.ID, Type: rules.TypeCrossing,
			Gate: g.ID, Gap: rules.Duration(300 * time.Millisecond)}, rules.DefaultLimits())
		require.NoError(t, err)
		scoped = append(scoped, ScopedRule{Tenant: raceTenant, ProfileVersionToken: raceProfile, Compiled: compiled})
	}
	return rec, geofence.NewFenceSet(1, fences), NewRuleRegistry(scoped)
}

func (rec raceRecording) event(fix [5]float64) *resolvedevent.ResolvedEvent {
	text := func(v float64) *string { s := strconv.FormatFloat(v, 'f', -1, 64); return &s }
	at := rec.Epoch.Add(time.Duration(fix[1]) * time.Millisecond)
	return &resolvedevent.ResolvedEvent{
		SourceDeviceToken: rec.Drones[int(fix[0])].Device, ProfileVersionToken: raceProfile, EventType: eventtype.Location,
		OccurredTime: at, FenceSetVersion: 1,
		Payload: &resolvedevent.ResolvedLocationsPayload{Entries: []resolvedevent.ResolvedLocationEntry{
			{Latitude: text(fix[2]), Longitude: text(fix[3]), Elevation: text(fix[4]), OccurredTime: at}}},
	}
}

// fly feeds the fixes in the given order and returns the passages by drone, in the order of their
// instants. restartEvery stops the engine after that many messages and restores it from its snapshot.
func fly(t *testing.T, rec raceRecording, fences *geofence.FenceSet, reg *RuleRegistry, fixes [][5]float64, restartEvery int) map[string][]racePass {
	t.Helper()
	const lateness = time.Second
	engine := core.NewEngine(reg.Cores(), lateness)
	passes := map[string][]racePass{}
	collect := func() {
		for _, d := range engine.Drain() {
			sr, ok := reg.Lookup(d.RuleID)
			require.True(t, ok)
			if c := gateCrossing(sr.Compiled.Gate, d); c != nil {
				passes[d.Series] = append(passes[d.Series], racePass{c.Gate, c.At, string(c.Direction)})
			}
		}
	}
	for i, fix := range fixes {
		ev := rec.event(fix)
		plan := reg.Plan(uint64(i+1), raceTenant, ev, ev.OccurredTime, nil, fences)
		require.Zero(t, plan.EvalErrors)
		engine.ProcessResolved(uint64(i+1), ev.OccurredTime, plan.Events)
		collect()
		if restartEvery > 0 && i%restartEvery == restartEvery-1 {
			snap, err := engine.Snapshot()
			require.NoError(t, err)
			engine, err = core.Restore(reg.Cores(), lateness, snap)
			require.NoError(t, err)
		}
	}
	engine.Advance(rec.Epoch.Add(time.Hour))
	collect()
	for _, p := range passes {
		slices.SortFunc(p, func(a, b racePass) int { return a.At.Compare(b.At) })
	}
	return passes
}

// TestCrossingsMatchTheRaceReference: positions ten times a second at about 34 m/s give every
// passage the simulator's continuous flight made and no other, in the right direction, and lap times
// within a few milliseconds. The first drone misses a gate and the second passes one backwards.
func TestCrossingsMatchTheRaceReference(t *testing.T) {
	rec, fences, reg := loadRace(t)
	got := fly(t, rec, fences, reg, rec.Fixes, 0)
	const tolerance = 5 * time.Millisecond
	backwards, worst := 0, time.Duration(0)
	for _, d := range rec.Drones {
		require.Len(t, got[d.Device], len(d.Passes), d.Device)
		var finish []time.Time
		for i, want := range d.Passes {
			p := got[d.Device][i]
			require.Equal(t, [2]string{want.Gate, want.Direction}, [2]string{p.Gate, p.Direction}, "%s passage %d", d.Device, i)
			require.WithinDuration(t, want.At, p.At, tolerance, "%s passage %d", d.Device, i)
			worst = max(worst, p.At.Sub(want.At).Abs())
			if p.Direction == "reverse" {
				backwards++
			}
			if p.Gate == "G01" {
				finish = append(finish, p.At)
			}
		}
		require.Len(t, finish, len(d.Laps)+1)
		for lap, want := range d.Laps {
			require.InDelta(t, want, finish[lap+1].Sub(finish[lap]), float64(2*tolerance), "%s lap %d", d.Device, lap+1)
		}
	}
	require.Equal(t, 1, backwards)
	require.Len(t, rec.Drones[0].Passes, len(rec.Drones[2].Passes)-1, "the first drone misses a gate")
	t.Logf("largest difference from the reference: %s", worst)
}

// TestCrossingsAreTheSameAfterARestartAndOnReplay: a restart in the middle of the race, positions
// that arrive out of order, and positions sent twice change nothing, to the microsecond.
func TestCrossingsAreTheSameAfterARestartAndOnReplay(t *testing.T) {
	rec, fences, reg := loadRace(t)
	want := fly(t, rec, fences, reg, rec.Fixes, 0)
	require.Equal(t, want, fly(t, rec, fences, reg, rec.Fixes, 0), "replay")
	require.Equal(t, want, fly(t, rec, fences, reg, rec.Fixes, 7), "a restart after every seventh message")

	random := rand.New(rand.NewPCG(1, 2))
	shuffled := slices.Clone(rec.Fixes)
	for i := 0; i+15 <= len(shuffled); i += 15 { // half a second of the three drones
		part := shuffled[i : i+15]
		random.Shuffle(len(part), func(a, b int) { part[a], part[b] = part[b], part[a] })
	}
	require.Equal(t, want, fly(t, rec, fences, reg, shuffled, 11), "out of order")

	var twice [][5]float64
	for _, f := range rec.Fixes {
		twice = append(twice, f, f)
	}
	require.Equal(t, want, fly(t, rec, fences, reg, twice, 0), "every position twice")
}
