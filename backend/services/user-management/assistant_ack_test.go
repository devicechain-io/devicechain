// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAssistantProposalSwitch(t *testing.T) {
	t.Setenv("DC_ASSISTANT_PROPOSALS", "")
	require.NoError(t, os.Unsetenv("DC_ASSISTANT_PROPOSALS"))
	enabled, err := readAssistantProposals()
	require.NoError(t, err)
	require.False(t, enabled)
	for _, value := range []string{"true", "false", "", "yes", "TRUE"} {
		t.Setenv("DC_ASSISTANT_PROPOSALS", value)
		enabled, err := readAssistantProposals()
		require.Equal(t, value == "true", enabled)
		require.Equal(t, value != "true" && value != "false", err != nil)
	}
}
