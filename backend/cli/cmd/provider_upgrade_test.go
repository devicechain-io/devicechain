// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProviderUpgradeCommand(t *testing.T) {
	sub, _, err := rootCmd.Find([]string{"fleet-manager", "provider", "upgrade"})
	require.NoError(t, err)
	require.Equal(t, "dcctl fleet-manager provider upgrade", sub.CommandPath())
	for _, flag := range []string{"request", "plan", "passphrase-file", "escrow", "builtin-ca", "console-ca", "external-ca", "external-pins"} {
		require.NotNil(t, sub.Flags().Lookup(flag))
	}
	for _, flag := range []string{"password", "temporary-file", "replace-pending-trust", "version", "force"} {
		require.Nil(t, sub.Flags().Lookup(flag))
	}
	var ns, kube string
	command := providerUpgradeCommand(&kube, &ns)
	command.SetArgs([]string{"--request", "retry-1"})
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	err = command.ExecuteContext(t.Context())
	require.Error(t, err)
	require.Equal(t, 1, exitCode(err))
}
