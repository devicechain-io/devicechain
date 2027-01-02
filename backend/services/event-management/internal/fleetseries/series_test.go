// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package fleetseries

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/stretchr/testify/require"
)

var origin = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

func minute(n int) time.Time {
	return origin.Add(time.Duration(n) * time.Minute)
}

func grid(end int) Grid {
	return Grid{origin, minute(end), 5 * time.Minute, 10 * time.Minute, "power", "kW"}
}

func sample(device uint64, at int, payload byte, value float64) Reading {
	return Reading{device, minute(at), []byte{payload}, "power", "kW", "DOUBLE", &value}
}

func TestUnequalCadenceOneVotePerMember(t *testing.T) {
	rows := []Reading{
		sample(2, -4, 1, 20), // lookback
		sample(1, 1, 2, 80),
		sample(1, 3, 3, 40),
		sample(1, 5, 4, 10),
		sample(1, 9, 5, -4),
		sample(2, 15, 6, 6),
	}
	rows[0].DataType = "INT"
	want := []Point{
		{minute(5), 2, 2, 0, 0, false, &Statistics{30, 15, 10, 20}},
		{minute(10), 2, 1, 1, 0, true, &Statistics{-4, -4, -4, -4}},
		{minute(15), 2, 2, 0, 0, false, &Statistics{2, 1, -4, 6}},
		{minute(20), 2, 1, 1, 0, true, &Statistics{6, 6, 6, 6}},
		{minute(25), 2, 0, 2, 0, true, nil},
	}
	got, err := Calculate([]uint64{2, 1}, rows, grid(25))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestMissingNeverContributesZero(t *testing.T) {
	got, err := Calculate([]uint64{1, 2, 3}, []Reading{
		sample(1, 5, 1, 8), sample(2, 10, 2, 0),
	}, grid(20))
	require.NoError(t, err)
	require.Equal(t, []Point{
		{minute(5), 3, 1, 0, 2, true, &Statistics{8, 8, 8, 8}},
		{minute(10), 3, 2, 0, 1, true, &Statistics{8, 4, 0, 8}},
		{minute(15), 3, 1, 1, 1, true, &Statistics{0, 0, 0, 0}},
		{minute(20), 3, 0, 2, 1, true, nil},
	}, got)
}

func TestExpiryAndScanEdges(t *testing.T) {
	inside := sample(2, -5, 2, 7)
	inside.Occurred = inside.Occurred.Add(time.Nanosecond)
	got, err := Calculate([]uint64{1, 2, 3, 4}, []Reading{
		sample(1, -5, 1, 11), inside, sample(3, -6, 3, 12), sample(4, 11, 4, 13),
	}, grid(10))
	require.NoError(t, err)
	require.Equal(t, []Point{
		{minute(5), 4, 1, 1, 2, true, &Statistics{7, 7, 7, 7}},
		{minute(10), 4, 0, 2, 2, true, nil},
	}, got)
}

func TestEmptyGroupAndMissingHistory(t *testing.T) {
	empty, err := Calculate(nil, nil, grid(5))
	require.NoError(t, err)
	require.Equal(t, []Point{{At: minute(5)}}, empty)
	gap, err := Calculate([]uint64{1}, nil, grid(5))
	require.NoError(t, err)
	require.Equal(t, []Point{{At: minute(5), Expected: 1, Missing: 1, Partial: true}}, gap)
}

func TestTieReplayAndShuffledInput(t *testing.T) {
	// Cancellation makes the sum sensitive to device order. The later
	// payload at the same instant has the smaller value.
	winner := sample(3, 5, 255, 1)
	winner.Occurred = winner.Occurred.In(time.FixedZone("offset", -3600))
	rows := []Reading{
		sample(3, 5, 2, 9), winner, sample(2, 4, 4, -1e16),
		sample(1, 5, 3, 1e16), sample(3, 4, 255, 4), winner,
	}
	ids := []uint64{1, 3, 2}
	g := grid(5)
	g.From = g.From.In(time.FixedZone("offset", 3600))
	for i := range len(rows) {
		before := slices.Clone(rows)
		got, err := Calculate(ids, rows, g)
		require.NoError(t, err)
		require.Equal(t, []Point{
			{minute(5), 3, 3, 0, 0, false, &Statistics{1, 1.0 / 3, -1e16, 1e16}},
		}, got)
		require.Equal(t, before, rows)
		slices.Reverse(ids)
		rows = append(rows[1:], rows[0])
		slices.Reverse(rows[:i])
	}
}

func TestRejectInvalidReadingsAtomically(t *testing.T) {
	valid := sample(1, 5, 1, 2)
	for _, change := range []func(*Reading){
		func(r *Reading) { r.Unit = "W" },
		func(r *Reading) { r.Name = "Power" },
		func(r *Reading) { r.DataType = "BOOLEAN" },
		func(r *Reading) { r.DataType = "" },
		func(r *Reading) { r.Value = nil },
		func(r *Reading) { r.PayloadID = nil },
		func(r *Reading) { r.DeviceID = 2 },
		func(r *Reading) {
			r.Occurred = valid.Occurred
			r.PayloadID = valid.PayloadID
		},
	} {
		bad := sample(1, 10, 2, 9)
		change(&bad)
		got, err := Calculate([]uint64{1}, []Reading{valid, bad}, grid(10))
		require.Error(t, err)
		require.Nil(t, got)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		got, err := Calculate([]uint64{1}, []Reading{sample(1, 2, 2, bad), valid}, grid(5))
		require.Error(t, err)
		require.Nil(t, got)
	}
	huge := sample(1, 10, 2, math.MaxFloat64)
	got, err := Calculate([]uint64{1, 2}, []Reading{valid, huge, sample(2, 10, 3, math.MaxFloat64)}, grid(10))
	require.Error(t, err)
	require.Nil(t, got)
}

func TestRefuseInvalidGridOrRoster(t *testing.T) {
	for _, ids := range [][]uint64{{0}, {1, 1}, {math.MaxUint64}} {
		_, err := Calculate(ids, nil, grid(5))
		require.Error(t, err)
	}
	for _, change := range []func(*Grid){
		func(g *Grid) { g.From = g.To },
		func(g *Grid) { g.Interval = 0 },
		func(g *Grid) { g.Interval = -time.Second },
		func(g *Grid) {
			g.From = g.From.Add(time.Second)
			g.To = g.To.Add(time.Second)
		},
		func(g *Grid) { g.To = minute(11) },
		func(g *Grid) { g.MaxAge = 0 },
		func(g *Grid) { g.MaxAge = 15*time.Minute + time.Nanosecond },
		func(g *Grid) { g.Unit = " " },
		func(g *Grid) { g.Name = "" },
	} {
		g := grid(10)
		change(&g)
		got, err := Calculate(nil, nil, g)
		require.Error(t, err)
		require.Nil(t, got)
	}
}

func TestWorkLimits(t *testing.T) {
	g := Grid{origin, minute(1440), 12 * time.Minute, 15 * time.Minute, "power", "kW"}
	ids := make([]uint64, 1000)
	for i := range ids {
		ids[i] = uint64(i + 1)
	}
	rows := make([]Reading, 250_000)
	r := sample(1, 1, 1, 3)
	for i := range rows {
		rows[i] = r
	}
	points, err := Calculate(ids, rows, g)
	require.NoError(t, err)
	require.Len(t, points, 120)
	require.Equal(t, 120_000, len(points)*points[0].Expected)
	require.Equal(t, 1, points[0].Count)

	over := func(members []uint64, candidates []Reading, request Grid) {
		t.Helper()
		got, err := Calculate(members, candidates, request)
		require.Error(t, err)
		require.Nil(t, got)
	}
	over(append(ids, 1001), nil, grid(5))
	over(ids[:1], nil, grid(605))
	over(ids, append(rows, r), g)
	g.Interval = time.Hour
	g.To = minute(1500)
	over(ids, nil, g)
	g.Interval = time.Nanosecond
	g.To = minute(1440)
	require.Error(t, g.Validate(1))
	_, limited := limit.As(grid(605).Validate(1))
	require.True(t, limited)
}
