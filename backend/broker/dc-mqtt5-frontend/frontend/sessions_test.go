// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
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
	require.False(t, srv.register(newSocket(), plain+":b"))
	require.True(t, srv.register(newSocket(), plain))
}

func TestPreviewTenantCannotFillTheSharedPublishWindowWithSmallPackets(t *testing.T) {
	srv := &Server{cfg: Config{Instance: "inst-1"}}
	socket := &conn{s: srv, budget: &tenantBudget{}}
	charge := publishCharge(128)
	for range 64 {
		require.True(t, socket.chargePublish(charge))
	}
	require.False(t, socket.chargePublish(charge))
	socket.releasePublish(charge)
	require.True(t, socket.chargePublish(charge))
}
