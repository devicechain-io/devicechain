// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func projectionPurgeRig(t *testing.T, instance string) (*nats.Conn, nats.JetStreamContext, ProjectionFeed, []ProjectionFeed) {
	t.Helper()
	nc, js := purgeRig(t)
	sources, buckets := ProjectionFeeds(instance, nil)
	source := sources[0]
	_, err := js.AddStream(&nats.StreamConfig{Name: source.Stream, Subjects: []string{source.Filter}, MaxAge: time.Hour})
	require.NoError(t, err)
	require.NoError(t, ProvisionProjectionFeeds(t.Context(), js, sources, buckets, 1<<20, 1))
	return nc, js, source, buckets
}

func TestProjectionPurgeCompactsEvidenceForManyInterleavedEvents(t *testing.T) {
	nc, js, source, _ := projectionPurgeRig(t, "inst")
	t.Setenv(EnvProjectionFeeds, "true")
	ctx := t.Context()
	victim := strings.Replace(source.Filter, ".*.", ".victim.", 1)
	bystander := strings.Replace(source.Filter, ".*.", ".bystander.", 1)
	const events = 2050
	for range events {
		_, err := js.Publish(victim, nil)
		require.NoError(t, err)
		_, err = js.Publish(bystander, nil)
		require.NoError(t, err)
	}
	res, err := PurgeTenant(ctx, nc, "inst", "victim", nil)
	require.NoError(t, err)
	require.EqualValues(t, events, res.PerStream[source.Stream])
	ledger, _ := ProjectionPurgeLedger("inst")
	proof, err := js.StreamInfo(ledger)
	require.NoError(t, err)
	require.Less(t, proof.State.Msgs, uint64(events/8))
	info, err := js.StreamInfo(source.Stream)
	require.NoError(t, err)
	require.EqualValues(t, events, info.State.Msgs)
	require.NoError(t, js.DeleteMsg(source.Stream, 2))
	for seq, want := range map[uint64]bool{1: true, 2: false, 2*events - 1: true} {
		proven, err := ProjectionSourcePurged(ctx, js, source, info.Created, seq)
		require.NoError(t, err)
		require.Equal(t, want, proven, "sequence %d", seq)
	}
}

func TestProjectionPurgeRecoversWhenBrokerAppliedAnUnconfirmedPurge(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "batch proof"
		if legacy {
			name = "legacy pending proof"
		}
		t.Run(name, func(t *testing.T) { testUnconfirmedProjectionPurge(t, legacy) })
	}
}

func testUnconfirmedProjectionPurge(t *testing.T, legacy bool) {
	t.Helper()
	nc, js, source, _ := projectionPurgeRig(t, "inst")
	t.Setenv(EnvProjectionFeeds, "true")
	ctx := t.Context()
	subject := strings.Replace(source.Filter, ".*.", ".victim.", 1)
	first, err := js.Publish(subject, nil)
	require.NoError(t, err)
	_, err = js.Publish(subject, nil)
	require.NoError(t, err)
	info, err := js.StreamInfo(source.Stream)
	require.NoError(t, err)
	if legacy {
		ledger, pending := projectionPurgeLocation(source, info.Created, first.Sequence)
		record := projectionPurgeRecord{Tenant: "victim", First: first.Sequence, Last: first.Sequence}
		data, err := json.Marshal(record)
		require.NoError(t, err)
		_, err = js.Publish(pending, data, nats.ExpectStream(ledger))
		require.NoError(t, err)
	} else {
		require.NoError(t, saveProjectionProof(ctx, js, source, info.Created, []uint64{first.Sequence}))
	}
	proven, err := ProjectionSourcePurged(ctx, js, source, info.Created, first.Sequence)
	require.NoError(t, err)
	require.False(t, proven, "an intent cannot excuse skipping work that is still present")
	removed, err := purgeSubjectBefore(ctx, nc, source.Stream, subject, first.Sequence+1)
	require.NoError(t, err)
	require.EqualValues(t, 1, removed)
	// The broker applied the purge, but the purger crashed before recording its reply.
	_, err = PurgeTenant(ctx, nc, "inst", "victim", nil)
	require.NoError(t, err)
	proven, err = ProjectionSourcePurged(ctx, js, source, info.Created, first.Sequence)
	require.NoError(t, err)
	require.True(t, proven)
}

func TestProjectionPurgeUsesBrokerTopologyWithoutPodEnvironment(t *testing.T) {
	nc, js, source, buckets := projectionPurgeRig(t, "inst")
	t.Setenv(EnvProjectionFeeds, "")
	ctx := t.Context()
	for _, feed := range append([]ProjectionFeed{source}, buckets...) {
		for _, tenant := range []string{"victim", "bystander"} {
			_, err := js.Publish(strings.Replace(feed.Filter, ".*.", "."+tenant+".", 1), nil)
			require.NoError(t, err)
		}
	}
	res, err := PurgeTenant(ctx, nc, "inst", "victim", nil)
	require.NoError(t, err)
	require.Len(t, res.PerStream, len(buckets)+1)
	info, err := js.StreamInfo(source.Stream)
	require.NoError(t, err)
	proven, err := ProjectionSourcePurged(ctx, js, source, info.Created, 1)
	require.NoError(t, err)
	require.True(t, proven)
}
