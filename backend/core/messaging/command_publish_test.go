// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestGuardedCommandPublishConfirmsPubAck(t *testing.T) {
	nmgr, writer, _, _ := guardedCommandWriter(t)
	ctx := core.WithTenant(t.Context(), "acme")
	digest, publish, err := writer.PrepareDeviceSend(ctx, "pump", Message{Value: []byte("command")})
	require.NoError(t, err)
	require.NotEqual(t, handoff.Digest{}, digest)
	outcome, receipt, err := publish(time.Second)
	require.NoError(t, err)
	require.Equal(t, handoff.ConfirmedHandoff, outcome)
	require.NotEqual(t, handoff.Digest{}, receipt)
	_, _, err = publish(time.Second)
	require.Error(t, err)
	info, err := nmgr.js.StreamInfo(StreamName(nmgr.Microservice.InstanceId, streams.DeviceCommands))
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
}

func TestGuardedCommandPublishRequiresNoReconnectBuffer(t *testing.T) {
	nmgr := startedManager(t, startEmbeddedServer(t), "guarded-command-legacy", nil)
	t.Cleanup(func() { _ = nmgr.Stop(context.Background()) })
	w, err := nmgr.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	_, _, err = w.(CommandSendWriter).PrepareDeviceSend(core.WithTenant(t.Context(), "acme"), "pump", Message{})
	require.ErrorContains(t, err, "without a reconnect buffer")
}

func TestGuardedCommandPublishDoesNotResend(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
	}{
		{name: "lost PubAck"},
		{name: "duplicate in process", reply: `{"error":{"code":409,"err_code":10158,"description":"duplicate message id is in process"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nmgr, writer, observer, subject := guardedCommandWriter(t)
			require.NoError(t, nmgr.js.DeleteStream(StreamName(nmgr.Microservice.InstanceId, streams.DeviceCommands)))
			sub, err := observer.SubscribeSync(subject)
			require.NoError(t, err)
			require.NoError(t, observer.FlushTimeout(time.Second))
			ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "acme"), 500*time.Millisecond)
			defer cancel()
			_, publish, err := writer.PrepareDeviceSend(ctx, "pump", Message{Value: []byte("command")})
			require.NoError(t, err)

			type result struct {
				outcome handoff.Outcome
				err     error
			}
			done := make(chan result, 1)
			go func() {
				outcome, _, err := publish(time.Second)
				done <- result{outcome, err}
			}()
			first, err := sub.NextMsg(time.Second)
			require.NoError(t, err)
			require.Equal(t, "command", string(first.Data))
			if tc.reply != "" {
				require.NoError(t, first.Respond([]byte(tc.reply)))
			}
			select {
			case got := <-done:
				require.Error(t, got.err)
				require.Equal(t, handoff.Indeterminate, got.outcome)
			case <-time.After(2 * time.Second):
				t.Fatal("guarded publish did not return")
			}
			_, err = sub.NextMsg(30 * time.Millisecond)
			require.ErrorIs(t, err, nats.ErrTimeout, "guarded publish produced a second broker request")
		})
	}
}

func guardedCommandWriter(t *testing.T) (*NatsManager, CommandSendWriter, *nats.Conn, string) {
	t.Helper()
	srv := startEmbeddedServer(t)
	nmgr := NewNatsManager(testMicroservice(t, srv, uniqueArea("guarded-command")), core.NewNoOpLifecycleCallbacks(),
		func(*NatsManager) error { return nil })
	nmgr.noReconnectBuffer = true
	nmgr.RecordMaxDeliveries(recordNothing)
	require.NoError(t, nmgr.Initialize(t.Context()))
	require.NoError(t, nmgr.Start(t.Context()))
	t.Cleanup(func() { _ = nmgr.Stop(context.Background()) })
	w, err := nmgr.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	return nmgr, w.(CommandSendWriter), nmgr.Conn(), DeviceScopedSubject(nmgr.Microservice.InstanceId, "acme", streams.DeviceCommands, "pump")
}
