// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package natsauth_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
)

// The shared service login can read ordinary streams. Preview queues have a narrower grant.
func TestTheSharedLoginCannotReadAQueuedPreviewUplink(t *testing.T) {
	b := permtest.Start(t, respInstance, permtest.WithoutReconcile(), permtest.WithOpenUser(), permtest.WithMQTT5Preview(true))
	open := b.ConnectOpen(t)
	ojs, err := open.JetStream()
	require.NoError(t, err)
	require.NoError(t, messaging.EnsureMQTT5Queues(t.Context(), ojs, respInstance,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}))
	target, ok := messaging.MQTT5QueueFor(respInstance, messaging.DeviceEventsSubject(respInstance, "acme", "sensor-1"), false)
	require.True(t, ok)
	queue, err := ojs.StreamInfo(target.Stream)
	require.NoError(t, err)
	cfg := queue.Config
	cfg.AllowDirect = true
	_, err = ojs.UpdateStream(&cfg)
	require.NoError(t, err)
	listener := b.Connect(t, messaging.MQTT5FrontendPrincipal)
	listenerJS, err := listener.JetStream()
	require.NoError(t, err)
	_, err = listenerJS.Publish(target.Subject, []byte("acme's payload"))
	require.NoError(t, err)
	_, err = ojs.AddStream(&nats.StreamConfig{Name: "control", Subjects: []string{"control.read"}, AllowDirect: true})
	require.NoError(t, err)
	_, err = ojs.Publish("control.read", []byte("readable"))
	require.NoError(t, err)

	shared, err := nats.Connect(fmt.Sprintf("nats://%s:%d", b.Host, b.Port),
		nats.UserInfo(natsauth.ServiceUser, permtest.Password(natsauth.ServiceUser)))
	require.NoError(t, err)
	t.Cleanup(shared.Close)
	js, err := shared.JetStream(nats.MaxWait(time.Second))
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		get  func(nats.JetStreamContext, string, string) (*nats.RawStreamMsg, error)
	}{
		{"message get", func(js nats.JetStreamContext, stream, _ string) (*nats.RawStreamMsg, error) {
			return js.GetMsg(stream, 1)
		}},
		{"direct get by sequence", func(js nats.JetStreamContext, stream, _ string) (*nats.RawStreamMsg, error) {
			return js.GetMsg(stream, 1, nats.DirectGet())
		}},
		{"direct get by subject", func(js nats.JetStreamContext, stream, subject string) (*nats.RawStreamMsg, error) {
			return js.GetLastMsg(stream, subject, nats.DirectGet())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, err := tc.get(js, "control", "control.read")
			require.NoError(t, err)
			require.Equal(t, "readable", string(control.Data))

			queued, err := tc.get(ojs, target.Stream, target.Subject)
			require.NoError(t, err)
			require.Equal(t, "acme's payload", string(queued.Data))

			_, err = tc.get(js, target.Stream, target.Subject)
			require.Error(t, err, "the shared login read a queued uplink")
		})
	}
}

// An older device-management pod must be able to request a kick during the Preview rollout.
func TestTheLegacySessionKickSubjectStaysOpenToItsRequester(t *testing.T) {
	b := permtest.Start(t, respInstance, permtest.WithoutReconcile(), permtest.WithMQTT5Preview(true))
	subject := messaging.SessionKickSubject(respInstance)
	responder := b.Connect(t, "event-sources")
	_, err := messaging.SubscribeSynced(responder, subject, func(msg *nats.Msg) {
		_ = msg.Respond([]byte("ok"))
	})
	require.NoError(t, err)
	shared, err := nats.Connect(fmt.Sprintf("nats://%s:%d", b.Host, b.Port),
		nats.UserInfo(natsauth.ServiceUser, permtest.Password(natsauth.ServiceUser)))
	require.NoError(t, err)
	t.Cleanup(shared.Close)
	for _, requester := range []*nats.Conn{b.Connect(t, "device-management"), shared} {
		reply, err := requester.Request(subject, []byte("{}"), time.Second)
		require.NoError(t, err, "a legacy kick request must reach its responder")
		require.Equal(t, "ok", string(reply.Data))
	}
	b.RequireNoViolations(t)

	other := b.Connect(t, "event-management")
	require.NoError(t, other.Publish(subject, nil))
	require.NoError(t, other.Flush())
	require.Eventually(t, func() bool { return len(b.Violations()) == 1 }, 2*time.Second, 20*time.Millisecond,
		"no other login may request a kick")
}

func TestOnlyTheBrokerAdminCanManageStreamsOnTheSharedLoginRolloutPath(t *testing.T) {
	b := permtest.Start(t, respInstance, permtest.WithoutReconcile(), permtest.WithOpenUser(), permtest.WithMQTT5Preview(true))
	shared, err := nats.Connect(fmt.Sprintf("nats://%s:%d", b.Host, b.Port),
		nats.UserInfo(natsauth.ServiceUser, permtest.Password(natsauth.ServiceUser)))
	require.NoError(t, err)
	t.Cleanup(shared.Close)
	// Stream configuration can introduce mirrors or sources. The denial must apply to
	// every destination name, before JetStream can inspect the configuration.
	js, err := shared.JetStream(nats.MaxWait(time.Second))
	require.NoError(t, err)
	admin, err := b.ConnectOpen(t).JetStream()
	require.NoError(t, err)
	cfg := &nats.StreamConfig{Name: "control", Subjects: []string{"control.write"}}
	_, err = js.AddStream(cfg)
	require.Error(t, err, "the shared login cannot create any stream")
	_, err = admin.AddStream(cfg)
	require.NoError(t, err)
	cfg.MaxBytes = 1 << 20
	_, err = js.UpdateStream(cfg)
	require.Error(t, err, "the shared login cannot update any stream")
	_, err = admin.UpdateStream(cfg)
	require.NoError(t, err)
}
