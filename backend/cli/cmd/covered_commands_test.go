// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"
)

func TestCoveredCommandHelp(t *testing.T) {
	for _, path := range []string{
		"setup", "setup local", "doctor", "rollout-fence", "rollout-fence status",
		"intent", "intent list", "intent get", "intent versions", "intent counts", "intent preview",
		"intent status", "intent plans", "intent shadow-report", "intent create", "intent edit",
		"intent publish", "intent rollback", "intent suspend", "intent resume", "intent retire",
		"usage export", "fleet-manager", "fleet-manager install", "fleet-manager uninstall",
	} {
		t.Run(path, func(t *testing.T) {
			cmd, rest, err := rootCmd.Find(strings.Fields(path))
			require.NoError(t, err)
			require.Empty(t, rest)
			require.Equal(t, "dcctl "+path, cmd.CommandPath())
			require.False(t, cmd.Hidden)
			require.NotContains(t, cmd.Short, "Preview")
			long := cmd.Long
			if path == "usage export" {
				const admissions = "Use --include-admissions ai,connectors (Preview)"
				require.Contains(t, long, admissions)
				long = strings.Replace(long, admissions, "", 1)
			}
			require.NotContains(t, long, "Preview")
			for _, flags := range []*pflag.FlagSet{cmd.LocalFlags(), cmd.InheritedFlags()} {
				flags.VisitAll(func(f *pflag.Flag) {
					if path == "usage export" && f.Name == "include-admissions" {
						require.Contains(t, f.Usage, "Preview")
					} else {
						require.NotContains(t, f.Usage, "Preview", "--%s", f.Name)
					}
				})
			}
		})
	}
}
