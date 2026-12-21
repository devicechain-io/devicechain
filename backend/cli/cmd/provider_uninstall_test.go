// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"strings"
	"testing"
)

func TestProviderLifecycleCommands(t *testing.T) {
	for _, op := range []string{"install", "restore", "uninstall"} {
		t.Run(op, func(t *testing.T) {
			group := fleetManagerUnderTest(&recordedFleetRun{}, nil)
			cmd, _, err := group.Find([]string{"provider", op})
			if err != nil || cmd.Name() != op || cmd.Flags().Lookup("request") == nil || cmd.Flags().Lookup("escrow") == nil || cmd.Flags().Lookup("purge") != nil {
				t.Fatal("invalid provider operation or flags")
			}
			const private = "sensitive-file-content"
			for _, arg := range []string{private, "--password=" + private} {
				err := runFleetManager(group, "provider", op, arg)
				if err == nil || exitCode(err) != 1 || strings.Contains(err.Error(), private) {
					t.Fatal("unsafe argument handling")
				}
			}
		})
	}
}
