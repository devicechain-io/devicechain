// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/devicechain-io/dcctl/usage"
	"github.com/spf13/cobra"
)

func newUsageCommand() *cobra.Command {
	parent := &cobra.Command{
		Use:   "usage",
		Short: "Work with tenant event usage",
	}
	parent.PersistentFlags().StringP("server", "s", "localhost", "instance host for platform API calls")
	addInstanceTargetFlags(parent)
	parent.PersistentFlags().Bool("tls", false, "use https for platform endpoints")
	parent.PersistentFlags().String("email", "", "identity to authenticate as (required)")
	parent.PersistentFlags().String("password", "", "password for the identity (required)")
	parent.PersistentFlags().String("otp", "", otpFlagHelp)

	export := &cobra.Command{
		Use:   "export",
		Short: "Export daily tenant event usage as CSV or JSON",
		Long: `Export one row per tenant per UTC calendar day. Both dates are inclusive, with a maximum
range of 366 days. --from must be on or after 1970-01-01. The default roster includes every registered tenant, including disabled
tenants. Use --tenant to select one exact token. The tier is the tenant's current assignment
when the roster is read. A row with complete=true has all 24 hourly event rollups finalized.
The event figures exclude events stored after their hour was finalized.
Use --include-dimensions after upgrading all serving pods
to append registeredDevices and commandsAccepted. A blank CSV field or JSON null means the
source has no sealed figure for that day. The two dimensions have independent coverage.

An operator identity needs tenant:read on user-management and usage:read on event-management.
Each export is published only after all selected tenants and days have been verified.
An error exits with status 1, leaves stdout empty, and preserves an existing output file.
Export billing history before tenant purge. Purge erases usage and removes the tenant from
the registry.`,
		Example: `  dcctl usage export --from 2026-11-01 --to 2026-11-30 --email ops@example.com --password <password>
  dcctl usage export --tenant acme --from 2026-11-01 --to 2026-11-30 --format json --output usage.json --email ops@example.com --password <password>`,
		Args:         cobra.NoArgs,
		RunE:         runUsageExport,
		SilenceUsage: true,
	}
	export.Flags().String("from", "", "first day, YYYY-MM-DD UTC (required)")
	export.Flags().String("to", "", "last day, YYYY-MM-DD UTC (required)")
	export.Flags().String("tenant", "", "exact tenant token (omit to export all tenants)")
	export.Flags().String("format", "csv", "output format (csv or json)")
	export.Flags().StringP("output", "o", "-", "output file path, or - for stdout")
	export.Flags().Bool("include-dimensions", false, "append registered devices and commands accepted")
	parent.AddCommand(export)
	return parent
}

func init() {
	rootCmd.AddCommand(newUsageCommand())
}

func runUsageExport(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	from, _ := flags.GetString("from")
	to, _ := flags.GetString("to")
	days, err := usage.ParseRange(from, to)
	if err != nil {
		return err
	}
	tenant, _ := flags.GetString("tenant")
	if flags.Changed("tenant") && tenant == "" {
		return fmt.Errorf("--tenant requires a non-empty token")
	}
	format, _ := flags.GetString("format")
	if format != "csv" && format != "json" {
		return fmt.Errorf("--format must be csv or json, got %q", format)
	}
	output, _ := flags.GetString("output")
	if output == "" {
		return fmt.Errorf("--output requires a file path or - for stdout")
	}
	email, _ := flags.GetString("email")
	password, _ := flags.GetString("password")
	if email == "" || password == "" {
		return fmt.Errorf("--email and --password are required")
	}
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return err
	}
	adminURL := sim.AdminURL(server, tls)
	eventURL := strings.TrimSuffix(sim.EventManagementGraphQL(server, tls), "/graphql") + "/admin/graphql"
	endpoints := sim.ResolveEndpoints(server, "", "", tls)
	session := apiclient.NewAdminSession(nil, endpoints.UserGraphQL, email, password,
		recordedEndpointVersions(cmd, adminURL, eventURL)...).WithOTP(otpFunc(otpFlag(cmd)))
	dimensions, _ := flags.GetBool("include-dimensions")
	return usage.Export(cmd.Context(), session, adminURL, eventURL, tenant, days, format, output, cmd.OutOrStdout(), dimensions)
}
