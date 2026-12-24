// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/deadletters"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

var (
	dlEmail    string
	dlPassword string
	dlTenant   string
	dlKind     string
	dlSource   string
	dlSince    string
	dlPageSize int
	dlPages    int
	dlOutput   string
)

var deadLettersCmd = &cobra.Command{
	Use:   "dead-letters",
	Short: "Inspect work the platform accepted and then gave up on",
	Long: `Inspect work the platform accepted and then gave up on.

Four consumers record a dead letter when they have retried a message to its delivery
cap and it still cannot be completed: a detection whose actions could not be
dispatched, an alarm that reached nobody, a device's answer that could not be
recorded against its command, and an alarm edge that could not be applied.

NOTHING REPLAYS THESE. The record exists so a failure is visible and diagnosable
instead of being a log line nobody read; the consequences of the failure itself stand
either way. An alarm that was not raised was not raised.

This reads the operator plane and authenticates as an identity, not as a tenant.`,
}

var deadLettersListCmd = &cobra.Command{
	Use:   "list",
	Short: "List dead letters, newest first",
	Long: `List dead letters, newest first.

Narrow with --tenant, --kind, --source and --since. -o json prints the same records
as one JSON object (letters, total, truncated) and nothing else on stdout. Reading is bounded by --pages:
when more records exist than were fetched, the output says so rather than letting a
truncated list read as a complete one.`,
	Example: `  dcctl dead-letters list --email ops@example.com --password <password>
  dcctl dead-letters list --tenant acme --kind detection-action --email ops@example.com --password <password>
  dcctl dead-letters list --source event-processing --since 2026-11-01T00:00:00Z --email ops@example.com --password <password> -o json`,
	Args:         cobra.NoArgs,
	RunE:         runDeadLettersList,
	SilenceUsage: true,
}

func init() {
	deadLettersCmd.PersistentFlags().StringP("server", "s", "localhost", "instance host for platform API calls")
	addInstanceTargetFlags(deadLettersCmd)
	deadLettersCmd.PersistentFlags().Bool("tls", false, "use https for platform endpoints")
	deadLettersCmd.PersistentFlags().StringVar(&dlEmail, "email", "", "identity to authenticate as (required)")
	deadLettersCmd.PersistentFlags().StringVar(&dlPassword, "password", "", "password for the identity (required)")
	deadLettersCmd.PersistentFlags().String("otp", "", otpFlagHelp)

	deadLettersListCmd.Flags().StringVarP(&dlTenant, "tenant", "t", "", "only this tenant's records (ID or visible name)")
	// 🔑 THE VOCABULARY IS DERIVED, NOT TYPED OUT. This help used to carry its own copy of
	// the kind list, which was already one short the moment a fourth kind was added — and
	// the symptom is an operator being told a real filter value does not exist, on the one
	// surface whose job is to help them find what failed.
	deadLettersListCmd.Flags().StringVar(&dlKind, "kind", "",
		"only this kind: "+strings.Join(deadletter.Kinds(), ", "))
	deadLettersListCmd.Flags().StringVar(&dlSource, "source", "", "only records written by this functional area")
	deadLettersListCmd.Flags().StringVar(&dlSince, "since", "",
		"only records from this RFC3339 time onward (e.g. 2026-09-04T00:00:00Z)")
	deadLettersListCmd.Flags().IntVar(&dlPageSize, "page", 50, "records per server round-trip")
	deadLettersListCmd.Flags().IntVar(&dlPages, "pages", 4, "how many pages to fetch before stopping")

	deadLettersListCmd.Flags().StringVarP(&dlOutput, "output", "o", "table", "output format: table or json")

	deadLettersCmd.AddCommand(deadLettersListCmd)
	rootCmd.AddCommand(deadLettersCmd)
}

func runDeadLettersList(cmd *cobra.Command, args []string) error {
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return err
	}
	if dlEmail == "" || dlPassword == "" {
		return fmt.Errorf("--email and --password are required")
	}
	if dlOutput != "table" && dlOutput != "json" {
		return fmt.Errorf("--output must be table or json, not %q", dlOutput)
	}
	if dlPageSize < 1 || dlPages < 1 {
		return fmt.Errorf("--page and --pages must both be at least 1")
	}

	opts := deadletters.Options{
		AdminURL: sim.AdminURL(server, tls),
		Tenant:   dlTenant, Kind: dlKind, Source: dlSource,
		PageSize: dlPageSize, Pages: dlPages,
	}
	if dlSince != "" {
		t, err := time.Parse(time.RFC3339, dlSince)
		if err != nil {
			return fmt.Errorf("--since must be an RFC3339 timestamp (e.g. 2026-09-04T00:00:00Z): %w", err)
		}
		utc := t.UTC()
		opts.Since = &utc
	}

	endpoints := sim.ResolveEndpoints(server, "", "", tls)
	session := apiclient.NewAdminSession(nil, endpoints.UserGraphQL, dlEmail, dlPassword, recordedEndpointVersions(cmd, opts.AdminURL)...).WithOTP(otpFunc(otpFlag(cmd)))
	if opts.Tenant, err = resolveAdminTenant(cmd, session, opts.AdminURL, opts.Tenant); err != nil {
		return err
	}

	// 🔴 NO SUPERUSER PRE-CHECK HERE, and an earlier version had one. The server gates
	// this on audit:read, which is deliberately grantable on a non-superuser system role —
	// "an operator who may read the instance audit journal" — so a superuser check would
	// refuse people the server would authorize, with a message telling them something
	// untrue about why. The server's own refusal is the right one; it is also the only one
	// that stays correct when the authority is regranted.
	ctx := context.Background()
	sum, err := deadletters.Run(ctx, session, opts)
	if err != nil {
		return err
	}
	if dlOutput == "json" {
		return deadletters.PrintJSON(cmd.OutOrStdout(), sum)
	}
	deadletters.Print(cmd.OutOrStdout(), opts, sum)
	return nil
}

// resolveAdminTenant resolves the --tenant filter of a command that holds an instance-admin session and
// no tenant: the registry comes from that session and the choice is the one chooseTenant makes, so a
// name, an exact ID and a stale ID behave as they do everywhere else.
func resolveAdminTenant(cmd *cobra.Command, session *userclient.AdminSession, adminURL, selection string) (string, error) {
	if strings.TrimSpace(selection) == "" {
		return selection, nil
	}
	var registry struct{ Tenants []userclient.Membership }
	if err := session.Query(adminContext(cmd), adminURL, `{tenants{tenant:token tenantName:name}}`, nil, &registry); err != nil {
		registry.Tenants = nil
	}
	return chooseTenant(cmd, selection, registry.Tenants, false)
}

func adminContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}
