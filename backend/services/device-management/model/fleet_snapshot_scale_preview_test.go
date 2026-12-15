// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	scaleImage  = "localhost:5000/device-management:candidate"
	scaleDigest = "localhost:5000/device-management@sha256:" + "aa00000000000000000000000000000000000000000000000000000000000000"
)

func scalePod(uid string) SnapshotScalePod {
	return SnapshotScalePod{UID: uid, Image: scaleImage, ImageID: scaleDigest}
}

func TestSnapshotScalePreviewOptInFailsClosed(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		got, err := SnapshotScalePreviewEnabled(func(string) string { return value })
		require.NoError(t, err, value)
		require.Equal(t, want, got, value)
	}
	for _, value := range []string{"TRUE", "1", "yes", " true", "on"} {
		_, err := SnapshotScalePreviewEnabled(func(string) string { return value })
		require.Error(t, err, value)
	}
}

type scaleClock struct{ now time.Time }

func (c *scaleClock) advance(d time.Duration) { c.now = c.now.Add(d) }

func newScaleCensus() (*snapshotScaleCensus, *scaleClock) {
	clock := &scaleClock{now: time.Unix(1_800_000_000, 0)}
	return &snapshotScaleCensus{self: "self", now: func() time.Time { return clock.now }}, clock
}

// Open only after a full settle period of clean censuses, and only for a lease.
func TestSnapshotScaleCensusSettlesThenLeases(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self"), scalePod("peer")}
	c.observe(clean, nil)
	require.False(t, c.activated(), "a first clean census proves nothing yet")
	clock.advance(snapshotScaleSettle - time.Nanosecond)
	c.observe(clean, nil)
	require.False(t, c.activated(), "one nanosecond short of the settle period")
	clock.advance(time.Nanosecond)
	c.observe(clean, nil)
	require.True(t, c.activated())
	clock.advance(snapshotScaleLease - time.Nanosecond)
	require.True(t, c.activated())
	clock.advance(time.Nanosecond)
	require.False(t, c.activated(), "a census that stops renewing must lapse")
	c.observe(clean, nil)
	require.True(t, c.activated(), "an unbroken clean run resumes at once")
	c.withdraw()
	require.False(t, c.activated())
	c.observe(clean, nil)
	require.False(t, c.activated(), "withdraw restarts the settle period")
}

// Every dirty census closes at once and restarts the settle period.
func TestSnapshotScaleCensusRefusesAnyOtherWriter(t *testing.T) {
	other := func(f func(*SnapshotScalePod)) []SnapshotScalePod {
		p := scalePod("old")
		f(&p)
		return []SnapshotScalePod{scalePod("self"), p}
	}
	for _, tc := range []struct {
		name string
		pods []SnapshotScalePod
		err  error
	}{
		{"previous release", other(func(p *SnapshotScalePod) {
			p.Image = "ghcr.io/devicechain-io/device-management:v1.16.0"
			p.ImageID = "ghcr.io/devicechain-io/device-management@sha256:" + "bb00000000000000000000000000000000000000000000000000000000000000"
		}), nil},
		{"same tag, another digest", other(func(p *SnapshotScalePod) {
			p.ImageID = "localhost:5000/device-management@sha256:" + "cc00000000000000000000000000000000000000000000000000000000000000"
		}), nil},
		{"not started yet", other(func(p *SnapshotScalePod) { p.ImageID = "" }), nil},
		{"self missing", []SnapshotScalePod{scalePod("peer")}, nil},
		{"self without a digest", []SnapshotScalePod{{UID: "self", Image: scaleImage}}, nil},
		{"self finished", []SnapshotScalePod{{UID: "self", Image: scaleImage, ImageID: scaleDigest, Finished: true}}, nil},
		{"empty inventory", nil, nil},
		{"read failed", []SnapshotScalePod{scalePod("self")}, errors.New("boom")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, clock := newScaleCensus()
			clean := []SnapshotScalePod{scalePod("self")}
			c.observe(clean, nil)
			clock.advance(snapshotScaleSettle)
			c.observe(clean, nil)
			require.True(t, c.activated())
			c.observe(tc.pods, tc.err)
			require.False(t, c.activated())
			clock.advance(time.Second)
			c.observe(clean, nil)
			require.False(t, c.activated(), "a dirty census must restart the settle period")
		})
	}
}

// A finished predecessor runs nothing and must not hold activation closed forever.
func TestSnapshotScaleCensusIgnoresFinishedPods(t *testing.T) {
	old := SnapshotScalePod{UID: "old", Image: "ghcr.io/devicechain-io/device-management:v1.16.0", Finished: true}
	require.True(t, snapshotScaleClean("self", []SnapshotScalePod{scalePod("self"), old}))
}

// Without the opt-in nothing changes: the legacy cap, activation closed. With it, only
// a passed census lifts the cap.
func TestSnapshotScalePreviewOnlyLiftsTheCapForAnOptedInConvergedInstall(t *testing.T) {
	var plain Api
	require.False(t, plain.SnapshotScalePreview())
	require.False(t, plain.FleetScalePacing())
	caps := plain.SnapshotCapabilities()
	require.False(t, caps.StartActivated)
	require.EqualValues(t, fleetSnapshotLegacyCap, caps.MaxTargets)

	var pods []SnapshotScalePod
	var opted Api
	opted.EnableSnapshotScalePreview("self", func(context.Context) ([]SnapshotScalePod, error) { return pods, nil })
	require.True(t, opted.SnapshotScalePreview())
	require.True(t, opted.FleetScalePacing())
	clock := &scaleClock{now: time.Unix(1_800_000_000, 0)}
	opted.snapshotScale.now = func() time.Time { return clock.now }
	require.False(t, opted.snapshotActivated(), "opting in alone must not activate")
	pods = []SnapshotScalePod{scalePod("self")}
	require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
	clock.advance(snapshotScaleSettle)
	require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
	caps = opted.SnapshotCapabilities()
	require.True(t, caps.StartActivated)
	require.EqualValues(t, MaxFleetTargetSnapshotMembers, caps.MaxTargets)
	pods = append(pods, SnapshotScalePod{UID: "old", Image: "ghcr.io/devicechain-io/device-management:v1.16.0"})
	require.NoError(t, opted.RunSnapshotScaleCensus(context.Background()))
	require.False(t, opted.SnapshotCapabilities().StartActivated)
	require.EqualValues(t, fleetSnapshotLegacyCap, opted.SnapshotCapabilities().MaxTargets)
}
