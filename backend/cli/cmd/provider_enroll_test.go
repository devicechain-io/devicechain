// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEnrollmentCommand(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"fleet-manager", "provider", "enroll"})
	require.NoError(t, err)
	require.Equal(t, "enroll", c.Name())
	require.True(t, strings.HasPrefix(c.Short, "Preview."))
	for _, flag := range []string{"temporary", "temporary-password", "password", "otp", "code"} {
		require.Nil(t, c.Flags().Lookup(flag))
		err := runFleetManager(fleetManagerUnderTest(nil, nil), "provider", "enroll", "--"+flag+"=DO-NOT-ECHO")
		require.Error(t, err)
		require.NotContains(t, err.Error(), "DO-NOT-ECHO")
	}
}
