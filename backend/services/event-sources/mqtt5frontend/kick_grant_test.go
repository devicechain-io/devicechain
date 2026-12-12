// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/eclipse/paho.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func controlBroker(t *testing.T, deny ...string) *natsserver.Server {
	t.Helper()
	grant, err := natsauth.MQTT5FrontendPermissions(qos1Instance, false)
	require.NoError(t, err)
	allow := slices.DeleteFunc(grant.Subscribe.Allow, func(s string) bool { return slices.Contains(deny, s) })
	broker, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
		Users: []*natsserver.User{
			{Username: "test-admin", Password: "admin"},
			{Username: natsauth.MQTT5FrontendUser, Password: "listener", Permissions: &natsserver.Permissions{
				Publish:   &natsserver.SubjectPermission{Allow: grant.Publish.Allow},
				Subscribe: &natsserver.SubjectPermission{Allow: allow},
			}},
		},
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.WaitForShutdown)
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	admin, err := nats.Connect(broker.ClientURL(), nats.UserInfo("test-admin", "admin"))
	require.NoError(t, err)
	defer admin.Close()
	js, err := admin.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(qos1Instance), TTL: 30 * time.Second})
	require.NoError(t, err)
	return broker
}

func controlListener(t *testing.T, urls string) *Server {
	t.Helper()
	nc, err := nats.Connect(urls, nats.UserInfo(natsauth.MQTT5FrontendUser, "listener"),
		nats.DontRandomize(), nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	cfg := DefaultConfig()
	cfg.Instance = qos1Instance
	srv, err := New(cfg, nc, qos1Auth{Tenant: qos1Tenant})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	return srv
}

func TestSessionControlGrants(t *testing.T) {
	kick := messaging.SessionKickSubject(qos1Instance)
	control := messaging.MQTT5ControlSubject(qos1Instance, "*")
	for name, deny := range map[string][]string{
		"kick": {kick}, "control": {control}, "both": {kick, control}, "full": nil,
	} {
		t.Run(name, func(t *testing.T) {
			srv := controlListener(t, controlBroker(t, deny...).ClientURL())
			sub, err := srv.ServeSessionControl()
			if len(deny) != 0 {
				require.ErrorIs(t, err, nats.ErrPermissionViolation)
				require.Nil(t, sub)
				require.Zero(t, srv.nc.NumSubscriptions(), "both subscriptions must be unwound before returning")
				require.ErrorIs(t, srv.CheckRoute(t.Context(), qos1Probe), nats.ErrPermissionViolation)
				require.False(t, srv.RouteReady())
				return
			}
			require.NoError(t, err)
			require.Equal(t, 2, srv.nc.NumSubscriptions())
			require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
			require.True(t, srv.RouteReady())

			// A different member, another instance and a publish refusal on the
			// actual subject must all leave the listener alone.
			for _, subject := range []string{sub.Subject + "x", messaging.SessionKickSubject(qos1Instance + "x")} {
				srv.nc.ErrorHandler()(srv.nc, nil, subscriptionDenied(subject))
			}
			srv.nc.ErrorHandler()(srv.nc, nil, fmt.Errorf("%w: Permissions Violation for Publish to %q", nats.ErrPermissionViolation, sub.Subject))
			require.True(t, srv.RouteReady())
		})
	}
}

func subscriptionDenied(subject string) error {
	return fmt.Errorf("%w: Permissions Violation for Subscription to %q", nats.ErrPermissionViolation, subject)
}

func TestSessionControlDelayedDenial(t *testing.T) {
	control := messaging.MQTT5ControlSubject(qos1Instance, "")
	srv := controlListener(t, controlBroker(t, control+"*").ClientURL())
	nc := srv.nc
	// Park the actual async dispatcher ahead of the SUB -ERR. Neither the
	// subscription flushes nor a later unrelated -ERR can unblock it.
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		if strings.Contains(err.Error(), "block.dispatcher") {
			close(entered)
			<-release
		}
	})
	require.NoError(t, nc.Publish("block.dispatcher", nil))
	require.NoError(t, nc.Flush())
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatcher did not receive the publish refusal")
	}
	result := make(chan error, 1)
	go func() {
		_, err := srv.ServeSessionControl()
		result <- err
	}()
	require.Eventually(t, func() bool {
		return strings.Contains(nc.LastError().Error(), control)
	}, 5*time.Second, time.Millisecond)
	require.NoError(t, nc.Publish("later.error", nil))
	require.NoError(t, nc.Flush())
	require.ErrorContains(t, nc.LastError(), "later.error")
	select {
	case err := <-result:
		t.Fatalf("startup returned before the queued denial: %v", err)
	default:
	}
	resume()
	select {
	case err := <-result:
		require.ErrorIs(t, err, nats.ErrPermissionViolation)
		require.ErrorContains(t, err, control)
		require.Zero(t, nc.NumSubscriptions())
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not observe the queued denial")
	}
}

