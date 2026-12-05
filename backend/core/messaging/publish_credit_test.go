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

	// A caller can resubmit the already-built message after an unknown
	// result. It must still carry the debit from the first attempt.
	retry, cancelRetry := context.WithTimeout(core.WithTenant(t.Context(), "acme"), time.Second)
	defer cancelRetry()
	require.Error(t, writer.WriteMessages(retry, msg))
	require.Equal(t, 1, spent)
}

func TestEnvelopeChargesUnsentMembersTogetherAndReusesDebitsOnRetry(t *testing.T) {
	var requests []int
	var funded bool
	engine := RoundEngine{cfg: RoundEngineConfig{SpendReadings: func(tenant string, units int) bool {
		require.Equal(t, "acme", tenant)
		requests = append(requests, units)
		return funded
	}}}
	members := []RoundMember{
		{readingDebit: &roundReadingDebit{units: 2}},
		{readingDebit: &roundReadingDebit{units: 3}},
		{}, // backlog member is not a live reading
	}
	round := engine.withRoundReadingDebit(Message{}, "acme", members)
	require.False(t, round.liveReadingCredit())
	funded = true
	require.True(t, round.liveReadingCredit())
	retry := engine.withRoundReadingDebit(Message{}, "acme", members[1:])
	require.True(t, retry.liveReadingCredit())
	require.Equal(t, []int{5, 5}, requests)
}
