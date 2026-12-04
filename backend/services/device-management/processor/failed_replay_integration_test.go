// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestIntegrationReplayResolverDiscardsNonInboxReplies(t *testing.T) {
	manager, url := startGateNats(t)
	rig := newDecodeRig(t)
	instance := manager.Microservice.InstanceId
	require.NoError(t, ServeFailedReplay(manager.Conn(), instance, rig.rez,
		func(context.Context, uint64) (messaging.StoredMessage, error) {
			t.Error("the resolver read the archive for a non-inbox reply")
			return messaging.StoredMessage{}, nats.ErrMsgNotFound
		}, "test-capability-key", nil))
	conn, err := nats.Connect(url)
	require.NoError(t, err)
	t.Cleanup(conn.Close)

	const reply = "test.replay.unexpected.destination"
	sub, err := conn.SubscribeSync(reply)
	require.NoError(t, err)
	require.NoError(t, conn.Flush())

	ref := messaging.ReplayArchiveRef{Sequence: 42, Mode: "lookup", ExpiresNanos: time.Now().Add(time.Second).UnixNano()}
	metadata, err := json.Marshal(messaging.SignReplayCapability(ref, "acme", "test-capability-key"))
	require.NoError(t, err)
	request := nats.NewMsg(messaging.ReplayResolveSubject(instance))
	request.Reply = reply
	request.Header.Set(messaging.HeaderReplayMeta, string(metadata))
	require.NoError(t, conn.PublishMsg(request))
	require.NoError(t, conn.Flush())

	_, err = sub.NextMsg(500 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout)
}
