// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestReplayResolverProbeDistinguishesPermissionAndDependency(t *testing.T) {
	const instance = "dc"
	subject := messaging.ReplayResolveSubject(instance)
	broker, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, NoLog: true, NoSigs: true,
		Users: []*server.User{
			{Username: "allowed", Password: "fixture"},
			{Username: "denied", Password: "fixture", Permissions: &server.Permissions{
				Publish: &server.SubjectPermission{Deny: []string{subject}},
			}},
		},
	})
	require.NoError(t, err)
	go broker.Start()
	require.True(t, broker.ReadyForConnections(5*time.Second))
	t.Cleanup(broker.Shutdown)
	connect := func(user string) *nats.Conn {
		c, err := nats.Connect(broker.ClientURL(), nats.UserInfo(user, "fixture"))
		require.NoError(t, err)
		t.Cleanup(c.Close)
		return c
	}
	probe := func(c *nats.Conn) error {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		return ProbeReplayResolver(ctx, c, instance)
	}

	require.ErrorIs(t, probe(connect("allowed")), nats.ErrNoResponders)
	resolver := connect("allowed")
	_, err = resolver.Subscribe(subject, func(m *nats.Msg) {
		reply := nats.NewMsg(m.Reply)
		reply.Header.Set(messaging.HeaderReplayWatermark, "1")
		_ = resolver.PublishMsg(reply)
	})
	require.NoError(t, err)
	require.NoError(t, resolver.Flush())
	require.NoError(t, probe(connect("allowed")))
	require.ErrorIs(t, probe(connect("denied")), ErrReplayResolverPermission)
}
