// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	dctest "github.com/devicechain-io/dc-microservice/test"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestAnExpiredQuarantineKickLeavesTheReplacementConnected(t *testing.T) {
	cfg, mqttPort := kickBroker(t)
	withKickService(t, cfg, "mqtt1")
	nc := dataConn(t, cfg)
	require.NoError(t, startSessionKickOn(context.Background(), func() *nats.Conn { return nc }))
	replacement := device(t, mqttPort, "inst-1:acme:retired")
	t.Cleanup(func() { replacement.Disconnect(0) })

	expired := time.Now().Add(-time.Second)
	body, err := json.Marshal(messaging.SessionKickRequest{
		Tenant: "acme", Reason: messaging.SessionKickQuarantinedToken,
		Tokens: []string{"retired"}, Generation: 41, ExpiresAt: &expired,
	})
	require.NoError(t, err)
	for range 2 {
		reply, err := nc.Request(messaging.SessionKickSubject("inst-1"), body, 3*time.Second)
		require.NoError(t, err)
		var result messaging.SessionKickReply
		require.NoError(t, json.Unmarshal(reply.Data, &result))
		require.False(t, result.OK)
		require.Contains(t, result.Error, "expired")
		require.True(t, replacement.IsConnected())
	}
}

func TestQuarantineSweepFromDeviceManagementEndsALateAdmissionAcrossTheCluster(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cluster route fixture uses Unix sockets")
	}
	const instance, tenant = "inst-1", "acme"
	grant, err := natsauth.AreaPermissions(instance, "device-management")
	require.NoError(t, err)
	var permissions bytes.Buffer
	encoder := json.NewEncoder(&permissions)
	encoder.SetEscapeHTML(false)
	require.NoError(t, encoder.Encode(grant))
	conf := filepath.Join(t.TempDir(), "accounts.conf")
	require.NoError(t, os.WriteFile(conf, []byte(fmt.Sprintf(`
accounts {
  APP: { jetstream: enabled, users: [
    {user: dc_service, password: svc},
    {user: dc_device_management, password: dm, permissions: %s}
  ] }
  SYS: { users: [{user: dc_sys, password: sys}] }
}
system_account: SYS
no_auth_user: dc_service
`, permissions.String())), 0o600))
	servers, _ := dctest.StartJetStreamClusterConfigured(t, 3, func(_ int, opts *natsserver.Options) {
		parsed, err := natsserver.ProcessConfigFile(conf)
		require.NoError(t, err)
		opts.Accounts, opts.Users, opts.SystemAccount, opts.NoAuthUser =
			parsed.Accounts, parsed.Users, parsed.SystemAccount, parsed.NoAuthUser
		opts.MQTT = natsserver.MQTTOpts{Host: "127.0.0.1", Port: -1, StreamReplicas: 3}
	})
	addr := servers[0].Addr().(*net.TCPAddr)
	cfg := mscfg.NatsConfiguration{Hostname: "127.0.0.1", Port: uint32(addr.Port)}
	cfg.Auth.User, cfg.Auth.Password = "dc_service", "svc"
	cfg.Auth.SysUser, cfg.Auth.SysPassword = "dc_sys", "sys"
	withKickService(t, cfg, "mqtt1")
	respond := dataConn(t, cfg)
	require.NoError(t, startSessionKickOn(context.Background(), func() *nats.Conn { return respond }))

	nc, err := nats.Connect(servers[1].ClientURL(), nats.UserInfo("dc_device_management", "dm"),
		nats.CustomInboxPrefix(messaging.InboxPrefix("device-management")))
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	requester := messaging.NewSessionKickRequester(nc, instance)
	send := func() error {
		return requester.KickQuarantinedDevice(context.Background(), tenant, "retired", 42, time.Now().Add(5*time.Second))
	}
	connected := func(server int, token string) mqtt.Client {
		client := device(t, dctest.MQTTPort(t, servers[server]), instance+":"+tenant+":"+token)
		t.Cleanup(func() { client.Disconnect(0) })
		return client
	}
	first := connected(1, "retired")
	require.NoError(t, send())
	require.Eventually(t, func() bool { return !first.IsConnected() }, 5*time.Second, 20*time.Millisecond)
	gateway := connected(1, "gateway")
	late := connected(2, "retired")
	require.NoError(t, send())
	require.Eventually(t, func() bool { return !late.IsConnected() }, 5*time.Second, 20*time.Millisecond)
	require.True(t, gateway.IsConnected())

	stopSessionKick()
	require.NoError(t, respond.Flush())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = requester.KickQuarantinedDevice(ctx, tenant, "retired", 42, time.Now().Add(5*time.Second))
	require.ErrorIs(t, err, messaging.ErrSessionKickUnavailable)
}
