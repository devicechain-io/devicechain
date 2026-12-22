// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/processor"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// 🔴 THE PIN IS ON UNLESS THE OPERATOR SAYS OTHERWISE, and a callout that cannot learn the broker's
// server ids does not start: a certificate callout that quietly ran unpinned is the failure this
// closes.
func TestCalloutIssuerPinWiring(t *testing.T) {
	nc := mscfg.NatsConfiguration{Hostname: "127.0.0.1", Port: 1}

	t.Run("no system login: the service refuses to start", func(t *testing.T) {
		rt, err := wireCalloutIssuerPin(context.Background(), nil, config.NewDeviceManagementConfiguration(), nc, nil)
		require.ErrorIs(t, err, errNoSystemLoginForIssuerPin)
		require.Nil(t, rt)
	})
	t.Run("a user without a password is no login", func(t *testing.T) {
		withUser := nc
		withUser.Auth.SysUser = "dc_sys"
		_, err := wireCalloutIssuerPin(context.Background(), nil, config.NewDeviceManagementConfiguration(), withUser, nil)
		require.ErrorIs(t, err, errNoSystemLoginForIssuerPin)
	})
	t.Run("switched off explicitly: no pin and no error", func(t *testing.T) {
		cfg := config.NewDeviceManagementConfiguration()
		cfg.Callout.IssuerPinDisabled = true
		rt, err := wireCalloutIssuerPin(context.Background(), nil, cfg, nc, nil)
		require.NoError(t, err)
		require.Nil(t, rt)
	})
	t.Run("the configuration's defaults are the pin's", func(t *testing.T) {
		require.Equal(t, processor.DefaultIssuerPinRefreshInterval, config.DefaultCalloutIssuerPinRefresh)
		require.Equal(t, processor.DefaultIssuerPinMinRefreshInterval, config.DefaultCalloutIssuerPinMinRefresh)
		require.Equal(t, processor.DefaultIssuerPinGatherWindow, config.DefaultCalloutIssuerPinGatherWindow)
	})
}

// The broker parses both generated permission blocks together. The v1.18
// issuer pin still uses dc_sys with nats.go's default reply subjects.
func TestPublisherObserverReplyIsolation(t *testing.T) {
	b := permtest.Start(t, "acme", permtest.WithoutReconcile(), permtest.WithPublisherObserver())
	nc := mscfg.NatsConfiguration{Hostname: b.Host, Port: b.Port}
	nc.Auth.SysUser, nc.Auth.SysPassword = natsauth.SysUser, permtest.Password(natsauth.SysUser)
	t.Setenv("DC_PUBLISHER_OBSERVER_PASSWORD", permtest.Password(natsauth.ObserverUser))
	rt, err := wireCalloutIssuerPin(t.Context(), &processor.CalloutResponder{}, config.NewDeviceManagementConfiguration(), nc, nil)
	require.NoError(t, err)
	defer rt.stop()
	require.NotNil(t, rt.observer)
	require.Len(t, rt.pin.Members(), 1)
	require.True(t, strings.HasPrefix(rt.conn.NewRespInbox(), "_INBOX."))
	require.True(t, strings.HasPrefix(rt.observer.NewRespInbox(), "_INBOX_dc_observer."))
	b.RequireNoViolations(t)

	for _, pair := range []struct {
		owner, other *nats.Conn
		request      string
	}{
		{rt.conn, rt.observer, "$SYS.REQ.SERVER.PING"},
		{rt.observer, rt.conn, "$SYS.REQ.SERVER." + rt.pin.Members()[0] + ".ROUTEZ"},
	} {
		inbox := pair.owner.NewRespInbox()
		sub, err := pair.owner.SubscribeSync(inbox)
		require.NoError(t, err)
		require.NoError(t, pair.owner.FlushTimeout(2*time.Second))
		before := len(b.Violations())
		_, err = pair.other.SubscribeSync(inbox)
		require.NoError(t, err)
		require.NoError(t, pair.other.FlushTimeout(2*time.Second))
		denied := b.Violations()[before:]
		require.Len(t, denied, 1)
		require.Contains(t, denied[0], "Subscription Violation")
		require.Contains(t, denied[0], inbox)
		require.NoError(t, pair.owner.PublishRequest(pair.request, inbox, nil))
		reply, err := sub.NextMsg(2 * time.Second)
		require.NoError(t, err)
		require.Contains(t, string(reply.Data), rt.pin.Members()[0])
	}
}
