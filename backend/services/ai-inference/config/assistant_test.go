// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAssistantPreviewIsOffUnlessTrue(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		got, err := AssistantPreview(func(string) string { return value })
		require.NoError(t, err)
		require.Equal(t, want, got, "%q", value)
	}
	_, err := AssistantPreview(func(string) string { return "yes" })
	require.Error(t, err)
}
