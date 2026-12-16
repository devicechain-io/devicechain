// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
)

func (r *ackRig) seedTTS(t *testing.T) Pending {
	t.Helper()
	return r.seed(t, func(p *Pending) {
		p.Integration, p.DevEUI, p.DeviceRef, p.QueueItemID = "tts1", "", "my-app/sensor-1", ttsKey
	})
}

func ttsReport(kind string, acked bool) cmddownlink.DownlinkReport {
	return cmddownlink.DownlinkReport{Integration: "tts1", Kind: kind, DevEUI: "0004A30B001C0530",
		DeviceRef: "my-app/sensor-1", DeviceToken: "dev-1", QueueItemID: ttsKey, Acknowledged: acked}
}

func TestATTSAckNackSentAndFailedMapOnlyToWhatTheyProve(t *testing.T) {
	// downlink_ack: the device acknowledged.
	r := newAckRig(t)
	r.seedTTS(t)
	r.deliver(t, ttsReport("ack", true), 1)
	require.Len(t, r.resp.envs, 1)
	require.True(t, r.resp.envs[0].Success)
	require.Equal(t, "claimed-nonce", r.resp.envs[0].DispatchNonce)

	// downlink_nack: the device did not. That is not proof it never heard the frame (the ack may
	// have been lost), so it is TIMEOUT / UNKNOWN, never NOT_DELIVERED.
	r = newAckRig(t)
	r.seedTTS(t)
	r.deliver(t, ttsReport("ack", false), 1)
	require.Len(t, r.resp.envs, 1)
	require.False(t, r.resp.envs[0].Success)
	require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach)
	require.Equal(t, 1, r.m.get(AckTimedOut))

	// downlink_sent: a gateway transmitted it. Recorded; the command keeps waiting.
	r = newAckRig(t)
	r.seedTTS(t)
	r.deliver(t, ttsReport("txack", false), 1)
	require.Empty(t, r.resp.envs)
	require.Equal(t, 1, r.pend.size())
	require.Equal(t, 1, r.m.get(AckTransmitted))

	// downlink_failed with one of the network server's own pre-transmission drops, no retry before it and
	// no transmission reported: NOT_DELIVERED (UNSENT).
	r = newAckRig(t)
	r.seedTTS(t)
	a := r.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 1)
	require.True(t, a.acked)
	require.Len(t, r.resp.envs, 1)
	e := r.resp.envs[0]
	require.False(t, e.Success)
	require.Equal(t, cmddownlink.ReachUnsent, e.Reach)
	require.JSONEq(t, `{"reason":"DOWNLINK_FAILED"}`, *e.Payload)
	require.Zero(t, r.pend.size())
	require.Equal(t, 1, r.m.get(AckFailed))
}

func TestDefinitiveUnsentSurvivesPublishFailureAndSweep(t *testing.T) {
	ctx := context.Background()
	r := newAckRig(t)
	p := r.seedTTS(t)
	store := newDBPending(t)
	require.NoError(t, store.Add(ctx, p))
	r.f.pending = store
	r.now = p.DeadlineAt.Add(time.Second)
	rep := ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink")
	r.resp.fail = errors.New("broker down")
	require.False(t, r.deliver(t, rep, 1).acked)
	require.Equal(t, 1, r.m.get(AckResponseFail))

	// Another replica sweeps before the report redelivers.
	r.resp.fail = nil
	other := newAckRig(t)
	other.f.pending = store
	other.now = r.now.Add(SettleLease + time.Second)
	other.f.Sweep(ctx)
	require.Len(t, other.resp.envs, 1)
	got := other.resp.envs[0]
	require.False(t, got.Success)
	require.Equal(t, cmddownlink.ReachUnsent, got.Reach)
	require.Equal(t, p.CommandToken, got.CommandToken)
	require.Equal(t, p.DispatchNonce, got.DispatchNonce)
	require.JSONEq(t, `{"reason":"DOWNLINK_FAILED"}`, *got.Payload)
	require.Zero(t, other.m.get(AckDeadline))
	require.Equal(t, 1, other.m.get(AckFailed))
	r.now = other.now
	require.True(t, r.deliver(t, rep, 2).acked)
	require.Empty(t, r.resp.envs)
}

func ttsFailed(attempt int, ns, name string) cmddownlink.DownlinkReport {
	rep := ttsReport("failed", false)
	rep.Attempt, rep.ErrorNamespace, rep.ErrorName = attempt, ns, name
	return rep
}

