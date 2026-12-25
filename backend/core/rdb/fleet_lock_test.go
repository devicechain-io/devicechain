// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The literal is what v1.17 computes. During a rolling upgrade its pods hold this fence.
func TestFleetOperationLockKeyIsFrozen(t *testing.T) {
	require.Equal(t, AdvisoryLockKey("acme\x00fleet-op\x007"), FleetOperationLockKey("acme", 7))
	require.EqualValues(t, 4076520945482046900, FleetOperationLockKey("acme", 7))
}
