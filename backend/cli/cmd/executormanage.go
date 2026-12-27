// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// newExecutorManageCommands are the owner's side of provider management: approve it for one
// instance, and withdraw it.
func newExecutorManageCommands(kubeContext *string) []*cobra.Command {
	var plan string
	var dryRun, withdrawDryRun bool
	manage := &cobra.Command{
		Use: "manage <instance>", Short: "Let the enrolled provider request changes to one instance (Preview)",
		Long: executorPreviewHelp + `

Records your approval, as the owner of this cluster, that the enrolled provider may
request upgrades and area changes of this one instance. The provider console shows the
plan digest to approve. You are asked to type the instance's name; there is no flag
that skips it.

It approves no change by itself. Each request still needs an approval in the provider
console, a release approved here (dcctl executor releases allow), and a runner started
here (dcctl executor run). An instance that is destroyed and created again under the
same name is another instance and needs its own approval.`,
		Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return bootstrap.ManageInstance(cmd.Context(), bootstrap.ManageInstanceOptions{
				Instance: args[0], PlanDigest: plan, KubeContext: *kubeContext, DryRun: dryRun,
				Confirm: func(summary string) (bool, error) {
					return confirmByName(cmd.OutOrStdout(), cmd.InOrStdin(), summary, args[0])
				},
			}, cmd.OutOrStdout())
		},
	}
	manage.Flags().StringVar(&plan, "plan", "", "digest of the adoption plan to approve (sha256:...), as the provider console shows it")
	manage.Flags().BoolVar(&dryRun, "dry-run", false, "print the approval that would be recorded, without recording it")
	_ = manage.MarkFlagRequired("plan")
	unmanage := &cobra.Command{
		Use: "unmanage <instance>", Short: "Withdraw the approval given with executor manage (Preview)",
		Long: executorPreviewHelp + `

Withdraws the approval for this instance. Later requests are refused, and so is an
accepted one that no runner has taken yet. A run already in progress finishes. To let
the provider back in, approve again; that is a new approval.`,
		Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return bootstrap.UnmanageInstance(cmd.Context(), *kubeContext, args[0], withdrawDryRun, cmd.OutOrStdout())
		},
	}
	unmanage.Flags().BoolVar(&withdrawDryRun, "dry-run", false, "print what would be withdrawn, without withdrawing it")
	return []*cobra.Command{manage, unmanage}
}

// confirmByName prints what is being approved and reports whether name was typed back.
func confirmByName(out io.Writer, in io.Reader, summary, name string) (bool, error) {
	fmt.Fprintf(out, "%s\n\nType %s to approve, or anything else to stop:\n> ", summary, name)
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && answer == "" {
		return false, fmt.Errorf("reading confirmation: %w", err)
	}
	return strings.TrimSpace(answer) == name, nil
}
