// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"io"
	"strings"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const fleetManagerPreviewHelp = `Preview. The fleet manager runs on a management cluster and, in this release, is
observation-only: it records that a fleet manager exists on the cluster and observes that
record. It holds no credentials, writes nothing, and does not create, change or remove any
DeviceChain instance. It is separate from the operator that dcctl install manages.

The command, its flags and its output are Preview and may change in a minor release.`

// fleetManagerRunner is the seam the command tests replace, so flag handling and errors are
// tested without a cluster.
type fleetManagerRunner struct {
	install   func(context.Context, bootstrap.FleetManagerInstallOptions, io.Writer) error
	uninstall func(context.Context, bootstrap.FleetManagerUninstallOptions, io.Writer) error
}

var defaultFleetManagerRunner = fleetManagerRunner{
	install:   bootstrap.InstallFleetManager,
	uninstall: bootstrap.UninstallFleetManager,
}

func newFleetManagerCommand(run fleetManagerRunner) *cobra.Command {
	var kubeContext, namespace string
	group := &cobra.Command{
		Use:   "fleet-manager",
		Short: "Preview. Install or remove the observation-only fleet manager on a management cluster",
		Long:  fleetManagerPreviewHelp,
		Args:  cobra.NoArgs,
	}
	group.PersistentFlags().StringVar(&kubeContext, "kube-context", "", "kube-context of the management cluster (required)")
	group.PersistentFlags().StringVar(&namespace, "namespace", bootstrap.DefaultFleetManagerNamespace, "namespace of the fleet manager's release and workload")

	var opts bootstrap.FleetManagerInstallOptions
	install := &cobra.Command{
		Use:   "install",
		Short: "Preview. Install the fleet manager, or upgrade the one this command installed",
		Long: fleetManagerPreviewHelp + `

Installs the devicechain-fleet chart carried in this dcctl as the Helm release devicechain-fleet:
the FleetManager CustomResourceDefinition, the cluster's FleetManager record, and one replica of
this release's operator image in its fleet-manager mode, pinned by the digest the release
published. Re-running it upgrades the same release; it refuses a release in another namespace,
one it did not install, one with an operation in progress, and a downgrade.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts.KubeContext, opts.Namespace = kubeContext, namespace
			if err := bootstrap.ValidateFleetManagerTarget(opts.KubeContext, opts.Namespace); err != nil {
				return err
			}
			return run.install(cmd.Context(), opts, cmd.OutOrStdout())
		},
	}
	install.Flags().StringVar(&opts.Registry, "registry", "", "registry to pull the operator image from, for a mirror (default: the published registry)")
	install.Flags().StringVar(&opts.ImageTag, "image-tag", "", "operator image tag to install instead of this dcctl's release (for a development build)")
	install.Flags().StringVar(&opts.ImageDigest, "image-digest", "", "sha256 digest pinning --image-tag")
	install.Flags().BoolVar(&opts.DryRun, "dry-run", false, "check the cluster and render the release without changing anything")

	var yes bool
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Preview. Remove the fleet manager, keeping its CustomResourceDefinition and namespace",
		Long: fleetManagerPreviewHelp + `

Uninstalls the Helm release devicechain-fleet: the FleetManager record, the Deployment, its
ServiceAccount and permissions. The CustomResourceDefinition and the namespace are kept. A
namespace with no release is a no-op. Requires --yes.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := bootstrap.ValidateFleetManagerTarget(kubeContext, namespace); err != nil {
				return err
			}
			return run.uninstall(cmd.Context(), bootstrap.FleetManagerUninstallOptions{
				KubeContext: kubeContext, Namespace: namespace, Yes: yes,
			}, cmd.OutOrStdout())
		},
	}
	uninstall.Flags().BoolVar(&yes, "yes", false, "confirm the uninstall")

	group.AddCommand(install, uninstall)
	for _, c := range []*cobra.Command{group, install, uninstall} {
		for _, fs := range []*pflag.FlagSet{c.Flags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				if !strings.HasPrefix(f.Usage, "Preview.") {
					f.Usage = "Preview. " + f.Usage
				}
			})
		}
	}
	return group
}

func init() { rootCmd.AddCommand(newFleetManagerCommand(defaultFleetManagerRunner)) }
