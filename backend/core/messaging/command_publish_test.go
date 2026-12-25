// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"sync"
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
	outcome, receipt, err := publish(time.Now().Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, handoff.ConfirmedHandoff, outcome)
	require.NotEqual(t, handoff.Digest{}, receipt)
	_, _, err = publish(time.Now().Add(time.Second))
	require.Error(t, err)
	info, err := nmgr.js.StreamInfo(StreamName(nmgr.Microservice.InstanceId, streams.DeviceCommands))
	require.NoError(t, err)
	require.EqualValues(t, 1, info.State.Msgs)
}

// The callback is handed an absolute start deadline. A sender that pauses
// after it was granted finds that instant passed and starts nothing; the same
// pause with a deadline taken afresh after it does publish, which is what a
// re-based duration used to allow.
func TestGuardedCommandPublishRefusesAPassedStartDeadline(t *testing.T) {
	const pause = 150 * time.Millisecond
	for _, tc := range []struct {
		name  string
		fresh bool
		sent  uint64
	}{
		{name: "granted deadline passed during the pause"},
		{name: "control: a deadline taken after the pause", fresh: true, sent: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nmgr, writer, _, _ := guardedCommandWriter(t)
			ctx := core.WithTenant(t.Context(), "acme")
			_, publish, err := writer.PrepareDeviceSend(ctx, "pump", Message{Value: []byte("command")})
			require.NoError(t, err)
			// Granted one pause ago with half a pause to start: the sender was
			// paused between its grant and the wire for longer than its budget.
			startBy := time.Now().Add(-pause).Add(pause / 2)
			if tc.fresh {
				startBy = time.Now().Add(pause / 2) // re-based after the pause
			}
			outcome, receipt, err := publish(startBy)
			info, ierr := nmgr.js.StreamInfo(StreamName(nmgr.Microservice.InstanceId, streams.DeviceCommands))
			require.NoError(t, ierr)
			require.Equal(t, tc.sent, info.State.Msgs)
			if tc.fresh {
				require.NoError(t, err)
				require.Equal(t, handoff.ConfirmedHandoff, outcome)
				return
			}
			require.Error(t, err)
			require.Equal(t, handoff.DefinitiveNoSend, outcome, "nothing started, so nothing can have been sent")
			require.NotEqual(t, handoff.Digest{}, receipt)
		})
	}
}

func TestGuardedCommandPublishRequiresNoReconnectBuffer(t *testing.T) {
	nmgr := startedManager(t, startEmbeddedServer(t), "guarded-command-legacy", nil)
	t.Cleanup(func() { _ = nmgr.Stop(context.Background()) })
	w, err := nmgr.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	w.(*natsWriter).device = &deviceLink{nc: nmgr.Conn()}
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
				outcome, _, err := publish(time.Now().Add(time.Second))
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
	nmgr.RecordMaxDeliveries(recordNothing)
	require.NoError(t, nmgr.Initialize(t.Context()))
	require.NoError(t, nmgr.Start(t.Context()))
	t.Cleanup(func() { _ = nmgr.Stop(context.Background()) })
	w, err := nmgr.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	awaitDeviceConn(t, w)
	return nmgr, w.(CommandSendWriter), nmgr.Conn(), DeviceScopedSubject(nmgr.Microservice.InstanceId, "acme", streams.DeviceCommands, "pump")
}

// The socket drops between the guarded sender's connected check and
// RequestMsgWithContext. A local refusal has the same proof as a preflight
// refusal, even though the guarded callback was already entered.
func TestGuardedCommandRefusedDuringReconnect(t *testing.T) {
	_, w, proxy, _ := publisherBehindProxy(t, "command-delivery", streams.DeviceCommands)
	conn := DevicePublishBarrier(w).conn
	ctx := beforeDeadline{orderedCtx(), sync.OnceFunc(func() {
		proxy.cut()
		require.Eventually(t, conn.IsReconnecting, time.Second, time.Millisecond)
	})}
	_, send, err := w.(CommandSendWriter).PrepareDeviceSend(ctx, "pump", Message{Value: []byte("command")})
	require.NoError(t, err)
	outcome, receipt, err := send(time.Now().Add(3 * time.Second))
	require.ErrorIs(t, err, ErrDevicePublishUnavailable)
	require.Equal(t, handoff.DefinitiveNoSend, outcome)
	require.NotZero(t, receipt)
}
