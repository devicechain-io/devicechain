// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

func TestPreviewLeaseAdmitsOnlyOneReplica(t *testing.T) {
	broker, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	cfg := DefaultConfig()
	cfg.Instance = "inst-1"
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(cfg.Instance), TTL: 30 * time.Second})
	require.NoError(t, err)
	newReplica := func() *Server {
		srv, err := New(cfg, nc, &CalloutAuthorizer{})
		require.NoError(t, err)
		t.Cleanup(srv.Close)
		sub, err := srv.ServeSessionControl()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
		return srv
	}
	a, b := newReplica(), newReplica()
	require.NoError(t, a.renewMembership(t.Context()))
	require.Error(t, b.renewMembership(t.Context()))
	require.NoError(t, a.renewMembership(t.Context()))

	lost := &lostOwnerReply{JetStreamContext: a.js, subject: messaging.MQTT5OwnerSubject(cfg.Instance)}
	a.js = lost
	require.ErrorIs(t, a.renewMembership(t.Context()), nats.ErrTimeout)
	require.True(t, lost.committed, "the broker stored the renewal before its reply was lost")
	require.Error(t, b.renewMembership(t.Context()), "the successor must wait out the serving window")
	require.NoError(t, a.renewMembership(t.Context()), "the same owner can recover its latest revision")
	require.Eventually(t, func() bool {
		return b.renewMembership(t.Context()) == nil
	}, 6*time.Second, 50*time.Millisecond, "a successor can recover well before the lock bucket TTL")
	require.Error(t, a.renewMembership(t.Context()), "a replaced owner must never renew the successor's lease")
}

type lostOwnerReply struct {
	nats.JetStreamContext
	subject   string
	committed bool
}

func (j *lostOwnerReply) Publish(subject string, payload []byte, opts ...nats.PubOpt) (*nats.PubAck, error) {
	ack, err := j.JetStreamContext.Publish(subject, payload, opts...)
	if err == nil && subject == j.subject && !j.committed {
		j.committed = true
		return nil, nats.ErrTimeout
	}
	return ack, err
}

func TestSourceBudgetPersistsAfterSocketCloses(t *testing.T) {
	srv := Server{sources: make(map[netip.Addr]sourceBudget)}
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 12345}
	now := time.Now()
	for range sourceConnectBurst {
		require.True(t, srv.allowSource(addr, now))
	}
	addr.Port++ // new connection, same source
	require.False(t, srv.allowSource(addr, now))
	require.True(t, srv.allowSource(addr, now.Add(sourceRefillInterval)))
}

func TestSuccessfulConnectReturnsCapacityToSharedSource(t *testing.T) {
	srv := Server{sources: make(map[netip.Addr]sourceBudget)}
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 12345}
	now := time.Now()
	for range 4 * sourceConnectBurst {
		require.True(t, srv.allowSource(addr, now), "devices behind the same NAT can reconnect in sequence")
		srv.refundSource(addr)
	}
}

func TestPreviewGrantsRequireFiniteExpiry(t *testing.T) {
	issuer, err := nkeys.CreateAccount()
	require.NoError(t, err)
	defer issuer.Wipe()
	issuerID, err := issuer.PublicKey()
	require.NoError(t, err)
	user, err := nkeys.CreateUser()
	require.NoError(t, err)
	defer user.Wipe()
	id, err := user.PublicKey()
	require.NoError(t, err)
	claims := jwt.NewUserClaims(id)
	claims.Audience = "APP"
	encode := func() string {
		token, err := claims.Encode(issuer)
		require.NoError(t, err)
		return token
	}
	a := CalloutAuthorizer{Account: "APP", IssuerPublic: issuerID}
	_, err = a.verify(encode(), id)
	require.Error(t, err)
	claims.Expires = time.Now().Add(time.Minute).Unix()
	grant, err := a.verify(encode(), id)
	require.NoError(t, err)
	require.Equal(t, time.Unix(claims.Expires, 0), grant.Expires)
}

