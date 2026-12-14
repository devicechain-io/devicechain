// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package identity

import "testing"

func TestDelegatedAlarmAckPgLiveMemberships(t *testing.T) {
	assertDelegatedAckMemberships(t, newIdentityPgDB(t))
}
