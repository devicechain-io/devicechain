// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestLiveCreditIsSpentWhenThePublishAckIsLost(t *testing.T) {
	manager, cleanup := newTestManager(t)
	defer cleanup()
	const suffix = "alarm-events"
	writer, err := manager.NewWriter(suffix)
	require.NoError(t, err)
	stream := StreamName(manager.Microservice.InstanceId, suffix)
	info, err := manager.js.StreamInfo(stream)
	require.NoError(t, err)
	info.Config.NoAck = true
	_, err = manager.js.UpdateStream(&info.Config)
	require.NoError(t, err)

	spent := 0
	msg := Message{Value: []byte("test reading")}.WithLiveReadingCredit(func() bool {
		spent++
		return true
	})
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "acme"), time.Second)
	defer cancel()
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	require.ErrorIs(t, writer.WriteMessages(expired, msg), context.DeadlineExceeded)
	require.Zero(t, spent)
	require.Error(t, writer.WriteMessages(ctx, msg))
	require.Equal(t, 1, spent)
	record, err := manager.js.GetMsg(stream, 1)
	require.NoError(t, err)
	require.Equal(t, msg.Value, record.Data)
}
