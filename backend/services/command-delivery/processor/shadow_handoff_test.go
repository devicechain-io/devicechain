// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

type pausedShadow struct {
	*model.Api
	afterCheck func()
}

func (p pausedShadow) CheckDispatchHandoff(ctx context.Context, cmd *model.Command, nonce string) error {
	if err := p.Api.CheckDispatchHandoff(ctx, cmd, nonce); err != nil {
		return err
	}
	p.afterCheck()
	return nil
}

func TestShadowPublishDrain(t *testing.T) {
	api := realApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TABLE command_dispatch_gates (tenant_id text, state text)").Error)
	require.NoError(t, db.Exec("CREATE TABLE command_dispatch_reservations (tenant_id text, state text)").Error)
	expiry := time.Now().Add(time.Hour)
	at := expiry.Format(time.RFC3339)
	cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "late", DeviceToken: "dev-one", Name: "reboot", ExpiresAt: &at})
	require.NoError(t, err)
	writer := &recordingWriter{}
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	checked, resume := make(chan struct{}), make(chan struct{})
	paused := pausedShadow{api, func() {
		close(checked)
		<-resume
	}}
	done := make(chan error, 1)
	go func() {
		done <- procWith(paused, writer).deliverCommand(ctx, cmd, pathSweep, routingOf(true, "mqtt1"))
	}()
	func() {
		defer close(resume)
		select {
		case <-checked:
		case err := <-done:
			t.Fatalf("sender exited before handoff check: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("handoff check never completed")
		}
		require.Zero(t, writer.count())
		require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
		n, _, err := api.ExpireStale(ctx, expiry.Add(time.Minute))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		require.ErrorContains(t, api.StopShadowSends(ctx), "unresolved SHADOW", "local drain passed before publish")
		_, clear, err := api.CommandGrantsClear(ctx, stamp)
		require.ErrorContains(t, err, "unresolved SHADOW")
		require.False(t, clear, "drain passed before publish")
	}()
	require.NoError(t, <-done)
	require.Equal(t, 1, writer.count())
	require.NoError(t, api.StopShadowSends(ctx))
	_, clear, err := api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.True(t, clear)
}

func TestShadowReconnectBufferBlocksDrain(t *testing.T) {
	const instance = "shadow"
	store := dctest.JetStreamStoreDir(t)
	start := func(port int) *natsserver.Server {
		srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: port, JetStream: true, StoreDir: store})
		require.NoError(t, err)
		go srv.Start()
		t.Cleanup(srv.Shutdown)
		require.True(t, srv.ReadyForConnections(10*time.Second))
		return srv
	}
	srv := start(-1)
	port := srv.Addr().(*net.TCPAddr).Port
	manager := killManager(t, instance, "127.0.0.1", uint32(port))
	writer, err := manager.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	conn := manager.Conn()
	api := realApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TABLE command_dispatch_gates (tenant_id text, state text)").Error)
	require.NoError(t, db.Exec("CREATE TABLE command_dispatch_reservations (tenant_id text, state text)").Error)
	cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "buffered", DeviceToken: "dev-one", Name: "reboot"})
	require.NoError(t, err)
	srv.Shutdown()
	srv.WaitForShutdown()
	require.Eventually(t, conn.IsReconnecting, 5*time.Second, 10*time.Millisecond)
	err = procWith(api, writer).deliverCommand(ctx, cmd, pathSweep, routingOf(true, "mqtt1"))
	require.ErrorIs(t, err, nats.ErrTimeout)
	buffered, err := conn.Buffered()
	require.NoError(t, err)
	require.Positive(t, buffered)
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	require.ErrorContains(t, api.StopShadowSends(ctx), "unresolved SHADOW", "attested zero with a buffered publish")
	_, clear, err := api.CommandGrantsClear(ctx, stamp)
	require.ErrorContains(t, err, "unresolved SHADOW")
	require.False(t, clear)

	start(port)
	require.Eventually(t, conn.IsConnected, 15*time.Second, 10*time.Millisecond)
	require.NoError(t, api.StopShadowSends(ctx))
	_, clear, err = api.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.True(t, clear)
	js, err := conn.JetStream()
	require.NoError(t, err)
	subject := messaging.DeviceScopedSubject(instance, "acme", streams.DeviceCommands, cmd.DeviceToken)
	msg, err := js.GetLastMsg(messaging.StreamName(instance, streams.DeviceCommands), subject)
	require.NoError(t, err)
	require.Contains(t, string(msg.Data), cmd.Token, "the timed-out publish must still reach the broker")
}

