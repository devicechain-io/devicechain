// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplayDeviceLockKeySeparatesTenantAndDevice(t *testing.T) {
	require.NotEqual(t, ReplayDeviceLock("acme", "sensor"), ReplayDeviceLock("other", "sensor"))
	require.NotEqual(t, ReplayDeviceLock("a", "bc"), ReplayDeviceLock("ab", "c"))
}
