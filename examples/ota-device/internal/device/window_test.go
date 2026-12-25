// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package device_test

import (
	"context"
	"testing"
	"time"

	"devicechain.io/examples/ota-device/internal/wire"
	"github.com/stretchr/testify/require"
)

// scheduled is the assignment as the platform sends it with a maintenance window.
func scheduled(a wire.Assignment, opens time.Time, length time.Duration) wire.Assignment {
	a.OpensAt, a.ClosesAt = opens.UTC().Format(time.RFC3339), opens.Add(length).UTC().Format(time.RFC3339)
	return a
}

// waiting is a device that verified an image after its window closed and holds the bounds of the next
// opening, one day later. set moves the device's clock.
func waiting(t *testing.T) (e *env, asg wire.Assignment, next time.Time, set func(time.Time)) {
	e = newEnv(t)
	clock := time.Now()
	e.now = func() time.Time { return clock }
	e.agent = e.newAgent("a", "1.0.0", "boot-1")
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg = e.publish(img, img.bytes, e.signer, nil)
	closed := clock.Add(-time.Second).Truncate(time.Second)
	e.run(scheduled(asg, closed.Add(-time.Hour), time.Hour), "new")
	require.Equal(t, []string{"RECEIVED", "DOWNLOADING", "DOWNLOADED", "VERIFIED"}, e.rec.stages(t))
	require.Empty(t, e.marker("b"), "an image that may not be installed yet is not run either")
	next = clock.Add(24 * time.Hour).Truncate(time.Second)
	e.deliver(scheduled(asg, next, time.Hour))
	return e, asg, next, func(at time.Time) { clock = at }
}

// The window closes while the image is on its way: the download is finished and verified, nothing
// is installed, not even after a restart, and the install begins when the platform confirms the next
// window. An assignment without bounds, as an older platform release sends it, opens nothing.
func TestAnInstallWaitsForItsMaintenanceWindow(t *testing.T) {
	e, asg, next, set := waiting(t)
	e.agent = e.newAgent("a", "1.0.0", "boot-2")
	set(next.Add(-time.Second))
	e.agent.Tick(context.Background())
	require.Zero(t, e.rec.count(t, wire.KindSync), "the window is not open yet, so there is nothing to ask")
	set(next)
	e.deliver(asg)
	require.False(t, e.didReboot())

	e.deliver(scheduled(asg, next, time.Hour))
	require.True(t, e.didReboot())
	require.Equal(t, []string{"INSTALLING", "REBOOTING"}, e.rec.stages(t)[4:])
}

// Bounds sent before the window opened do not permit an install: the update was cancelled while the
// device was offline. It asks once the window is open, and until it is answered it holds.
func TestAnUpdateCancelledWhileTheDeviceWasOfflineIsNotInstalled(t *testing.T) {
	e, asg, next, set := waiting(t)
	set(next)
	e.agent.Tick(context.Background())
	e.agent.Tick(context.Background())
	require.Equal(t, 1, e.rec.count(t, wire.KindSync), "one ask, then the usual pause before the next")
	set(next.Add(10 * time.Minute))
	e.agent.Tick(context.Background())
	require.Equal(t, 2, e.rec.count(t, wire.KindSync))
	require.False(t, e.didReboot())
	require.Empty(t, e.marker("b"))

	e.deliver(wire.Cancel{V: 1, Kind: wire.KindCancel, AttemptID: asg.AttemptID, AssignmentID: asg.AssignmentID})
	set(next.Add(20 * time.Minute))
	e.agent.Tick(context.Background())
	require.Equal(t, "ABANDONED", e.rec.stages(t)[4])
	require.False(t, e.didReboot())
}

// The window closes while the image is asked what it is, the last thing before the install.
func TestAnInstallDoesNotBeginOnceTheWindowClosedDuringTheIdentityCheck(t *testing.T) {
	e := newEnv(t)
	closes := time.Now().Truncate(time.Second).Add(time.Second)
	e.now = func() time.Time {
		if e.marker("b") != "" {
			return closes
		}
		return closes.Add(-time.Second)
	}
	e.agent = e.newAgent("a", "1.0.0", "boot-1")
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg := e.publish(img, img.bytes, e.signer, nil)
	e.run(scheduled(asg, closes.Add(-time.Hour), time.Hour), "new")
	require.NotEmpty(t, e.marker("b"), "the image was asked")
	require.Equal(t, "VERIFIED", e.rec.stages(t)[len(e.rec.stages(t))-1])
	require.False(t, e.didReboot())
}

func TestAnOpenWindowDoesNotDelayTheInstall(t *testing.T) {
	e := newEnv(t)
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg := scheduled(e.publish(img, img.bytes, e.signer, nil), time.Now().Add(-time.Hour), 2*time.Hour)
	e.run(asg, "new")
	require.True(t, e.didReboot())
}
