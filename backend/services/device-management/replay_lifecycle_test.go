// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

func TestReplayLifecycleFenceSkipsBrokerWithPreviewOff(t *testing.T) {
	api := &model.Api{}
	brokerDown := errors.New("broker unavailable")
	calls := 0
	open := func() (*messaging.DistributedLock, error) {
		calls++
		return nil, brokerDown
	}
	require.NoError(t, installReplayLifecycleFence(api, false, open))
	require.Zero(t, calls)
	require.ErrorIs(t, installReplayLifecycleFence(api, true, open), brokerDown)
	require.Equal(t, 1, calls)
}
