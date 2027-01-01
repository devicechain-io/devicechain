// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// Enable-area command flags.
var (
	enableAreaKubeContext string
	enableAreaDryRun      bool
	enableAreaEscrowFile  string
)

// enableAreaCmd turns on a functional area on a running instance.
//
// 🔑 IT IS `dcctl upgrade` WITH THE AREA APPENDED, NOT A SECOND PIPELINE. The area set
// decides the chart values, the database login's connection limit and, under --ha, the
// event store's reserve — all of which the upgrade already composes from the
// declaration. So this verb adds the areas to the declaration's delta and runs that
// upgrade at the version the instance is already on; the next ordinary upgrade then
// reads the same declaration and keeps the area, instead of pruning it.
var enableAreaCmd = &cobra.Command{
	Use:   "enable-area <provider> <instance> <area> [<area>...]",
	Short: "Turn on a functional area on a running instance",
	Long: `Deploys one or more functional areas on a running instance. For example,
you can add outbound-connectors, ai-inference, mcp or automation to an instance
set up with the default profile. At bootstrap, use 'dcctl bootstrap --enable-area'.

The area names are checked against the area catalog before anything touches the
cluster, and the instance's resulting area set is checked for unmet dependencies
before anything is written. An unknown name or a missing dependency changes
nothing.

It records the areas in the instance's declaration, then applies the instance the
way 'dcctl upgrade' does — the instance's message broker and event store, the
configuration document its services read, and its Helm release — at the version
the instance is already on, and waits for every area to be ready. The next
'dcctl upgrade' reads the same declaration, so it keeps the areas.

It does not move the instance's version. It refuses when this dcctl belongs to a
different release than the instance's services, because it would apply this
release's chart and infrastructure configuration under the old images; upgrade
the instance first. It needs 'tofu' on PATH and this machine's state for
the instance. It can create a database login and store its password in a Secret
for each area that needs one. Automation also gets its own mint credential in a
separate Secret.

Asking for an area the instance already runs is not an error. When every area
named is already declared and the instance's last run ended Ready, nothing is
changed. When the last run did not end Ready, it applies the instance again,
which finishes an earlier enable-area that stopped part of the way.

Some areas need configuration after deployment. An administrator must register
a model provider for ai-inference. Reading intents requires intent:read, which
no built-in role grants. Intent management and observation are covered by the
versioning policy, which also covers opting in to the automation area and using
its automationInfo query. Intent promotion review and activation remain in
Preview. Intent activation is unavailable in v2.0.

To take an area out again, see 'dcctl disable-area'. Only automation can be
disabled today. It has its own database login and mint credential and keeps its
data in its own schema. Every other area stays, because it may hold data, and
removing it would leave that data with nothing serving it.`,
	Example: `  # Add the outbound connectors area to an instance
  dcctl enable-area local devicechain outbound-connectors

  # Add two areas at once, and see what would happen first
  dcctl enable-area local devicechain outbound-connectors mcp --dry-run

  # name the cluster explicitly; it must be the one recorded at bootstrap
  dcctl enable-area local prod update-management --kube-context prod`,
	Args: cobra.MinimumNArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		provider, err := bootstrap.Get(args[0])
		if err != nil {
			return err
		}
		// Judged from the command line alone, before any cluster is read: a typo is
		// answered at once, with the names that would have been accepted.
		areas, err := bootstrap.CheckAreaRequest(args[2:])
		if err != nil {
			return err
		}
		opts := bootstrap.UpgradeOptions{
			Options: bootstrap.Options{
				Instance:    args[1],
				KubeContext: enableAreaKubeContext,
				DryRun:      enableAreaDryRun,
			},
			EscrowFile:   enableAreaEscrowFile,
			DcctlVersion: Version,
			EnableAreas:  areas,
		}
		return bootstrap.Upgrade(cmd.Context(), provider, opts)
	},
	SilenceUsage: true,
}

func init() {
	enableAreaCmd.Flags().StringVar(&enableAreaKubeContext, "kube-context", "", "kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)")
	enableAreaCmd.Flags().BoolVar(&enableAreaDryRun, "dry-run", false, "print what would happen without changing anything")
	enableAreaCmd.Flags().StringVar(&enableAreaEscrowFile, "escrow-file", "", "where this instance's root-key escrow artifact lives (default: recorded path, otherwise ~/.devicechain/escrow/<instance>-rootkey.escrow). dcctl checks the header against the running key. Set DCCTL_ESCROW_PASSPHRASE to verify the key inside or create a missing file")

	rootCmd.AddCommand(enableAreaCmd)
}
