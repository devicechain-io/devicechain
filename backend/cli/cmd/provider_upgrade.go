// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

const providerUpgradeShort = "Preview. Upgrade a dcctl-managed provider console"
const providerUpgradeHelp = `Use the target release's dcctl and the original plan, escrow and trust files.
Choose a new request ID. Retry an interruption with the same ID and inputs.
Only the same release or a qualified forward pair is accepted. Sign-in pauses
while dcctl closes both routes, migrates identity then Fleet as their owners,
checks grants and verifies every private endpoint. The observer keeps running.
Managed instances are unchanged. Exit 0 means the operation completed after
Gateway HTTPS verification. Exit 1 means check the receipt and route state.
For a v1.18 Helm installation, keep using helm upgrade with the provider values file.`

func providerUpgradeCommand(kubeContext, namespace *string) *cobra.Command {
	var o bootstrap.ProviderInstallOptions
	sub := &cobra.Command{Use: "upgrade", Short: providerUpgradeShort, Long: providerUpgradeHelp, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Context, o.Namespace = *kubeContext, *namespace
			return bootstrap.UpgradeProvider(cmd.Context(), o, cmd.OutOrStdout())
		},
	}
	addProviderPlanFlag(sub.Flags(), &o.ProviderOptions)
	addProviderRequestFlags(sub.Flags(), &o.ProviderOptions)
	addProviderTrustFlags(sub, &o)
	return sub
}

func addProviderTrustFlags(sub *cobra.Command, o *bootstrap.ProviderInstallOptions) {
	flags := sub.Flags()
	flags.StringVar(&o.ConsoleCA, "console-ca", "", "Preview. Path to the independent console CA bundle")
	flags.StringVar(&o.BuiltinCA, "builtin-ca", "", "Preview. Path to the built-in issuer CA bundle")
	flags.StringVar(&o.ExternalPins, "external-pins", "", "Preview. Path to the external OIDC endpoint and callback pins")
	flags.StringVar(&o.ExternalCA, "external-ca", "", "Preview. Path to the external issuer CA bundle")
}
