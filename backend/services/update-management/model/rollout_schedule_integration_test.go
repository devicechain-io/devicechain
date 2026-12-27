// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/maintwindow"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

// The start time, the window and its close on the shipped build, with every pass run by two
// replicas at once: each device is told once.
func TestAScheduledRolloutOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 2)
	opens := time.Date(2026, 10, 12, 2, 0, 0, 0, time.UTC) // a Monday
	closes, again := opens.Add(2*time.Hour), opens.AddDate(0, 0, 7)
	replicas := []*Api{e.replica(), e.replica()}
	var mu sync.Mutex
	clock := opens.Add(-time.Hour)
	set := func(at time.Time) { mu.Lock(); defer mu.Unlock(); clock = at }
	for _, a := range replicas {
		a.Clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	}
	pass := func() {
		var wg sync.WaitGroup
		for _, a := range replicas {
			wg.Go(func() {
				_, _ = a.AdvanceRollouts(context.Background())
				_, _ = a.AdvanceWindows(context.Background())
			})
		}
		wg.Wait()
	}
	startAt := opens.Add(-30 * time.Minute)
	_, err := replicas[0].CreateRollout(e.ctx(), RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet",
		MaxInFlight: 2, StartAt: &startAt, Window: &RolloutWindow{Timezone: "UTC",
			Slots: []maintwindow.Slot{{Day: "MONDAY", Start: "02:00", DurationMinutes: 120}}}})
	require.NoError(t, err)
	_, err = replicas[0].StartRollout(e.ctx(), "r1")
	require.NoError(t, err)
	pass()
	require.Empty(t, e.desired.kinds(t, "dev-0"))

	set(opens)
	pass()
	told := []string{ota.KindUpdateAssignment}
	require.Equal(t, told, e.desired.kinds(t, "dev-0"))
	require.Equal(t, told, e.desired.kinds(t, "dev-1"))

	views, err := replicas[0].CurrentUpdates(e.ctx(), "dev-0")
	require.NoError(t, err)
	require.Len(t, views, 1)
	_, err = replicas[0].ApplyReport(e.ctx(), "dev-0", progress(&views[0], 1, ota.StageDownloading, "b1"))
	require.NoError(t, err)
	set(closes)
	pass()
	require.Len(t, e.desired.kinds(t, "dev-0"), 1, "a device that answered asks for the next opening itself")
	require.Len(t, e.desired.kinds(t, "dev-1"), 1, "a silent one is offered the update again only when it opens")
	set(again)
	pass()
	require.Len(t, e.desired.kinds(t, "dev-1"), 2)

	// Paused: due again, and no replica offers. Aborted: the silent device's update ends, the other's goes on.
	_, err = replicas[0].PauseRollout(e.ctx(), "r1")
	require.NoError(t, err)
	set(again.AddDate(0, 0, 7))
	pass()
	require.Len(t, e.desired.kinds(t, "dev-1"), 2)
	_, err = replicas[1].AbortRollout(e.ctx(), "r1")
	require.NoError(t, err)
	left, err := replicas[0].CurrentUpdates(e.ctx(), "dev-1")
	require.NoError(t, err)
	require.Empty(t, left)
	left, err = replicas[0].CurrentUpdates(e.ctx(), "dev-0")
	require.NoError(t, err)
	require.Len(t, left, 1)
}
