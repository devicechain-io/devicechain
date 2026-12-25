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

func window(a wire.Assignment, opens time.Time, length time.Duration) wire.Window {
	return wire.Window{V: 1, Kind: wire.KindWindow, AttemptID: a.AttemptID, AssignmentID: a.AssignmentID,
		OpensAt: opens.UTC().Format(time.RFC3339), ClosesAt: opens.Add(length).UTC().Format(time.RFC3339)}
}

// The window closes while the image is on its way: the download is finished and verified, nothing
// is installed, not even after a restart, and the install begins when the next window opens.
func TestAnInstallWaitsForItsMaintenanceWindow(t *testing.T) {
	e := newEnv(t)
	clock := time.Now()
	e.now = func() time.Time { return clock }
	e.agent = e.newAgent("a", "1.0.0", "boot-1")
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg := e.publish(img, img.bytes, e.signer, nil)
	closed := clock.Add(-time.Second).Truncate(time.Second)
	e.deliver(window(asg, closed.Add(-time.Hour), time.Hour))
	e.run(asg, "new")
	require.Equal(t, []string{"RECEIVED", "DOWNLOADING", "DOWNLOADED", "VERIFIED"}, e.rec.stages(t))
	require.Empty(t, e.marker("b"), "an image that may not be installed yet is not run either")

	next := clock.Add(24 * time.Hour).Truncate(time.Second)
	e.deliver(window(asg, next, time.Hour))
	e.agent = e.newAgent("a", "1.0.0", "boot-2")
	clock = next.Add(-time.Second)
	e.agent.Tick(context.Background())
	e.deliver(asg)
	require.False(t, e.didReboot())

	clock = next
	e.agent.Tick(context.Background())
	require.True(t, e.didReboot())
	require.Equal(t, []string{"INSTALLING", "REBOOTING"}, e.rec.stages(t)[4:])
}

func TestAnOpenWindowDoesNotDelayTheInstall(t *testing.T) {
	e := newEnv(t)
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg := e.publish(img, img.bytes, e.signer, nil)
	other := asg
	other.AttemptID = "att-other"
	e.deliver(window(asg, time.Now().Add(-time.Hour), 2*time.Hour))
	e.run(asg, "new")
	require.True(t, e.didReboot())
	e.deliver(window(other, time.Now(), time.Hour))
	require.Equal(t, "REBOOTING", e.rec.stages(t)[len(e.rec.stages(t))-1])
}
