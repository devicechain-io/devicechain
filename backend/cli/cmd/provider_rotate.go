// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

const rotateShort = "Preview. Rotate a provider credential during a sign-in outage"
const rotateHelp = `Use the installed release of dcctl and the original plan and escrow.
Choose trust, identity-db, fleet-db, adoption or signing with --credential.
Supply all current CA and pin files, replacing only the material being rotated.
For a runtime password or project adoption JSON use --candidate-file or
--candidate-secret. Signing generates a new sealed key offline.
Both routes close and both workloads stop. Use --compromised to replace
signing trust, end sessions and invalidate built-in grants. Review grants
before restoring them. Retry with the same request and inputs. If Kubernetes
created a route or staged Secret and dcctl missed the reply, manual cleanup may
be required before retrying. Close traffic externally for a route and verify
the object's UID and ownership in the API audit log before removing it.
Until a credential has switched, --abort with the same request, plan, escrow
and current CA and pin files, and no candidate, deletes the acknowledged staged Secrets
and reopens sign-in with the current credentials. The request stays used.
A compromised rotation cannot be aborted.
If the origin of a Secret that a new rotation will retire is uncertain,
check the API audit log and open the request with --confirm-origin NAME=dcctl
or NAME=foreign. Both retain the old Secret.
Omit --confirm-origin when resuming an open request or using --abort.`

func providerRotateCommand(kubeContext, namespace *string) *cobra.Command {
	var o bootstrap.ProviderRotateOptions
	sub := &cobra.Command{Use: "rotate", Short: rotateShort, Long: rotateHelp, SilenceUsage: true,
		Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context, o.Namespace = *kubeContext, *namespace
			return bootstrap.RotateProvider(cmd.Context(), o, cmd.OutOrStdout())
		}}
	flags := sub.Flags()
	addProviderPlanFlag(flags, &o.ProviderOptions)
	addProviderRequestFlags(flags, &o.ProviderOptions)
	flags.StringVar(&o.ConsoleCA, "console-ca", "", "Preview. Path to the independent console CA bundle")
	flags.StringVar(&o.BuiltinCA, "builtin-ca", "", "Preview. Path to the built-in issuer CA bundle")
	flags.StringVar(&o.ExternalPins, "external-pins", "", "Preview. Path to the external OIDC endpoint and callback pins")
	flags.StringVar(&o.ExternalCA, "external-ca", "", "Preview. Path to the external issuer CA bundle")
	flags.StringVar(&o.Credential, "credential", "", "Preview. Credential to rotate (trust, identity-db, fleet-db, adoption, signing)")
	flags.StringVar(&o.CandidateFile, "candidate-file", "", "Preview. Private file with the new password or adoption JSON")
	flags.StringVar(&o.CandidateSecret, "candidate-secret", "", "Preview. Immutable Secret with exactly three keys: plan (plan digest), request (request ID) and candidate (new password or adoption JSON)")
	flags.BoolVar(&o.Compromised, "compromised", false, "Preview. Replace signing trust and invalidate all sessions and built-in grants")
	flags.BoolVar(&o.Abort, "abort", false, "Preview. Undo an unfinished rotation that has not switched a credential")
	flags.StringToStringVar(&o.Origins, "confirm-origin", nil, "Preview. NAME=dcctl or NAME=foreign: the audit-log creator of a Secret this new rotation retires whose creation dcctl cannot prove")
	providerFileArguments(sub)
	return sub
}
