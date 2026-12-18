// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstallRefusesRemovedIngressController(t *testing.T) {
	saveChoiceFlags(t)
	require.NoError(t, installCmd.Flags().Set("ingress-controller", "nginx"))
	err := installCmd.RunE(installCmd, []string{"local"})
	require.ErrorContains(t, err, "\"nginx\"")
	require.ErrorContains(t, err, "--ingress-controller gateway")
}

func TestUpgradeRefusesRemovedIngressController(t *testing.T) {
	f := upgradeCmd.Flags().Lookup("ingress-controller")
	old, changed := f.Value.String(), f.Changed
	t.Cleanup(func() {
		_ = f.Value.Set(old)
		f.Changed = changed
	})
	require.NoError(t, upgradeCmd.Flags().Set("ingress-controller", "nginx"))
	err := upgradeCmd.RunE(upgradeCmd, []string{"local", "prod"})
	require.ErrorContains(t, err, "\"nginx\"")
	require.ErrorContains(t, err, "--ingress-controller gateway")
}