// 🔴 downlink_failed IS NOT ALWAYS A FRAME THAT NEVER LEFT. The Application Server emits it when it
// gives up retrying a transmitted confirmed downlink, so every case that cannot positively show a
// pre-transmission drop must be TIMEOUT / UNKNOWN, never NOT_DELIVERED.
func TestAFailedReportThatCannotShowTheFrameNeverLeftIsTimeoutNotNotDelivered(t *testing.T) {
	cases := map[string]struct {
		rep      cmddownlink.DownlinkReport
		txBefore bool
	}{
		"retries exhausted (AS emits it after transmissions)":                                {ttsFailed(8, "pkg/applicationserver", "max_retries_reached"), false},
		"re-push after a nack failed (attempt 1)":                                            {ttsFailed(1, "pkg/networkserver", "downlink_expired"), false},
		"unknown_session (after a rejoin, an earlier ambiguous scheduling may have sent it)": {ttsFailed(0, "pkg/networkserver", "unknown_session"), false},
		"application_downlink_too_long (after a data-rate drop, likewise)":                   {ttsFailed(0, "pkg/networkserver", "application_downlink_too_long"), false},
		"any retry at all":                                        {ttsFailed(2, "pkg/networkserver", "unknown_session"), false},
		"failed after a downlink_sent":                            {ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), true},
		"pre-transmission drop on retry":                          {ttsFailed(1, "pkg/networkserver", "confirmed_multicast_downlink"), false},
		"an expiry (a drop that can follow a scheduling attempt)": {ttsFailed(0, "pkg/networkserver", "downlink_expired"), false},
		"an invalid absolute time (a gateway scheduling outcome)": {ttsFailed(0, "pkg/networkserver", "absolute_time"), false},
		"invalid fixed paths (a gateway scheduling outcome)":      {ttsFailed(0, "pkg/networkserver", "fixed_paths"), false},
		"a gateway transmission error":                            {ttsFailed(0, "pkg/networkserver", "transmission"), false},
		"an error name nobody classified":                         {ttsFailed(0, "pkg/networkserver", "something_new"), false},
		"no error at all":                                         {ttsFailed(0, "", ""), false},
		"a pre-transmission name from another namespace":          {ttsFailed(0, "pkg/applicationserver", "confirmed_multicast_downlink"), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newAckRig(t)
			r.seedTTS(t)
			if c.txBefore {
				r.deliver(t, ttsReport("txack", false), 1)
				require.Empty(t, r.resp.envs)
			}
			r.pend.beforeUnsent = func() { t.Error("ambiguous failure attempted to persist UNSENT") }
			a := r.deliver(t, c.rep, 1)
			require.True(t, a.acked)
			require.Len(t, r.resp.envs, 1)
			e := r.resp.envs[0]
			require.False(t, e.Success)
			require.Equal(t, cmddownlink.ReachUnanswered, e.Reach, "UNSENT would offer a retry as safe for a frame that may have been transmitted")
			require.JSONEq(t, `{"reason":"DOWNLINK_FAILED_MAYBE_SENT"}`, *e.Payload)
			require.Equal(t, 1, r.m.get(AckFailedMaybeSent))
			require.Zero(t, r.m.get(AckFailed))
		})
	}

	// Each of the network server's own pre-transmission drops, alone, is NOT_DELIVERED.
	for name := range preTransmissionErrors {
		r := newAckRig(t)
		r.seedTTS(t)
		r.deliver(t, ttsFailed(0, "pkg/networkserver", name), 1)
		require.Len(t, r.resp.envs, 1, name)
		require.Equal(t, cmddownlink.ReachUnsent, r.resp.envs[0].Reach, name)
	}
}

// A transmission report recorded by another worker after this one loaded the row must still count: the
// decision is made on the row as it is once the lease is held.
func TestAFailedReportDecidesOnTheRowAsItIsOnceTheLeaseIsHeld(t *testing.T) {
	r := newAckRig(t)
	r.seedTTS(t)
	r.pend.onClaim = func() {
		now := r.now
		for id, p := range r.pend.rows {
			p.TransmittedAt = &now
			r.pend.rows[id] = p
		}
	}
	r.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 1)
	require.Len(t, r.resp.envs, 1)
	require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach, "a txack that landed between the read and the claim means it may have been sent")

	// A row that cannot be read again is treated the same way.
	r2 := newAckRig(t)
	r2.seedTTS(t)
	r2.pend.onClaim = func() { r2.pend.findErr = errors.New("db down") }
	r2.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 1)
	require.Len(t, r2.resp.envs, 1)
	require.Equal(t, cmddownlink.ReachUnanswered, r2.resp.envs[0].Reach)
}