func TestPreviewLiveSuffixLimitRejectsRacedAdmission(t *testing.T) {
	const plain = "inst-1:acme:sensor"
	srv := &Server{cfg: Config{Instance: "inst-1"},
		sessions:      map[string]*conn{plain + ":a": {}, plain + "-other:a": {}},
		tenantBudgets: map[string]*tenantBudget{},
	}
	newSocket := func() *conn {
		c := &conn{ctx: t.Context(), grant: &Grant{Tenant: "acme", SuffixLimit: 1}}
		srv.sockets = map[*conn]struct{}{c: {}}
		return c
	}
	require.Equal(t, byte(packets.ConnackQuotaExceeded), srv.register(newSocket(), plain+":b"))
	require.Equal(t, byte(packets.ConnackSuccess), srv.register(newSocket(), plain))
}

func TestPreviewGrantCannotTakeOverAnotherTenantsSession(t *testing.T) {
	const victim = "inst-1:acme:sensor"
	owner := &conn{}
	srv := &Server{cfg: Config{Instance: "inst-1"},
		sessions:      map[string]*conn{victim: owner},
		tenantBudgets: map[string]*tenantBudget{},
	}
	intruder := &conn{ctx: t.Context(), grant: &Grant{Tenant: "globex", SuffixLimit: 1}}
	srv.sockets = map[*conn]struct{}{intruder: {}}
	require.Equal(t, byte(packets.ConnackNotAuthorized), srv.register(intruder, victim))
	require.Same(t, owner, srv.sessions[victim])
	require.Empty(t, intruder.clientID)
}

func TestPreviewTenantTrafficIsBounded(t *testing.T) {
	srv := &Server{cfg: Config{Instance: "inst-1"}}
	socket := &conn{s: srv, grant: &Grant{Tenant: "acme"}, budget: &tenantBudget{}}
	now := time.Now().Unix()
	socket.budget.second = now + 1 // Hold the budget in one accounting window.
	for range maxTenantPublishesPerSecond {
		require.True(t, socket.chargePublish(128))
		socket.releasePublish(128)
	}
	require.False(t, socket.chargePublish(128))
}

func TestPreviewRetiringSubscriptionPreservesPendingDrop(t *testing.T) {
	broker, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	srv, err := New(DefaultConfig(), nc, &CalloutAuthorizer{})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	const subject, topic = "preview.device.request", "preview/device/request"
	for _, action := range []string{"unsubscribe", "replace"} {
		t.Run(action, func(t *testing.T) {
			wire, device := net.Pipe()
			t.Cleanup(func() { _ = device.Close() })
			go func() { _, _ = io.Copy(io.Discard, device) }()
			ctx, cancel := context.WithCancel(t.Context())
			socket := &conn{s: srv, nc: wire, bw: bufio.NewWriter(wire), ctx: ctx, cancel: cancel,
				grant: &Grant{Sub: []string{subject}}, done: make(chan struct{}), maxWire: 1024, subs: map[string]*nats.Subscription{}}
			t.Cleanup(socket.close)
			option := packets.SubOptions{Topic: topic, QoS: 1}
			require.Equal(t, byte(1), socket.subscribe(option, nil))
			require.NoError(t, nc.FlushTimeout(time.Second))
			dropped := make(chan error, 1)
			nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { dropped <- err })
			require.NoError(t, nc.Publish(subject, make([]byte, 192<<10)))
			select {
			case err := <-dropped:
				require.ErrorIs(t, err, nats.ErrSlowConsumer)
			case <-time.After(time.Second):
				t.Fatal("NATS did not drop the delivery")
			}

			// No periodic watchdog is running. A pending drop must survive removal
			// even if the next check of the active subscriptions never runs.
			if action == "unsubscribe" {
				socket.onUnsubscribe(&packets.Unsubscribe{PacketID: 1, Topics: []string{topic}})
			} else {
				socket.subscribe(option, nil)
			}
			select {
			case <-socket.done:
			case <-time.After(time.Second):
				t.Fatal("retiring the subscription hid the downlink drop")
			}
		})
	}
}
