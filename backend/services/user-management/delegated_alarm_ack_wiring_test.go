// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

func TestInitializerEnablesDelegatedAlarmAckOnlyOnExplicitOptIn(t *testing.T) {
	for _, tc := range []struct {
		value   string
		enabled bool
	}{
		{"unset", false},
		{"false", false},
		{"TRUE", false},
		{"true", true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(identity.DelegatedAlarmAckEnableEnv, tc.value)
			if tc.value == "unset" {
				require.NoError(t, os.Unsetenv(identity.DelegatedAlarmAckEnableEnv))
			}

			var manager identity.Manager
			var service admin.Service
			manager.SetDelegatedAlarmAck(!tc.enabled)
			service.SetDelegatedAlarmAck(!tc.enabled)
			configureDelegatedAlarmAck(&manager, &service)

			catalogue := service.TenantRoleAuthorities()
			for _, grant := range []auth.Authority{auth.AlarmDelegatedAckPropose, auth.AlarmDelegatedAckReview} {
				require.Equal(t, tc.enabled, slices.Contains(catalogue, string(grant)))
			}
			// A disabled manager returns no proposal. An enabled one checks the
			// caller first, so a request without claims needs no database.
			proposal, err := manager.DelegatedAlarmAckProposalAuthority(t.Context(), "customer-a")
			require.Nil(t, proposal)
			if tc.enabled {
				require.ErrorIs(t, err, auth.ErrUnauthenticated)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