func TestAReportForTheRightDeviceRefButNotTheDeviceTheDownlinkWentToSettlesNothing(t *testing.T) {
	for name, token := range map[string]string{"another device token": "dev-2", "no device token": ""} {
		t.Run(name, func(t *testing.T) {
			r := newAckRig(t)
			r.seedTTS(t)
			rep := ttsReport("ack", true)
			rep.DeviceToken = token
			a := r.deliver(t, rep, 1)
			require.True(t, a.acked)
			require.Empty(t, r.resp.envs, "DeviceRef is text the network server sent; the resolved device is what must agree")
			require.Equal(t, 1, r.m.get(AckMismatch))
		})
	}
}

func TestATTSReportIsMatchedOnItsDeviceRefAndANoLongerPendingFailedIsUnmatched(t *testing.T) {
	for name, mut := range map[string]func(*cmddownlink.DownlinkReport){
		"another application": func(rep *cmddownlink.DownlinkReport) { rep.DeviceRef = "other-app/sensor-1" },
		"another device":      func(rep *cmddownlink.DownlinkReport) { rep.DeviceRef = "my-app/sensor-2" },
		"another integration": func(rep *cmddownlink.DownlinkReport) { rep.Integration = "tts2" },
		"no device ref":       func(rep *cmddownlink.DownlinkReport) { rep.DeviceRef = "" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newAckRig(t)
			r.seedTTS(t)
			rep := ttsReport("failed", false)
			mut(&rep)
			a := r.deliver(t, rep, 1)
			require.True(t, a.acked)
			require.Empty(t, r.resp.envs, "a correlation id alone settles nothing")
			require.Equal(t, 1, r.pend.size())
			require.Equal(t, 1, r.m.get(AckMismatch))
		})
	}

	// A ChirpStack-shaped report (a DevEUI, no device ref) cannot settle a TTS downlink, nor the reverse.
	r := newAckRig(t)
	r.seedTTS(t)
	cs := report("ack", true)
	cs.QueueItemID = ttsKey
	cs.Integration = "tts1"
	r.deliver(t, cs, 1)
	require.Empty(t, r.resp.envs)
	require.Equal(t, 1, r.m.get(AckMismatch))

	r2 := newAckRig(t)
	r2.seed(t, nil) // a ChirpStack downlink
	rep := report("ack", true)
	rep.DeviceRef = "my-app/sensor-1"
	r2.deliver(t, rep, 1)
	require.Empty(t, r2.resp.envs)
	require.Equal(t, 1, r2.m.get(AckMismatch))
}

func TestAReportNamingNoDeviceAtAllIsPoison(t *testing.T) {
	r := newAckRig(t)
	r.seedTTS(t)
	rep := ttsReport("ack", true)
	rep.DevEUI, rep.DeviceRef = "", ""
	a := r.deliver(t, rep, 1)
	require.True(t, a.acked)
	require.Equal(t, 1, r.m.get(AckPoison))
	require.Empty(t, r.resp.envs)
}

// A transmission reported after the feed's final read but before UNSENT is persisted is the last window
// the conditional write guards. Losing it must leave the report unanswered (never a safe-to-retry
// UNSENT), and the redelivery then sees the transmission and answers it as unanswered.
func TestRecordUnsentLosingTheRaceToATransmissionPublishesNoRetrySafeAnswer(t *testing.T) {
	r := newAckRig(t)
	r.seedTTS(t)
	r.pend.beforeUnsent = func() {
		r.pend.mu.Lock()
		defer r.pend.mu.Unlock()
		at := r.now
		for id, p := range r.pend.rows {
			p.TransmittedAt = &at
			r.pend.rows[id] = p
		}
	}
	a := r.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 1)
	require.False(t, a.acked, "the message is left for redelivery")
	require.Empty(t, r.resp.envs, "no answer, least of all a retry-safe one")
	require.Equal(t, 1, r.m.get(AckContended))
	require.False(t, r.pend.rows[1].Unsent, "no UNSENT marker was stored")

	r.pend.beforeUnsent = nil
	r.now = r.now.Add(SettleLease + time.Second)
	r.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 2)
	require.Len(t, r.resp.envs, 1)
	require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach)
}

func TestRecordUnsentStoreFailurePublishesNothing(t *testing.T) {
	r := newAckRig(t)
	r.seedTTS(t)
	r.pend.unsentErr = errors.New("db down")
	a := r.deliver(t, ttsFailed(0, "pkg/networkserver", "confirmed_multicast_downlink"), 1)
	require.False(t, a.acked)
	require.Empty(t, r.resp.envs)
	require.Equal(t, 1, r.m.get(AckStoreFailed))
	require.False(t, r.pend.rows[1].Unsent)
}