func TestShadowRecreatedTenantPublishesOnFirstDispatch(t *testing.T) {
	api := realApi(t)
	ctx := core.WithTenant(t.Context(), "acme")
	_, leave, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	leave()
	require.NoError(t, api.RDB.DB(ctx).Exec("DELETE FROM command_shadow_boots WHERE tenant_id = ?", "acme").Error)
	cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "new", DeviceToken: "dev-one", Name: "reboot"})
	require.NoError(t, err)
	writer := &recordingWriter{}
	require.NoError(t, procWith(api, writer).deliverCommand(ctx, cmd, pathNudge, routing{}))
	require.Equal(t, 1, writer.count())
	// The claim itself requires the registration, so this send is accounted for.
	var boots int64
	require.NoError(t, api.RDB.DB(ctx).Raw("SELECT count(*) FROM command_shadow_boots WHERE tenant_id = ?", "acme").Row().Scan(&boots))
	require.EqualValues(t, 1, boots)
}

// Measure the winning claim (including the reset) and the losing replica
// repeatedly observing the winner's SENT row, without broker latency.
func BenchmarkShadowClaim(b *testing.B) {
	b.Run("uncontended", func(b *testing.B) { benchmarkShadowClaim(b, true) })
	b.Run("contended", func(b *testing.B) { benchmarkShadowClaim(b, false) })
}

func benchmarkShadowClaim(b *testing.B, win bool) {
	api := realApi(b)
	ctx := core.WithTenant(b.Context(), "acme")
	db := api.RDB.DB(ctx)
	cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "bench", DeviceToken: "dev-one", Name: "reboot"})
	require.NoError(b, err)
	if !win {
		_, won, err := model.NewApi(api.RDB).MarkSent(ctx, cmd.ID)
		require.NoError(b, err)
		require.True(b, won)
	}
	b.ReportAllocs()
	for b.Loop() {
		claim, leave, err := api.EnterShadowSend(ctx)
		if err != nil {
			b.Fatal(err)
		}
		_, won, err := api.MarkSent(claim, cmd.ID)
		leave()
		if err != nil || won != win {
			b.Fatalf("won=%t, err=%v", won, err)
		}
		if win {
			if err := db.Exec("UPDATE commands SET status = ? WHERE id = ?", model.CommandQueued.String(), cmd.ID).Error; err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkShadowMQTT(b *testing.B) {
	api := realApi(b)
	ctx := core.WithTenant(b.Context(), "acme")
	db := api.RDB.DB(ctx)
	cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "bench", DeviceToken: "dev-one", Name: "reboot"})
	require.NoError(b, err)
	writer := &recordingWriter{}
	proc := procWith(api, writer)
	route := routingOf(true, "mqtt1")
	for b.Loop() {
		if err := proc.deliverCommand(ctx, cmd, pathSweep, route); err != nil {
			b.Fatal(err)
		}
		if len(writer.messages) != 1 {
			b.Fatal("missing publish")
		}
		writer.messages, writer.devices = writer.messages[:0], writer.devices[:0]
		if err := db.Exec("UPDATE commands SET status = ? WHERE id = ?", model.CommandQueued.String(), cmd.ID).Error; err != nil {
			b.Fatal(err)
		}
	}
}

type shadowWire struct {
	recordingWriter
	during func()
}

func (w *shadowWire) WriteToDevice(ctx context.Context, device string, msgs ...messaging.Message) error {
	w.during()
	return w.recordingWriter.WriteToDevice(ctx, device, msgs...)
}

func TestShadowWireExit(t *testing.T) {
	for _, outcome := range []string{"cancel", "panic", "failed publish", "lost claim", "handoff refused", "marshal failure"} {
		t.Run(outcome, func(t *testing.T) {
			api := realApi(t)
			ctx := core.WithTenant(t.Context(), "acme")
			run, cancel := context.WithCancel(ctx)
			defer cancel()
			cmd, err := api.CreateCommand(ctx, &model.CommandCreateRequest{Token: "wire", DeviceToken: "dev-one", Name: "reboot"})
			require.NoError(t, err)
			called := false
			w := &shadowWire{during: func() {
				called = true
				cancel()
				require.ErrorContains(t, api.StopShadowSends(ctx), "unresolved SHADOW")
				if outcome == "panic" {
					panic("wire panic")
				}
			}}
			proc := procWith(api, w)
			switch outcome {
			case "lost claim":
				cmd.ID++
			case "handoff refused":
				proc.Api = fencedHandoff{api}
			case "failed publish":
				w.err = context.DeadlineExceeded
			case "marshal failure":
				bad := datatypes.JSON("{")
				cmd.Payload = &bad
			}
			send := func() error { return proc.deliverCommand(run, cmd, pathNudge, routing{}) }
			switch outcome {
			case "panic":
				require.PanicsWithValue(t, "wire panic", func() { _ = send() })
			case "cancel", "lost claim":
				require.NoError(t, send())
			default:
				require.Error(t, send())
			}
			require.Equal(t, outcome == "cancel" || outcome == "panic" || outcome == "failed publish", called)
			if outcome == "panic" || outcome == "failed publish" {
				require.ErrorContains(t, api.StopShadowSends(ctx), "unresolved SHADOW", "writer cannot prove flush")
				return
			}
			require.NoError(t, api.StopShadowSends(ctx))
		})
	}
}
