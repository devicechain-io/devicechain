// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

const executorPreviewHelp = "Preview: the executor accepts requests only while a runner is connected (dcctl executor run), and only for instances and releases you approved"

func newExecutorCommand() *cobra.Command {
	var kubeContext string
	group := &cobra.Command{
		Use: "executor", Short: "Manage the in-cluster executor (Preview)",
		Long: executorPreviewHelp, Args: cobra.NoArgs,
	}
	group.PersistentFlags().StringVar(&kubeContext, "kube-context", "", "kube-context to target (default: current context)")

	var owner, image, escrowDir string
	var dryRun, force bool
	enroll := &cobra.Command{
		Use: "enroll", Short: "Install and verify the executor (Preview)",
		Long: executorPreviewHelp + "\n\nEnrollment requires an escrow artifact whose fingerprint matches the deployed root key for every instance (OwnerOffline).",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := bootstrap.ValidateExecutorEnrollment(owner, image); err != nil {
				return err
			}
			installCommand := "dcctl install <provider>"
			if kubeContext != "" {
				installCommand += fmt.Sprintf(" --kube-context %q", kubeContext)
			}
			return bootstrap.EnrollExecutor(cmd.Context(), bootstrap.ExecutorEnrollOptions{
				Owner: owner, Image: image, EscrowDir: escrowDir, KubeContext: kubeContext,
				DryRun: dryRun, InstallCommand: installCommand,
			}, cmd.OutOrStdout())
		},
	}
	enroll.Flags().StringVar(&owner, "owner", "", "executor owner (DNS label, at most 63 characters)")
	enroll.Flags().StringVar(&image, "image", "", "executor image pinned as ref@sha256:<64 lowercase hex digits>")
	enroll.Flags().StringVar(&escrowDir, "escrow-dir", "", "directory containing existing instance root-key escrow artifacts (default: the dcctl escrow directory)")
	enroll.Flags().BoolVar(&dryRun, "dry-run", false, "validate enrollment and run read-only checks, then print the objects that would be applied")
	_ = enroll.MarkFlagRequired("owner")
	_ = enroll.MarkFlagRequired("image")
	status := &cobra.Command{
		Use: "status", Short: "Show enrollment, capability and pending operations", Long: executorPreviewHelp,
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return bootstrap.ExecutorStatus(cmd.Context(), kubeContext, cmd.OutOrStdout())
		},
	}
	unenroll := &cobra.Command{
		Use: "unenroll", Short: "Remove the executor, leaving instances and resource definitions",
		Long: executorPreviewHelp + `

Stop dispatch and revoke requester access first. --force can refuse only unstarted
protocol 1 or 2 requests. Wait for active work to finish. For newer protocols use
the matching dcctl, even if the operation appears terminal.

If the executor is permanently gone, a cluster administrator can recover.
Disable restarts. Verify that the old holder, provider processes, hooks and
database work have stopped. Fence the node if necessary. Lease expiry alone
cannot prove this.

Save kubectl get instanceoperation NAME -o yaml and verify the UID, instance and
checkpoint. Reconcile Helm history, workloads, credentials and infrastructure
state with the matching release. Complete any handback of the latest verified
state. Never clear custody by hand.

Settle the request with that release. Only for an orphan verified safe to retire,
archive the evidence and delete the operation through the Kubernetes API with
the saved UID and resourceVersion as preconditions. Stop if either changed.
For a stranded lock, run dcctl instances reclaim and confirm the stopped holder.
Then retry.`,
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return bootstrap.UnenrollExecutor(cmd.Context(), kubeContext, force, cmd.OutOrStdout())
		},
	}
	unenroll.Flags().BoolVar(&force, "force", false, "mark unstarted protocol 1 or 2 requests Refused/Unenrolled even without enrollment, then remove any enrolled executor")
	var allowDryRun bool
	releases := &cobra.Command{
		Use: "releases", Short: "Manage the releases the executor may deploy (Preview)", Long: executorPreviewHelp, Args: cobra.NoArgs,
	}
	allow := &cobra.Command{
		Use: "allow", Short: "Approve this dcctl's release for Upgrade and AreaChange (Preview)",
		Long: executorPreviewHelp + "\n\nApproves the release this dcctl was built from, naming its chart and every image by the digest the release published. " +
			"The executor requires an approved release for Upgrade and AreaChange. In this Preview it cannot run Bootstrap, even with approval. To approve another release, run that release's dcctl. " +
			"An approval cannot be edited or removed; unenroll and enroll again to start over.",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return bootstrap.AllowExecutorRelease(cmd.Context(), kubeContext, allowDryRun, cmd.OutOrStdout())
		},
	}
	allow.Flags().BoolVar(&allowDryRun, "dry-run", false, "check the enrollment and print the approval that would be written, without writing it")
	releases.AddCommand(allow)
	group.AddCommand(enroll, status, unenroll, releases)
	group.AddCommand(newExecutorManageCommands(&kubeContext)...)
	group.AddCommand(newExecutorRunCommand(&kubeContext))
	return group
}

func init() { rootCmd.AddCommand(newExecutorCommand()) }
