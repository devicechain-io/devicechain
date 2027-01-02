// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const fleetManagerHelp = `The observer workload is observation-only. It watches the FleetManager
record on the management cluster. It holds no provider credentials and writes nothing.
The provider commands can write to provider databases and Secrets. Neither the
observer nor those commands change a managed DeviceChain instance.`

const observerOwnershipHelp = `dcctl treats an identical observer installed directly with Helm as its own.
Run one command at a time. Pause automation until Helm finishes.
An open provider request or provider revision blocks observer changes.
For a Helm-managed provider, keep using helm upgrade with your provider values file.
See https://docs.devicechain.io/deployment/fleet-manager#rerun`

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
		Short: "Manage the fleet observer and prepare provider identities",
		Long:  fleetManagerHelp,
		Args:  cobra.NoArgs,
	}
	group.PersistentFlags().StringVar(&kubeContext, "kube-context", "", "kube-context of the management cluster (required)")
	group.PersistentFlags().StringVar(&namespace, "namespace", bootstrap.DefaultFleetManagerNamespace, "namespace of the fleet manager's release and workload")

	var opts bootstrap.FleetManagerInstallOptions
	install := &cobra.Command{
		Use:   "install",
		Short: "Install or upgrade the fleet observer",
		Long: fleetManagerHelp + `

Installs the devicechain-fleet chart carried in this dcctl as the Helm release devicechain-fleet:
the FleetManager CustomResourceDefinition, the cluster's FleetManager record, and one replica of
this release's operator image in its fleet-manager mode, pinned by the digest the release
published. Re-running it upgrades the same observer. It refuses another namespace,
an unrecognized chart, an operation in progress or a downgrade.

` + observerOwnershipHelp,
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
		Short: "Remove the fleet manager, keeping its CustomResourceDefinition and namespace",
		Long: fleetManagerHelp + `

Uninstalls the Helm release devicechain-fleet: the FleetManager record, the Deployment, its
ServiceAccount and permissions. The CustomResourceDefinition and the namespace are kept. A
namespace with no release is a no-op. Requires --yes.

` + observerOwnershipHelp,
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
	return group
}

func providerCommand(kubeContext, namespace *string) *cobra.Command {
	group := &cobra.Command{Use: "provider", Short: "Preview. Manage provider identities and project grants", Long: "Preview. The observer workload is observation-only. These commands write provider databases and Secrets, the provider identity realm and project grants. Bootstrap alone leaves browser sign-in off. Use provider install to enable browser sign-in and provider upgrade to update a dcctl-managed console. Managed instances are unchanged.", Args: cobra.NoArgs}
	group.AddCommand(providerClusterCommand(kubeContext, namespace, bootstrap.RunProviderCluster))
	group.AddCommand(providerUpgradeCommand(kubeContext, namespace))
	group.AddCommand(providerRotateCommand(kubeContext, namespace))
	group.AddCommand(providerUninstallCommand(kubeContext, namespace))
	group.AddCommand(providerEnrollCommand(kubeContext, namespace))
	group.AddCommand(providerInstallCommand(kubeContext, namespace, bootstrap.InstallProvider))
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
		"restore":        strings.TrimPrefix(restoreProviderShort, "Preview. "),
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
		if op == "restore" {
			sub.Long = restoreProviderHelp
			providerFileArguments(sub)
		}
		flags := sub.Flags()
		addProviderPlanFlag(flags, &o)
		if op != "plan" {
			addProviderRequestFlags(flags, &o)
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
			flags.StringVar(&o.Permission, "permission", "", "Preview. inventory:read, placements:write, usage:read, adoption:plan, adoption:accept, management:authorize, operations:request or operations:approve")
		case "bootstrap", "resume", "create", "reset", "recover":
			addProviderTemporaryFlag(flags, &o)
		case "revoke-session":
			flags.StringVar(&o.SessionFile, "session-file", "", "Preview. File containing the session ID")
		}
		group.AddCommand(sub)
	}
	return group
}

