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
when the roster is read. A row with complete=true has all 24 hourly event rollups finalized. An
event stored after its hour was finalized is not counted, so complete=true is not a guarantee
that every stored event is included.

Use --include-admissions ai,connectors (Preview) to add daily counts and quality for both services.
Select ai for admitted inference calls or connectors for attempted connector dispatches.
Counts use the UTC receipt date and are always LOWER_BOUND, even at zero or when events
are complete. Each selected service must support usage:read and return every requested day.

Use --include-dimensions after upgrading all serving pods to append registeredDevices and
commandsAccepted after any admission columns. A blank CSV field or JSON null means the
source has no sealed figure for that day. The two dimensions have independent coverage,
and complete=true does not describe them.

An operator identity needs tenant:read on user-management and usage:read on event-management.
Each export is published only after all selected tenants and days have been verified.
If purge has started for any selected tenant before or during collection, the export fails.
An error exits with status 1 and preserves an existing output file.
Verification errors leave stdout empty. A write error can leave partial output on stdout.
Export billing history before tenant purge. Purge erases usage and removes the tenant from
the registry.`,
		Example: `  dcctl usage export --from 2026-11-01 --to 2026-11-30 --email ops@example.com --password '<password>'
  dcctl usage export --tenant acme --from 2026-11-01 --to 2026-11-30 --format json --output usage.json --email ops@example.com --password '<password>'`,
		Args:         cobra.NoArgs,
		RunE:         runUsageExport,
		SilenceUsage: true,
	}
	export.Flags().String("from", "", "first day, YYYY-MM-DD UTC (required)")
	export.Flags().String("to", "", "last day, YYYY-MM-DD UTC (required)")
	export.Flags().String("tenant", "", "exact tenant token (omit to export all tenants)")
	export.Flags().StringArray("include-admissions", nil, "add ai, connectors, or both (Preview, comma-separated or repeated)")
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
	urls := usage.Endpoints{
		Registry: sim.AdminURL(server, tls),
		Events:   strings.TrimSuffix(sim.EventManagementGraphQL(server, tls), "/graphql") + "/admin/graphql",
	}
	adminURLs := []string{urls.Registry, urls.Events}
	api := strings.TrimSuffix(urls.Registry, "/user-management/admin/graphql")
	selections, err := flags.GetStringArray("include-admissions")
	if err != nil || (flags.Changed("include-admissions") && len(selections) == 0) {
		return fmt.Errorf("--include-admissions requires ai or connectors")
	}
	for _, selection := range selections {
		for dimension := range strings.SplitSeq(selection, ",") {
			switch dimension {
			case "ai":
				if urls.AI != "" {
					return fmt.Errorf("--include-admissions repeats ai")
				}
				urls.AI = api + "/ai-inference/admin/graphql"
				adminURLs = append(adminURLs, urls.AI)
			case "connectors":
				if urls.Connectors != "" {
					return fmt.Errorf("--include-admissions repeats connectors")
				}
				urls.Connectors = api + "/outbound-connectors/admin/graphql"
				adminURLs = append(adminURLs, urls.Connectors)
			default:
				return fmt.Errorf("--include-admissions expects ai or connectors, got %q", dimension)
			}
		}
	}
	endpoints := sim.ResolveEndpoints(server, "", "", tls)
	session := apiclient.NewAdminSession(nil, endpoints.UserGraphQL, email, password,
		recordedEndpointVersions(cmd, adminURLs...)...).WithOTP(otpFunc(otpFlag(cmd)))
	dimensions, _ := flags.GetBool("include-dimensions")
	return usage.Export(cmd.Context(), session, urls, tenant, days, format, output, cmd.OutOrStdout(), dimensions)
}
