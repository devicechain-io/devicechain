// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package brokerstreams

import (
	"context"
	"testing"
	"time"

	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func jetStream(t *testing.T) nats.JetStreamContext {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(15*time.Second), "embedded nats server not ready")
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	return js
}

// The generation is the broker's: deleting and creating a stream again, the way the broker
// administrator's retention migration does without telling anyone, gives it a new one, and the
// same stream read twice gives the same one.
func TestStreamGenerationIsAssignedByTheBroker(t *testing.T) {
	js := jetStream(t)
	streams, err := New(js)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	config := &nats.StreamConfig{Name: "dc-capture", Subjects: []string{"capture.>"}}
	_, err = js.AddStream(config)
	require.NoError(t, err)
	for range 3 {
		_, err = js.Publish("capture.device", []byte("reading"))
		require.NoError(t, err)
	}

	first, err := streams.StreamIdentity(ctx, "dc-capture")
	require.NoError(t, err)
	require.Positive(t, first.Generation)
	require.EqualValues(t, 3, first.LastSequence)
	again, err := streams.StreamIdentity(ctx, "dc-capture")
	require.NoError(t, err)
	require.Equal(t, first, again, "an unchanged stream keeps its generation")

	require.NoError(t, js.DeleteStream("dc-capture"))
	_, err = streams.StreamIdentity(ctx, "dc-capture")
	require.ErrorIs(t, err, rc.ErrStreamGone)
	// Recreated with a first sequence past the old one, as the retention migration does: only the
	// generation tells the two apart.
	config.FirstSeq = 1_000_000
	_, err = js.AddStream(config)
	require.NoError(t, err)
	recreated, err := streams.StreamIdentity(ctx, "dc-capture")
	require.NoError(t, err)
	require.NotEqual(t, first.Generation, recreated.Generation)
	require.Greater(t, recreated.LastSequence, first.LastSequence)

	_, err = streams.StreamIdentity(ctx, "not a stream")
	require.ErrorIs(t, err, rc.ErrInvalidRoute)
	_, err = New(nil)
	require.Error(t, err)
}

func TestGenerationOfRefusesATimeWithNoGeneration(t *testing.T) {
	require.Zero(t, rc.GenerationOf(time.Time{}))
	require.Zero(t, rc.GenerationOf(time.Unix(0, 0)))
	at := time.Date(2026, 12, 9, 12, 0, 0, 1, time.UTC)
	require.Equal(t, at.UnixNano(), rc.GenerationOf(at))
}
