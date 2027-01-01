// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/devicechain-io/dcctl/backup"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// restoreOnlyObjectStore is the one resource --apply executes in this release.
// Streams are planned but not applied; --apply without --only is refused rather
// than read as "everything", so a later release that applies streams too does
// not change what an existing command line does.
const restoreOnlyObjectStore = "object-store"

func experimentalStreamRestore() bool {
	return os.Getenv("DCCTL_EXPERIMENTAL_STREAM_RESTORE") == "1"
}

func newRestoreCmd() *cobra.Command {
	var opts backupOptions
	var from, only string
	var plan, apply, forceForeign, overwriteTarget bool
	cmd := &cobra.Command{
		Use:   "restore <instance> --from <backup-set> (--plan | --apply --only object-store)",
		Short: "Verify a backup and print a restore plan, or restore its object store",
		Long: "Verify local backup bytes, identity and coverage before connecting to the installed instance.\n" +
			"--plan reads target stream state and blob bytes, refuses possible newer-data loss and prints the plan; it changes nothing.\n" +
			"Freeze target writers while planning; a plan is an observation, not a reservation for a later apply.\n\n" +
			"--apply --only object-store writes the backup's objects into the target instance's blob store. It refuses a\n" +
			"target holding any object that differs from the backup, or is not in it, unless --overwrite-target is given;\n" +
			"objects already identical are left alone, so an interrupted restore is finished by running it again.\n" +
			"Every object is checked against the verified backup before it is committed, and the target is read back at\n" +
			"the end. Stream restore is experimental and unsupported in this release. It requires --only streams,\n" +
			"DCCTL_EXPERIMENTAL_STREAM_RESTORE=1 and an active stream recovery hold on the target. Otherwise --apply\n" +
			"requires --only object-store.",
		Example: `  dcctl restore acme --from ./acme-backup --plan
  dcctl restore acme --from ./acme-backup --plan --kube-context prod
  dcctl restore acme-copy --from ./acme-backup --plan --force-foreign
  dcctl restore acme --from ./acme-backup --apply --only object-store --blob-directory /mnt/acme-blob`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			streams := only == "streams" && experimentalStreamRestore()
			if plan && apply {
				return fmt.Errorf("--plan and --apply are mutually exclusive")
			}
			if !plan && !apply {
				return fmt.Errorf("--plan or --apply is required")
			}
			if streams && (forceForeign || overwriteTarget || opts.NatsURL != "") {
				switch {
				case forceForeign:
					return fmt.Errorf("streams refuse --force-foreign")
				case overwriteTarget:
					return fmt.Errorf("streams refuse --overwrite-target")
				default:
					return fmt.Errorf("streams use the held broker through Kubernetes port-forward")
				}
			}
			if plan && !streams && (only != "" || overwriteTarget) {
				return fmt.Errorf("--only and --overwrite-target apply only to --apply")
			}
			if apply && only != restoreOnlyObjectStore && !streams {
				return fmt.Errorf("--apply restores only the object store in this release: pass --only %s (stream restore is experimental and unsupported; see --help)", restoreOnlyObjectStore)
			}
			if from == "" {
				return fmt.Errorf("--from is required")
			}
			verified, err := backup.PrepareRestore(from, args[0], forceForeign)
			if err != nil {
				return err
			}
			opts.InstanceID, opts.RestorePlan, opts.PlanOutput = args[0], verified, cmd.OutOrStdout()
			if streams {
				return bootstrap.WithHeldStreamTarget(cmd.Context(), opts.KubeContext, opts.InstanceID, apply, func(target bootstrap.HeldStreamTarget) error {
					stop := make(chan struct{})
					defer close(stop)
					url, err := backupPortForward(cmd.Context(), opts.KubeContext, opts.InstanceID, target.Nats.Port, stop)
					if err != nil {
						return err
					}
					nc, err := connectBackupBroker(cmd.Context(), url, target.Nats, bootstrap.StreamRecoveryUser, target.Password, bootstrap.StreamRecoveryInbox)
					if err != nil {
						return err
					}
					defer nc.Close()
					actions, err := verified.RestoreStreams(cmd.Context(), nc, target.Nats.ShardGroups, target.Areas, target.Generation, target.Journal, target.Save,
						func(ctx context.Context) (backup.RecoveryPoints, error) {
							return bootstrap.ReadStreamRecoveryPoints(ctx, opts.KubeContext, opts.InstanceID)
						})
					if err != nil {
						return err
					}
					return backup.WritePlan(opts.PlanOutput, actions)
				})
			}
			if apply {
				return restoreObjects(cmd.Context(), opts, overwriteTarget)
			}
			return backupInstance(cmd.Context(), opts)
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "Local verified backup-set directory (required)")
	cmd.Flags().BoolVar(&plan, "plan", false, "Print a plan without applying it")
	cmd.Flags().BoolVar(&apply, "apply", false, "Restore the resources named by --only into the target instance")
	cmd.Flags().StringVar(&only, "only", "", "resource to restore: object-store or streams (experimental and unsupported, requires DCCTL_EXPERIMENTAL_STREAM_RESTORE=1 and a recovery hold)")
	cmd.Flags().BoolVar(&overwriteTarget, "overwrite-target", false, "With --apply, replace target objects that differ from the backup; objects not in the backup are kept")
	cmd.Flags().BoolVar(&forceForeign, "force-foreign", false, "Allow a foreign instance or tenant identity when planning. Object restore requires the same instance and a whole-instance backup. Coverage and loss checks still apply.")
	cmd.Flags().StringVar(&opts.KubeContext, "kube-context", "", "Kubernetes context of the installed instance")
	cmd.Flags().StringVar(&opts.NatsURL, "nats-url", "", "Reachable broker URL (default: port-forward)")
	cmd.Flags().StringVar(&opts.BlobDirectory, "blob-directory", "", "Mounted/exported target filesystem blob PVC root (read-only for --plan, writable for --apply)")
	return cmd
}

func init() { rootCmd.AddCommand(newRestoreCmd()) }
