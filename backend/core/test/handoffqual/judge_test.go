// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package handoffqual

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var fixtureBinding = Binding{Tenant: "east", Incarnation: "life-2", Placement: 4, Epoch: 7, Revision: 9}

func TestDroppedHandoffReceipt(t *testing.T) {
	// The seven recordings describe bytes seen by a peer and durable rows
	// read independently. Every path uses the same judge in the live matrix.
	cases := []struct {
		site Site
		wire Frame
	}{
		{MQTT, Fingerprint("test.east.device-commands.pump", 0, []byte(`{"token":"c3","dispatchNonce":"n3"}`))},
		{LwM2MLive, Fingerprint("PUT /3303/0/5700", 0, []byte{42})},
		{LwM2MWake, Fingerprint("POST /3/0/4", 0, nil)},
		{SparkplugLive, Fingerprint("spBv1.0/test/DCMD/edge/pump", 0, []byte{0x18, 0x01})},
		{SparkplugWake, Fingerprint("spBv1.0/test/NCMD/edge", 0, []byte{0x18, 0x02})},
		{LPWAN, Fingerprint("POST /api/devices/aabb001122334455/queue", 0, []byte(`{"queueItem":{"data":"Kg=="}}`))},
		{HTTPPull, Fingerprint("GET /commands", 200, []byte(`{"commands":[{"token":"c3","attempt":1}]}`))},
	}
	for _, tc := range cases {
		t.Run(string(tc.site), func(t *testing.T) {
			attempt := Reservation{Binding: fixtureBinding, ID: "r3", Command: "c3", Nonce: "n3",
				Writer: "boot-15", Site: tc.site, Sequence: 11, State: "HANDED_OFF"}
			clean := Snapshot{Tenant: "east", Reservations: []Reservation{attempt}, CDReceipts: []Receipt{{
				Binding: fixtureBinding, Ref: "r3", Producer: "boot-15", Phase: "HANDED_OFF", Hash: "sha256:33", Sequence: 11,
			}}}
			want := []Frame{tc.wire}
			received := WireWindow{Site: tc.site, Complete: true, Frames: want}
			require.NoError(t, JudgeHandoff(tc.site, received, want, clean, []Reservation{attempt}))

			planted := clean
			planted.CDReceipts = nil
			require.ErrorContains(t, JudgeHandoff(tc.site, received, want, planted, []Reservation{attempt}), "handoff receipt")
			require.NoError(t, JudgeHandoff(tc.site, received, want, clean, []Reservation{attempt}))

			require.Error(t, JudgeHandoff(tc.site, WireWindow{Site: tc.site}, want, clean, []Reservation{attempt}))
			require.Error(t, JudgeWire(tc.site, WireWindow{Site: tc.site, Complete: true}, want))
			require.Error(t, JudgeWire(tc.site, WireWindow{Site: tc.site, Complete: true, Frames: []Frame{tc.wire, tc.wire}}, want))
		})
	}
}

func TestResurrectedWriterAdmitted(t *testing.T) {
	empty := WireWindow{Site: MQTT, Complete: true}
	before := Snapshot{Tenant: "east", Gates: []Gate{{Binding: fixtureBinding, Sequence: 11, State: "OPEN"}},
		Commands: []Command{{Tenant: "east", ID: "c3", State: "QUEUED"}}}
	refused := Refusal{Target: "old-cd-uid", Answer: "DCC01"}
	require.NoError(t, JudgeWriter(MQTT, empty, before, before, refused, refused))

	// Even if the legacy endpoint reports a refusal, its SQL must not have
	// committed a claim or rotated the nonce. The wire remains empty here.
	admitted := before
	admitted.Commands = []Command{{Tenant: "east", ID: "c3", State: "SENT", Nonce: "legacy", Attempt: 1}}
	require.ErrorContains(t, JudgeWriter(MQTT, empty, before, admitted, refused, refused), "durable command")
	require.ErrorContains(t, JudgeWriter(MQTT, empty, before, before, refused, Refusal{Target: refused.Target}), "guard refusal")
	require.NoError(t, JudgeWriter(MQTT, empty, before, before, refused, refused))
}

func TestPreviousIncarnationReplayed(t *testing.T) {
	empty := WireWindow{Site: SparkplugWake, Complete: true}
	old := fixtureBinding
	old.Incarnation = "life-1"
	current := Snapshot{Tenant: "east", Gates: []Gate{{Binding: fixtureBinding, Sequence: 1, State: "OPEN"}}}
	refused := Refusal{Target: "current-cd-uid", Answer: "STALE_BINDING"}
	require.NoError(t, JudgeReplay(SparkplugWake, empty, current, current, old, fixtureBinding, refused, refused))

	replayed := current
	replayed.CDReceipts = []Receipt{{Binding: old, Ref: "old-r8", Phase: "HANDED_OFF", Hash: "sha256:08"}}
	require.ErrorContains(t, JudgeReplay(SparkplugWake, empty, current, replayed, old, fixtureBinding, refused, refused), "durable decisions")
	onWire := WireWindow{Site: SparkplugWake, Complete: true, Frames: []Frame{Fingerprint("spBv1.0/test/DCMD/edge/pump", 0, []byte{3})}}
	require.ErrorContains(t, JudgeReplay(SparkplugWake, onWire, current, current, old, fixtureBinding, refused, refused), "wire transcript")
	require.ErrorContains(t, JudgeReplay(SparkplugWake, empty, current, current, old, fixtureBinding, refused,
		Refusal{Target: refused.Target, Answer: "OK"}), "stale-binding refusal")
	require.NoError(t, JudgeReplay(SparkplugWake, empty, current, current, old, fixtureBinding, refused, refused))
}

func TestGateReopenedBeforeDMDecision(t *testing.T) {
	sealed := Gate{Binding: fixtureBinding, Sequence: 11, State: "DRAINED", Intent: "hold-1", Floor: 14, Coverage: 5}
	intent := Intent{Binding: fixtureBinding, ID: "hold-1", State: "PENDING", Sequence: 11}
	pending := Snapshot{Tenant: "east", Gates: []Gate{sealed}, Intents: []Intent{intent}}
	open := Gate{Binding: fixtureBinding, Sequence: 12, State: "OPEN", Decision: "sha256:15", Floor: 15, Coverage: 6}
	decision := Intent{Binding: fixtureBinding, ID: "hold-1", State: "COMMITTED", Sequence: 11,
		Decision: "sha256:15", Floor: 15, Coverage: 6}
	terminal := Snapshot{Tenant: "east", Gates: []Gate{open}, Intents: []Intent{decision}}
	require.NoError(t, JudgeReopen(fixtureBinding, "hold-1", pending, terminal))

	early := sealed
	early.State = "OPEN"
	planted := pending
	planted.Gates = []Gate{early}
	require.ErrorContains(t, JudgeReopen(fixtureBinding, "hold-1", planted, terminal), "before DM decision")
	require.ErrorContains(t, JudgeReopen(fixtureBinding, "hold-1", pending, pending), "terminal DM decision")
	require.NoError(t, JudgeReopen(fixtureBinding, "hold-1", pending, terminal))

	decision.State = "CANCELLED"
	terminal.Intents[0] = decision
	require.NoError(t, JudgeReopen(fixtureBinding, "hold-1", pending, terminal))
}