func TestControlDeniedOnReconnect(t *testing.T) {
	first := controlBroker(t)
	second := controlBroker(t, messaging.MQTT5ControlSubject(qos1Instance, "*"))
	srv := controlListener(t, first.ClientURL()+","+second.ClientURL())
	nc := srv.nc
	events := make(chan error, 4)
	nc.SetErrorHandler(func(_ *nats.Conn, sub *nats.Subscription, err error) {
		if sub == nil {
			events <- err
		}
	})
	control, err := srv.ServeSessionControl()
	require.NoError(t, err)
	require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	addr := ln.Addr().String()
	socket := qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)

	first.Shutdown()
	nextError := func(want string) {
		t.Helper()
		select {
		case err := <-events:
			require.ErrorIs(t, err, nats.ErrPermissionViolation)
			require.ErrorContains(t, err, want)
		case <-time.After(5 * time.Second):
			t.Fatalf("no nil-subscription callback for %s", want)
		}
	}
	nextError(control.Subject)
	require.True(t, nc.IsConnected())
	require.Nil(t, srv.leaseUntil.Load())
	require.False(t, srv.RouteReady())
	_, err = socket.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)

	// Force LastError and the chained handler past the denial.
	require.NoError(t, nc.Publish("unrelated.error", nil))
	require.NoError(t, nc.Flush())
	nextError("unrelated.error")
	require.ErrorContains(t, nc.LastError(), "unrelated.error")
	before := nc.Stats().OutMsgs
	require.ErrorIs(t, srv.renewServingLease(t.Context()), nats.ErrPermissionViolation)
	require.Equal(t, before, nc.Stats().OutMsgs, "renewal must stop before contacting JetStream")
	require.ErrorIs(t, srv.probeRoute(t.Context(), qos1Probe), nats.ErrPermissionViolation)
	require.False(t, srv.RouteReady())
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackServerUnavailable, 0)
}

// Interpose a denial between a real JetStream operation committing and the
// renewing goroutine receiving its result.
type denyDuringRenewal struct {
	nats.JetStreamContext
	after     string
	deny      func()
	published []string
}

func (j *denyDuringRenewal) GetLastMsg(stream, subject string, opts ...nats.JSOpt) (*nats.RawStreamMsg, error) {
	msg, err := j.JetStreamContext.GetLastMsg(stream, subject, opts...)
	if j.after == "lookup" {
		j.deny()
	}
	return msg, err
}

func (j *denyDuringRenewal) Publish(subject string, data []byte, opts ...nats.PubOpt) (*nats.PubAck, error) {
	j.published = append(j.published, subject)
	ack, err := j.JetStreamContext.Publish(subject, data, opts...)
	if subject == j.after {
		j.deny()
	}
	return ack, err
}

func TestControlDeniedDuringRenewal(t *testing.T) {
	for writes, stage := range []string{"lookup", "owner", "member"} {
		t.Run(stage, func(t *testing.T) {
			srv := controlListener(t, controlBroker(t).ClientURL())
			control, err := srv.ServeSessionControl()
			require.NoError(t, err)
			require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
			require.True(t, srv.RouteReady())
			owner := messaging.MQTT5OwnerSubject(qos1Instance)
			member := messaging.MQTT5MemberSubject(qos1Instance, srv.member)
			js := &denyDuringRenewal{JetStreamContext: srv.js, after: []string{"lookup", owner, member}[writes], deny: func() {
				srv.nc.ErrorHandler()(srv.nc, nil, subscriptionDenied(control.Subject))
				require.Nil(t, srv.leaseUntil.Load(), "denial itself must immediately drop the lease")
			}}
			srv.js = js
			require.ErrorIs(t, srv.renewServingLease(t.Context()), nats.ErrPermissionViolation)
			require.Len(t, js.published, writes)
			require.Nil(t, srv.leaseUntil.Load(), "late renewal must not reinstall the lease")
			require.False(t, srv.RouteReady())
		})
	}
}

