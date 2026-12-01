// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// Disable-area command flags.
var (
	disableAreaKubeContext string
	disableAreaDryRun      bool
	disableAreaEscrowFile  string
)

// disableAreaCmd takes an area-bound functional area out of a running instance.
//
// 🔑 LIKE enable-area, IT IS `dcctl upgrade` — with the area taken OUT of the declaration's
// delta instead of appended to it — not a second pipeline. It then removes what the area held
// outside the release, which Helm never owned. See bootstrap.applyAreaRemoval.
var disableAreaCmd = &cobra.Command{
	Use:   "disable-area <provider> <instance> <area>",
	Short: "Turn off an area-bound functional area on a running instance, keeping its data",
	Long: `Takes one functional area out of an instance that is already running, and keeps
its data. In this release it works only for an area that is bound to its own database
login and its own mint credential — automation (a Preview) — because such an area keeps
its rows in a schema of its own that nothing else serves, and that a tenant purge still
clears while the area is off. Any other area is refused, and the refusal says why: an
enabled area may hold data, and taking it out of the deployment would leave that data with
nothing serving it.

It takes the area out of the instance's declaration and applies the instance the way
'dcctl upgrade' does, at the version the instance is already on, which removes the area's
Deployment and migration Job and user-management's mount of the area's credential. It then
removes what the release never owned, in this order:

  1. the area's retained failed migration Jobs and their pods;
  2. the area's database login. This step is guarded: the login is checked to be the exact
     login dcctl made for this area (named <instance>_<area>, created by dcctl's provisioner,
     with nothing more than the right to connect), it is switched to NOLOGIN, its own sessions
     are ended (one that will not end stops the command), and then — if it owns any object
     at all — the command refuses, names the objects, and drops nothing. Only a login that
     owns nothing is dropped, after each privilege it was granted in the instance's database
     has been revoked; no statement the command sends can drop a table;
  3. the area's four Secrets: its mint credential, its database login, and its runtime and
     migration configuration documents. Only a Secret this instance's dcctl wrote is
     deleted; any other is refused.

The area's schema and rows are never touched. Enabling the area again ('dcctl enable-area')
creates a new login and new credentials, and the same data is there.

A refusal made before the first change (a Secret dcctl did not write, a login that owns
something) leaves the instance exactly as it was. A refusal made after the area left the
release leaves it off and everything it held in place, says what the run had already
changed (the login is NOLOGIN by then, which enabling the area again undoes), and is
finished by running the command again once the cause is dealt with. So is a run that was
interrupted. Asking for an area that is already off, with nothing left behind, changes
nothing: the command first checks that the cluster really no longer runs the area, and if
it still does, takes it out of the release as an ordinary run would. After a database
restore, 'dcctl upgrade' recreates the area's login and Secrets if the area is still
enabled.

It does not move the instance's version. It refuses when this dcctl belongs to a different
release than the instance's services; upgrade the instance first. An area that is part of the
profile the instance was bootstrapped with is refused, and so is a removal that would leave
the enabled areas in a set that cannot be deployed (another enabled area needs this one).
It needs 'tofu' on PATH and this machine's state for the instance.`,
	Example: `  # See what would happen first
  dcctl disable-area local devicechain automation --dry-run

  # Take automation out of an instance, keeping its data
  dcctl disable-area local devicechain automation

  # name the cluster explicitly; it must be the one recorded at bootstrap
  dcctl disable-area local prod automation --kube-context prod`,
	Args: cobra.ExactArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		provider, err := bootstrap.Get(args[0])
		if err != nil {
			return err
		}
		// Judged from the command line alone, before any cluster is read: a typo, and an
		// area that cannot be disabled at all, are answered at once.
		area, err := bootstrap.CheckDisableAreaRequest(args[2])
		if err != nil {
			return err
		}
		opts := bootstrap.UpgradeOptions{
			Options: bootstrap.Options{
				Instance:    args[1],
				KubeContext: disableAreaKubeContext,
				DryRun:      disableAreaDryRun,
			},
			EscrowFile:   disableAreaEscrowFile,
			DcctlVersion: Version,
			DisableArea:  area,
		}
		return bootstrap.Upgrade(cmd.Context(), provider, opts)
	},
	SilenceUsage: true,
}

func init() {
	disableAreaCmd.Flags().StringVar(&disableAreaKubeContext, "kube-context", "", "kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)")
	disableAreaCmd.Flags().BoolVar(&disableAreaDryRun, "dry-run", false, "print what would happen without changing anything")
	disableAreaCmd.Flags().StringVar(&disableAreaEscrowFile, "escrow-file", "", "where this instance's root-key escrow artifact lives (default ~/.devicechain/escrow/<instance>-rootkey.escrow). The run checks it still protects the key the instance is running on")

	rootCmd.AddCommand(disableAreaCmd)
}
