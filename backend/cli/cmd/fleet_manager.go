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

const fleetManagerPreviewHelp = `Preview. The observer workload is observation-only. It watches the FleetManager
record on the management cluster. It holds no provider credentials and writes nothing.
The provider commands can write to provider databases and Secrets. Neither the
observer nor those commands change a managed DeviceChain instance.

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
		Short: "Preview. Manage the fleet observer and prepare provider identities",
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

	group.AddCommand(install, uninstall, providerCommand(&kubeContext, &namespace))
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

func providerCommand(kubeContext, namespace *string) *cobra.Command {
	group := &cobra.Command{Use: "provider", Short: "Preview. Manage provider identities and project grants", Long: "Preview. The observer workload is observation-only. These commands prepare provider databases and Secrets. Browser sign-in remains unavailable. Managed instances are unchanged.", Args: cobra.NoArgs}
	for op, description := range map[string]string{
		"bootstrap":      "Seed the provider client and a disabled first account",
		"create":         "Create a provider account pending enrollment",
		"disable":        "Disable a provider account and invalidate its sessions and grants",
		"finalize":       "Grant the first enrolled administrator project access once",
		"grant":          "Grant one project permission to an exact identity",
		"plan":           "Validate the public plan and show its target and realm digests",
		"recover":        "Require fresh password and MFA enrollment after loss of access",
		"regrant":        "Approve one reviewed external permission held in quarantine after restore",
		"reset":          "Reset credentials and require fresh enrollment",
		"resolve":        "Show a provider account's current incarnation",
		"restore":        "Verify both backups, invalidate built-in grants and quarantine external grants",
		"resume":         "Continue an interrupted provider bootstrap",
		"revoke":         "Revoke one project permission from an exact identity",
		"revoke-all":     "Invalidate all sessions and grants for a provider account",
		"revoke-session": "Revoke one session after rollout completes. Use revoke-all during upgrades",
	} {
		o := bootstrap.ProviderOptions{Operation: op}
		sub := &cobra.Command{Use: op, Short: "Preview. " + description, Args: cobra.NoArgs, SilenceUsage: true, RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context, o.Namespace = *kubeContext, *namespace
			return bootstrap.RunProvider(cmd.Context(), o, cmd.OutOrStdout())
		}}
		flags := sub.Flags()
		flags.StringVar(&o.Plan, "plan", "", "Preview. Path to the public provider JSON plan")
		if op != "plan" {
			flags.StringVar(&o.Request, "request", "", "Preview. Unique operation ID, reused only for a retry")
			flags.StringVar(&o.Escrow, "escrow", "", "Preview. Fleet root-key escrow file")
			flags.StringVar(&o.PassphraseFile, "passphrase-file", "", "Preview. Escrow passphrase file")
		}
		switch op {
		case "create", "disable", "reset", "recover", "resolve", "revoke-all", "revoke-session", "grant", "regrant", "revoke":
			flags.StringVar(&o.Subject, "subject", "", "Preview. Exact principal or external subject")
			if op != "create" && op != "resolve" && op != "regrant" {
				flags.StringVar(&o.Incarnation, "incarnation", "", "Preview. Exact built-in incarnation from resolve")
			}
		}
		switch op {
		case "grant", "regrant", "revoke":
			flags.StringVar(&o.Issuer, "issuer", "", "Preview. Exact configured issuer")
			flags.StringVar(&o.Permission, "permission", "", "Preview. inventory:read, adoption:plan or adoption:accept")
		case "bootstrap", "resume", "create", "reset", "recover":
			flags.StringVar(&o.TemporaryFile, "temporary-file", "", "Preview. File with the one-time enrollment password")
		case "revoke-session":
			flags.StringVar(&o.SessionFile, "session-file", "", "Preview. File containing the session ID")
		}
		group.AddCommand(sub)
	}
	return group
}

func init() { rootCmd.AddCommand(newFleetManagerCommand(defaultFleetManagerRunner)) }