func providerInstallCommand(kubeContext, namespace *string, run func(context.Context, bootstrap.ProviderInstallOptions, io.Writer) error) *cobra.Command {
	var o bootstrap.ProviderInstallOptions
	sub := &cobra.Command{
		Use:   "install",
		Short: "Preview. Install and verify the provider console",
		Long: `Preview. Check the public provider plan, stamped release and management cluster.
With --dry-run, render each Helm phase and report outstanding prerequisites
without writing to the cluster or disk. A credential helper named in your
kubeconfig runs as usual and can write its own cache or messages.
Otherwise prepare the databases and trust Secrets, verify adoption isolation
and start the private workloads. Complete provider enroll and provider finalize
separately. Repeat install with the same request and escrow to verify every
endpoint, publish the issuer and console routes and confirm Gateway HTTPS.
The installer records ownership and progress in the observer namespace.
Retry with the original request. A live retry withdraws acknowledged routes
from interrupted publication before checking installation prerequisites.

` + attachProviderHelp + `

Exit status: 0 when the dry run succeeds or the console is published and verified,
20 when the private workloads are ready and the first operator has to enroll and
be finalized, 1 for every other result. With status 20 the only line on standard
output is "provider-install-outcome: awaiting-enrollment".

For a Helm-managed provider, keep using helm upgrade with your provider values file.
See https://docs.devicechain.io/deployment/fleet-manager#rerun`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context, o.Namespace = *kubeContext, *namespace
			return installOutcome(cmd.OutOrStdout(), run(cmd.Context(), o, cmd.OutOrStdout()))
		},
	}
	providerFileArguments(sub)
	flags := sub.Flags()
	addProviderPlanFlag(flags, &o.ProviderOptions)
	addProviderRequestFlags(flags, &o.ProviderOptions)
	addProviderTemporaryFlag(flags, &o.ProviderOptions)
	addProviderTrustFlags(flags, &o)
	flags.BoolVar(&o.ReplacePendingTrust, "replace-pending-trust", false, "Preview. Correct console trust for this request only while both databases are empty and pending")
	flags.BoolVar(&o.DryRun, "dry-run", false, "Preview. Check prerequisites and render each phase without changing anything")
	return sub
}

const (
	awaitingEnrollmentStatus = 20
	awaitingEnrollmentLine   = "provider-install-outcome: awaiting-enrollment"
)

type awaitingEnrollment struct{ error }

func (awaitingEnrollment) ExitCode() int   { return awaitingEnrollmentStatus }
func (e awaitingEnrollment) Unwrap() error { return e.error }

// installOutcome gives only the planned stop its own exit status. The comparison is == on purpose:
// joined with any other failure it is an ordinary error.
func installOutcome(out io.Writer, err error) error {
	if err != bootstrap.ErrAwaitingEnrollment {
		return err
	}
	if _, werr := fmt.Fprintln(out, awaitingEnrollmentLine); werr != nil {
		return errors.Join(err, errors.New("could not write the install outcome"))
	}
	return awaitingEnrollment{err}
}

func addProviderPlanFlag(flags *pflag.FlagSet, o *bootstrap.ProviderOptions) {
	flags.StringVar(&o.Plan, "plan", "", "Preview. Path to the public provider JSON plan")
}

func addProviderRequestFlags(flags *pflag.FlagSet, o *bootstrap.ProviderOptions) {
	flags.StringVar(&o.Request, "request", "", "Preview. Unique operation ID, reused only for a retry")
	flags.StringVar(&o.Escrow, "escrow", "", "Preview. Fleet root-key escrow file")
	flags.StringVar(&o.PassphraseFile, "passphrase-file", "", "Preview. Escrow passphrase file")
}

func addProviderTemporaryFlag(flags *pflag.FlagSet, o *bootstrap.ProviderOptions) {
	flags.StringVar(&o.TemporaryFile, "temporary-file", "", "Preview. File with the one-time enrollment password")
}

func init() { rootCmd.AddCommand(newFleetManagerCommand(defaultFleetManagerRunner)) }
