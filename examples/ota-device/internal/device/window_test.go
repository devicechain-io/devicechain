// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package device_test

import (
	"context"
	"encoding/json"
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

// asked are the ids of the questions whether an install may begin, in order.
func (e *env) asked() (ids []string) {
	for _, f := range e.rec.all() {
		var s wire.Sync
		require.NoError(e.t, json.Unmarshal(f, &s))
		if s.Kind == wire.KindSync && s.SyncID != "" {
			ids = append(ids, s.SyncID)
		}
	}
	return ids
}

// permit answers the latest question.
func (e *env) permit(asg wire.Assignment) wire.Assignment {
	require.NotEmpty(e.t, e.asked(), "the device asked nothing")
	asg.SyncID = e.asked()[len(e.asked())-1]
	return asg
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
// is installed, not even after a restart, and the install begins when the platform answers what the
// device asks in the next window. An assignment without bounds, as an older platform release sends it,
// opens nothing.
func TestAnInstallWaitsForItsMaintenanceWindow(t *testing.T) {
	e, asg, next, set := waiting(t)
	e.agent = e.newAgent("a", "1.0.0", "boot-2")
	set(next.Add(-time.Second))
	e.agent.Tick(context.Background())
	require.Len(t, e.asked(), 1, "one ask in the window that had closed, none before the next opens")
	set(next)
	e.deliver(asg)
	require.False(t, e.didReboot())

	e.agent.Tick(context.Background())
	e.deliver(e.permit(scheduled(asg, next, time.Hour)))
	require.True(t, e.didReboot())
	require.Equal(t, []string{"INSTALLING", "REBOOTING"}, e.rec.stages(t)[4:])
}

// Messages that waited for a device that was offline: the offer repeated in the window, and the answers
// to a question from before the opening and to one without an id. The update was cancelled after they
// were sent, so none of them permits the install.
func TestAMessageThatWaitedOnTheWayPermitsNoInstall(t *testing.T) {
	e, asg, next, set := waiting(t)
	before := e.permit(scheduled(asg, next, time.Hour))
	set(next.Add(time.Minute))
	e.deliver(before) // still the latest question: the device has not asked in this window yet
	e.deliver(scheduled(asg, next, time.Hour))
	first := e.permit(scheduled(asg, next, time.Hour))
	require.NotEqual(t, before.SyncID, first.SyncID, "asked again in the open window")
	set(next.Add(20 * time.Minute))
	e.agent.Tick(context.Background())
	e.deliver(first)
	require.False(t, e.didReboot(), "an answer to an older question")
	require.Empty(t, e.marker("b"))

	e.deliver(wire.Cancel{V: 1, Kind: wire.KindCancel, AttemptID: asg.AttemptID, AssignmentID: asg.AssignmentID})
	set(next.Add(40 * time.Minute))
	e.agent.Tick(context.Background())
	require.Equal(t, "ABANDONED", e.rec.stages(t)[4])
	require.False(t, e.didReboot())
}

// Until it is answered the device holds, and asks again with the usual pause.
func TestAnUnansweredDeviceAsksAgain(t *testing.T) {
	e, _, next, set := waiting(t)
	n := len(e.asked())
	set(next)
	e.agent.Tick(context.Background())
	e.agent.Tick(context.Background())
	require.Len(t, e.asked(), n+1)
	set(next.Add(10 * time.Minute))
	e.agent.Tick(context.Background())
	require.Len(t, e.asked(), n+2)
	require.False(t, e.didReboot())
}

// The platform answers one sync in five seconds, so the sync of a reconnect must itself be the question:
// one sent right behind it is dropped, and the next is due after a one-minute window has closed.
func TestAReconnectInTheOpenWindowAsksToInstall(t *testing.T) {
	for _, restart := range []bool{false, true} {
		e, asg, next, set := waiting(t)
		if restart {
			e.agent = e.newAgent("a", "1.0.0", "boot-2")
		}
		open := scheduled(asg, next, time.Minute)
		set(next.Add(-time.Second))
		n := len(e.asked())
		require.NoError(t, e.agent.OnConnect(context.Background()))
		require.Len(t, e.asked(), n, "no question before the window opens")

		set(next.Add(10 * time.Second))
		from := len(e.rec.all())
		require.NoError(t, e.agent.OnConnect(context.Background()))
		var first *wire.Sync
		for _, f := range e.rec.all()[from:] {
			var s wire.Sync
			require.NoError(t, json.Unmarshal(f, &s))
			if s.Kind == wire.KindSync && first == nil {
				first = &s
			}
		}
		require.NotNil(t, first)
		open.SyncID = first.SyncID // the platform answers the first sync and drops what follows within 5 s
		e.deliver(open)
		require.True(t, e.didReboot(), "restart %v", restart)
	}
}

// A connection that drops right after the question: the platform answers the question and drops the
// reconnect's sync, so that sync must not make the answer an old one.
func TestAReconnectRightAfterTheQuestionKeepsIt(t *testing.T) {
	e, asg, next, set := waiting(t)
	set(next)
	e.agent.Tick(context.Background())
	answer := e.permit(scheduled(asg, next, time.Minute))
	set(next.Add(2 * time.Second))
	require.NoError(t, e.agent.OnConnect(context.Background()))
	e.deliver(answer)
	require.True(t, e.didReboot())
}

// Two platform replicas may both send an offer. It is the same assignment, so it is one download and one
// install.
func TestTheSameOfferTwiceIsOneInstall(t *testing.T) {
	e := newEnv(t)
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg := scheduled(e.publish(img, img.bytes, e.signer, nil), time.Now().Add(-time.Hour), 2*time.Hour)
	e.deliver(asg)
	e.deliver(asg)
	e.deliver(e.grantFor(asg, "new"))
	e.deliver(asg)
	answer := e.permit(asg)
	e.deliver(answer)
	e.deliver(answer)
	e.deliver(asg)
	require.True(t, e.didReboot())
	require.Len(t, e.ranges(), 1, "one download")
	require.Equal(t, []string{"RECEIVED", "DOWNLOADING", "DOWNLOADED", "VERIFIED", "INSTALLING", "REBOOTING"}, e.rec.stages(t))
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
	asg = scheduled(asg, closes.Add(-time.Hour), time.Hour)
	e.run(asg, "new")
	e.deliver(e.permit(asg))
	require.NotEmpty(t, e.marker("b"), "the image was asked")
	require.Equal(t, "VERIFIED", e.rec.stages(t)[len(e.rec.stages(t))-1])
	require.False(t, e.didReboot())
}

func TestAnOpenWindowDoesNotDelayTheInstall(t *testing.T) {
	e := newEnv(t)
	img := mkImage(t, "new", "1.1.0", product, "good")
	asg := scheduled(e.publish(img, img.bytes, e.signer, nil), time.Now().Add(-time.Hour), 2*time.Hour)
	e.run(asg, "new")
	e.deliver(e.permit(asg)) // asked at once, not at the next tick
	require.True(t, e.didReboot())
}
