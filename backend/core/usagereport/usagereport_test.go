// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereport

import (
	"bytes"
	"compress/gzip"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func count(n int64) *int64 { return &n }

func sample() Report {
	return Report{Instance: "acme", Day: "2026-12-24", PublishedAt: time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC),
		Tenants: []Tenant{{Token: "north", EventsIngested: count(12), CommandsAccepted: count(0)}}}
}

func TestReportRoundTripKeepsUnknownApartFromZero(t *testing.T) {
	want := sample()
	raw, err := Encode(want)
	require.NoError(t, err)
	day, _ := time.Parse("2006-01-02", want.Day)
	got, err := Decode(raw, "acme", Slot(day))
	require.NoError(t, err)
	want.Version = 1
	require.Equal(t, want, got)
	require.Nil(t, got.Tenants[0].RegisteredDevices)
	require.Zero(t, *got.Tenants[0].CommandsAccepted)
}

func TestSlotsHoldSixtyTwoConsecutiveDays(t *testing.T) {
	day := time.Date(2026, 2, 20, 0, 0, 0, 0, time.UTC)
	seen := map[int]bool{}
	for i := range Slots {
		seen[Slot(day.AddDate(0, 0, i))] = true
	}
	require.Len(t, seen, Slots)
	require.Equal(t, 62, Slots, "the chart's Roles name this many ConfigMaps")
	require.Equal(t, Slot(day), Slot(day.AddDate(0, 0, Slots)))
	require.Equal(t, "dc-acme-usage-07", ConfigMapName("acme", 7))
}

func TestDecodeRefusesAnythingThatIsNotAClosedDayOfTheInstance(t *testing.T) {
	day, _ := time.Parse("2006-01-02", "2026-12-24")
	for name, change := range map[string]func(*Report){
		"other instance": func(r *Report) { r.Instance = "other" },
		"other slot":     func(r *Report) { r.Day = "2026-12-23" },
		"no day":         func(r *Report) { r.Day = "" },
		"open day":       func(r *Report) { r.PublishedAt = day.Add(23 * time.Hour) },
		"negative":       func(r *Report) { r.Tenants[0].EventsIngested = count(-1) },
		"absurd":         func(r *Report) { r.Tenants[0].EventsIngested = count(maxCount + 1) },
		"token":          func(r *Report) { r.Tenants[0].Token = "" },
		"epoch":          func(r *Report) { r.Tenants[0].Epoch = "yesterday" },
		"twice":          func(r *Report) { r.Tenants = append(r.Tenants, r.Tenants[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			r := sample()
			change(&r)
			raw, err := Encode(r)
			require.NoError(t, err)
			_, err = Decode(raw, "acme", Slot(day))
			require.Error(t, err)
		})
	}
	_, err := Decode([]byte("{}"), "acme", Slot(day))
	require.Error(t, err)
}

func TestDecodeStopsAtTheExpansionLimit(t *testing.T) {
	var bomb bytes.Buffer
	zip := gzip.NewWriter(&bomb)
	_, err := zip.Write(make([]byte, maxDecoded+1))
	require.NoError(t, err)
	require.NoError(t, zip.Close())
	_, err = Decode(bomb.Bytes(), "acme", 0)
	require.ErrorContains(t, err, "too large")
}

func TestEncodeRefusesADayThatDoesNotFit(t *testing.T) {
	r := sample()
	random := rand.New(rand.NewPCG(1, 2))
	for range 60_000 {
		r.Tenants = append(r.Tenants, Tenant{Token: strconv.FormatUint(random.Uint64(), 36) + strconv.FormatUint(random.Uint64(), 36)})
	}
	_, err := Encode(r)
	require.ErrorIs(t, err, ErrTooLarge)
}