// A reconnect resends both SUBs, and a broker that now refuses one queues the denial callback
// asynchronously. Park the dispatcher ahead of it: no renewal may restore the lease, and no
// device may connect, until the denial has latched.
func TestControlDeniedOnReconnectWithDelayedCallback(t *testing.T) {
	first := controlBroker(t)
	second := controlBroker(t, messaging.MQTT5ControlSubject(qos1Instance, "*"))
	srv := controlListener(t, first.ClientURL()+","+second.ClientURL())
	nc := srv.nc
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
		if strings.Contains(err.Error(), "block.dispatcher") {
			close(entered)
			<-release
		}
	})
	control, err := srv.ServeSessionControl()
	require.NoError(t, err)
	require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	addr := ln.Addr().String()

	require.NoError(t, nc.Publish("block.dispatcher", nil))
	require.NoError(t, nc.Flush())
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatcher did not receive the publish refusal")
	}
	first.Shutdown()
	require.Eventually(t, func() bool {
		return nc.IsConnected() && nc.Stats().Reconnects == 1 && nc.LastError() != nil &&
			strings.Contains(nc.LastError().Error(), control.Subject)
	}, 10*time.Second, 5*time.Millisecond, "the second broker must refuse the resent SUB")
	require.False(t, srv.controlDenied.Load(), "the denial callback must still be queued")

	result := make(chan error, 1)
	go func() { result <- srv.renewServingLease(t.Context()) }()
	// Long enough for an unguarded renewal against the healthy broker to finish.
	select {
	case err := <-result:
		t.Fatalf("renewal returned before the queued denial latched: %v", err)
	case <-time.After(time.Second):
	}
	require.Nil(t, srv.leaseUntil.Load(), "no lease while the reconnect's grants are unconfirmed")
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	require.False(t, srv.RouteReady())
	qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackServerUnavailable, 0)

	resume()
	select {
	case err := <-result:
		require.ErrorIs(t, err, nats.ErrPermissionViolation)
		require.ErrorContains(t, err, control.Subject)
	case <-time.After(5 * time.Second):
		t.Fatal("renewal did not observe the queued denial")
	}
	require.True(t, srv.controlDenied.Load())
	require.Nil(t, srv.leaseUntil.Load())
	require.False(t, srv.RouteReady())
}

// A reconnect whose grants are intact is confirmed once, and renewal resumes.
func TestControlConfirmedOnReconnect(t *testing.T) {
	first, second := controlBroker(t), controlBroker(t)
	srv := controlListener(t, first.ClientURL()+","+second.ClientURL())
	_, err := srv.ServeSessionControl()
	require.NoError(t, err)
	require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
	first.Shutdown()
	require.Eventually(t, func() bool { return srv.nc.IsConnected() && srv.nc.Stats().Reconnects == 1 },
		10*time.Second, 5*time.Millisecond)
	require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
	require.True(t, srv.RouteReady())
	require.EqualValues(t, 1, srv.controlConfirmed.Load())
}

// A denial closes every socket by itself, with the broker connection still up.
func TestControlDenialClosesSockets(t *testing.T) {
	srv := controlListener(t, controlBroker(t).ClientURL())
	control, err := srv.ServeSessionControl()
	require.NoError(t, err)
	require.NoError(t, srv.CheckRoute(t.Context(), qos1Probe))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	socket := qos1ConnectDevice(t, ln.Addr().String(), qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	srv.nc.ErrorHandler()(srv.nc, nil, subscriptionDenied(control.Subject))
	require.True(t, srv.nc.IsConnected())
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = socket.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
}
