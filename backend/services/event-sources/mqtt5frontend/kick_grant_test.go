// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend_test

import (
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// A listener whose broker login may not hear session kicks must not serve: the broker answers the
// subscription's confirming round trip regardless and reports the refusal on the side, so a
// listener that took the confirmation at its word would admit sessions that a device-management
// pod revoking through the broker kick alone could never end.
func TestAListenerThatCannotHearKicksDoesNotServe(t *testing.T) {
	const instance = "inst-1"
	grant, err := natsauth.MQTT5FrontendPermissions(instance, false)
	require.NoError(t, err)
	kicks := messaging.SessionKickSubject(instance)
	for _, withKicks := range []bool{false, true} {
		allow := grant.Subscribe.Allow
		if !withKicks {
			allow = slices.DeleteFunc(slices.Clone(allow), func(s string) bool { return s == kicks })
		}
		broker, err := natsserver.NewServer(&natsserver.Options{
			Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
			Users: []*natsserver.User{{Username: natsauth.MQTT5FrontendUser, Password: "listener", Permissions: &natsserver.Permissions{
				Publish:   &natsserver.SubjectPermission{Allow: grant.Publish.Allow},
				Subscribe: &natsserver.SubjectPermission{Allow: allow},
			}}},
		})
		require.NoError(t, err)
		go broker.Start()
		t.Cleanup(broker.WaitForShutdown)
		t.Cleanup(broker.Shutdown)
		require.True(t, broker.ReadyForConnections(5*time.Second))
		nc, err := nats.Connect(broker.ClientURL(), nats.UserInfo(natsauth.MQTT5FrontendUser, "listener"),
			nats.CustomInboxPrefix(messaging.InboxPrefix(messaging.MQTT5FrontendPrincipal)))
		require.NoError(t, err)
		t.Cleanup(nc.Close)
		cfg := frontend.DefaultConfig()
		cfg.Instance = instance
		srv, err := frontend.New(cfg, nc, managedTransportAuth{})
		require.NoError(t, err)
		t.Cleanup(srv.Close)
		_, err = srv.ServeSessionControl()
		if withKicks {
			require.NoError(t, err, "the full grant starts session control")
		} else {
			require.ErrorIs(t, err, nats.ErrPermissionViolation, "a login without the kick grant must not start")
		}
	}
}
