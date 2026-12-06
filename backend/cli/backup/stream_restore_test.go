// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"io"
	"math/rand/v2"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func restoreTestBroker(t *testing.T, nodes int, configure ...func(*server.Options)) *nats.Conn {
	t.Helper()
	var s *server.Server
	if nodes > 1 {
		s = dctest.StartJetStreamCluster(t, nodes)[0]
	} else {
		var err error
		opts := &server.Options{
			Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
			JetStream: true, StoreDir: t.TempDir(),
		}
		for _, set := range configure {
			set(opts)
		}
		s, err = server.NewServer(opts)
		require.NoError(t, err)
		go s.Start()
		t.Cleanup(func() { s.Shutdown(); s.WaitForShutdown() })
		require.True(t, s.ReadyForConnections(5*time.Second))
	}
	nc, err := nats.Connect(s.ClientURL(), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	return nc
}

func restoreStreamBundle(ctx context.Context, nc *nats.Conn, name string, src io.ReaderAt, size int64) error {
	bundle, err := prepareStreamBundle(ctx, name, src, size)
	if err != nil {
		return err
	}
	return bundle.restore(ctx, nc, name)
}

func TestNativeStreamRestoreRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes int
	}{{"standalone", 1}, {"clustered", 3}} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := restoreTestBroker(t, tc.nodes), restoreTestBroker(t, tc.nodes)
			js, err := source.JetStream(nats.MaxWait(10 * time.Second))
			require.NoError(t, err)
			restored, err := target.JetStream(nats.MaxWait(10 * time.Second))
			require.NoError(t, err)
			_, err = js.AddStream(&nats.StreamConfig{Name: "events", Subjects: []string{"event.>"}, Replicas: tc.nodes})
			require.NoError(t, err)
			payload := make([]byte, 256<<10)
			random := rand.New(rand.NewPCG(5, 13))
			for i := range payload {
				payload[i] = byte(random.Uint32())
			}
			for range 4 {
				msg := &nats.Msg{Subject: "event.tenant", Header: nats.Header{"Origin": {"source"}}, Data: payload}
				_, err := js.PublishMsg(msg)
				require.NoError(t, err)
			}
			sub, err := js.PullSubscribe("event.tenant", "worker", nats.BindStream("events"))
			require.NoError(t, err)
			// A clustered consumer is created before its leader is elected, and a
			// fetch sent in that window gets "no responders". That is the broker
			// still settling, not a failure: retry until the leader answers.
			var msgs []*nats.Msg
			require.Eventually(t, func() bool {
				msgs, err = sub.Fetch(1, nats.MaxWait(5*time.Second))
				return err == nil
			}, 30*time.Second, 100*time.Millisecond, "the clustered consumer never answered a fetch")
			require.NoError(t, msgs[0].AckSync())
			require.NoError(t, js.DeleteMsg("events", 2))
			require.NoError(t, js.DeleteMsg("events", 4))
			archived, err := js.GetMsg("events", 3)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			var bundle bytes.Buffer
			require.NoError(t, streamBundle(ctx, source, "events", &bundle))
			require.NoError(t, restoreStreamBundle(ctx, target, "events", bytes.NewReader(bundle.Bytes()), int64(bundle.Len())))
			info, err := restored.StreamInfo("events")
			require.NoError(t, err)
			require.Equal(t, tc.nodes, info.Config.Replicas)
			require.Equal(t, uint64(1), info.State.FirstSeq)
			require.Equal(t, uint64(4), info.State.LastSeq)
			require.Equal(t, uint64(2), info.State.Msgs)
			got, err := restored.GetMsg("events", 3)
			require.NoError(t, err)
			require.Equal(t, archived, got)
			_, err = restored.GetMsg("events", 2)
			require.ErrorIs(t, err, nats.ErrMsgNotFound)
			consumer, err := restored.ConsumerInfo("events", "worker")
			require.NoError(t, err)
			require.Equal(t, "event.tenant", consumer.Config.FilterSubject)
			require.Equal(t, uint64(1), consumer.AckFloor.Stream)
			require.Equal(t, uint64(1), consumer.AckFloor.Consumer)
			require.Zero(t, consumer.NumAckPending)
			require.Error(t, restoreStreamBundle(ctx, target, "events", bytes.NewReader(bundle.Bytes()), int64(bundle.Len())))
			stillThere, err := restored.GetMsg("events", 3)
			require.NoError(t, err)
			require.Equal(t, got, stillThere)

			_, err = js.AddStream(&nats.StreamConfig{Name: "empty", Subjects: []string{"empty"}, Replicas: tc.nodes})
			require.NoError(t, err)
			_, err = js.Publish("empty", []byte("purged before checkpoint"))
			require.NoError(t, err)
			require.NoError(t, js.PurgeStream("empty"))
			bundle.Reset()
			require.NoError(t, streamBundle(ctx, source, "empty", &bundle))
			require.NoError(t, restoreStreamBundle(ctx, target, "empty", bytes.NewReader(bundle.Bytes()), int64(bundle.Len())))
			info, err = restored.StreamInfo("empty")
			require.NoError(t, err)
			require.Zero(t, info.State.Msgs)
			require.Equal(t, uint64(2), info.State.FirstSeq)
			require.Equal(t, uint64(1), info.State.LastSeq)
			ack, err := restored.Publish("empty", []byte("next message"))
			require.NoError(t, err)
			require.Equal(t, uint64(2), ack.Sequence)
		})
	}
}

func TestNativeStreamRestoreNeverWritten(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes int
	}{{"standalone", 1}, {"clustered", 3}} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := restoreTestBroker(t, tc.nodes), restoreTestBroker(t, tc.nodes)
			js, err := source.JetStream(nats.MaxWait(10 * time.Second))
			require.NoError(t, err)
			restored, err := target.JetStream(nats.MaxWait(10 * time.Second))
			require.NoError(t, err)
			info, err := js.AddStream(&nats.StreamConfig{Name: "unused", Subjects: []string{"unused"}, Replicas: tc.nodes})
			require.NoError(t, err)
			require.Zero(t, info.State.FirstSeq)
			require.Zero(t, info.State.LastSeq)
			require.Zero(t, info.State.Msgs)

			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			var bundle bytes.Buffer
			require.NoError(t, streamBundle(ctx, source, "unused", &bundle))
			restoreErr := restoreStreamBundle(ctx, target, "unused", bytes.NewReader(bundle.Bytes()), int64(bundle.Len()))
			info, err = restored.StreamInfo("unused")
			require.NoError(t, err)
			require.Equal(t, uint64(1), info.State.FirstSeq)
			require.Zero(t, info.State.LastSeq)
			require.Zero(t, info.State.Msgs)
			require.NoError(t, restoreErr)

			// Compare the populated source archive to the same empty target.
			_, err = js.Publish("unused", []byte("must survive"))
			require.NoError(t, err)
			var native bytes.Buffer
			var metadata []byte
			require.NoError(t, snapshot(ctx, source, "unused", &native, &metadata))
			request, err := readRestoreMetadata(bytes.NewReader(metadata), "unused")
			require.NoError(t, err)
			require.Equal(t, uint64(1), request.bounds.messages)
			require.ErrorContains(t, verifyRestoredStream(ctx, target, "unused", request, &native), "archived messages or sequences differ")
		})
	}
}
