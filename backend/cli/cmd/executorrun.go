// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// newExecutorRunCommand is the runner: the worker on the owner's machine that performs what the
// executor accepted.
func newExecutorRunCommand(kubeContext *string) *cobra.Command {
	var escrowDir string
	var once bool
	run := &cobra.Command{
		Use: "run <provider>", Short: "Execute the requests the executor accepts, on this machine (Preview)",
		Long: executorPreviewHelp + `

Runs until you stop it. While it runs, the executor accepts requests for the instances
you approved (dcctl executor manage), and this command performs them one at a time,
exactly as 'dcctl upgrade', 'dcctl enable-area' or 'dcctl disable-area' would: the same checks, the same cluster lock, the same
output here. It rehearses each request first, so one that would be refused changes
nothing. The provider sees each step and the result.

Run it on the machine that upgrades these instances today, because it needs their
infrastructure state and their root-key escrow. Neither leaves this machine. It
deploys only the release of this dcctl, so before an upgrade to a new release run
'dcctl install', 'dcctl executor enroll' and 'dcctl executor releases allow' from that
release's dcctl, and then start the runner from it.

A cluster has one runner. Stopping it with Ctrl+C stops the run in progress the way
stopping 'dcctl upgrade' does, and reports that. If it is killed, the next runner
reports how the run ended from what the instance records.`,
		Example: `  dcctl executor run local --kube-context prod`,
		Args:    cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			provider, err := bootstrap.Get(args[0])
			if err != nil {
				return err
			}
			return bootstrap.RunExecutor(cmd.Context(), bootstrap.ExecutorRunOptions{
				Provider: provider, KubeContext: *kubeContext, DcctlVersion: Version, EscrowDir: escrowDir, Once: once,
			}, cmd.OutOrStdout())
		},
	}
	run.Flags().StringVar(&escrowDir, "escrow-dir", "", "directory containing the instances' root-key escrow artifacts (default: the dcctl escrow directory)")
	run.Flags().BoolVar(&once, "once", false, "perform what is waiting and exit, instead of waiting for more")
	return run
}
