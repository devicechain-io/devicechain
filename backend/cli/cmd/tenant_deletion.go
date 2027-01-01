// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/deletions"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

var (
	tdEmail    string
	tdPassword string
	tdWait     bool
	tdUntil    string
	tdTimeout  time.Duration
	tdEvery    time.Duration
	tdEpoch    string
	tdOutput   string
)

var tenantDeletionCmd = &cobra.Command{
	Use:   "tenant-deletion",
	Short: "Check whether a deleted tenant's data is established as erased",
}

var tenantDeletionStatusCmd = &cobra.Command{
	Use:   "status <token>",
	Short: "Report a tenant deletion's outcome; exit non-zero unless the data is erased",
	Long: `Report the outcome of a tenant deletion, and exit non-zero unless the tenant's data is
established as erased.

"Erased" is the platform's own claim, read from the deletion record: every storage system has
reported clean and has stayed clean for the settle window. It is not inferred here from an empty
list of blockers. It comes before the deletion completes. Completion also waits for the
quarantine period (12 hours by default). Use --wait --until complete for final confirmation.
The deleted tenant's token is permanently retired.

-o json prints the deletion record as JSON on stdout (progress and errors go to stderr); the
exit status is unchanged.

With --wait the command polls until the target is reached, and exits non-zero if --timeout passes
first. A tenant with no deletion record is an error, never a success.

A token can have multiple deletion records from before the upgrade. A tenant
that is being deleted is bound to its own deletion (its current epoch); a tenant that is not being
deleted is an error; and once the tenant is gone, the newest completed deletion of the token is
reported with its epoch printed. Pass --epoch to bind to one specific deletion regardless.

The erased claim is as of the latest pass and is withdrawn if data reappears; it is final only
when the deletion completes. The output shows when it was last verified.

This reads the operator plane and authenticates as an identity, not as a tenant.`,
	Example: `  dcctl tenant-deletion status acme --email ops@example.com --password '<password>'
  dcctl tenant-deletion status acme --wait --timeout 1h --email ops@example.com --password '<password>'
  dcctl tenant-deletion status acme --wait --timeout 13h --until complete -o json --email ops@example.com --password '<password>'`,
	Args:         cobra.ExactArgs(1),
	RunE:         runTenantDeletionStatus,
	SilenceUsage: true,
}

func init() {
	tenantDeletionCmd.PersistentFlags().StringP("server", "s", "localhost", "instance host for platform API calls")
	addInstanceTargetFlags(tenantDeletionCmd)
	tenantDeletionCmd.PersistentFlags().Bool("tls", false, "use https for platform endpoints")
	tenantDeletionCmd.PersistentFlags().StringVar(&tdEmail, "email", "", "identity to authenticate as (required)")
	tenantDeletionCmd.PersistentFlags().StringVar(&tdPassword, "password", "", "password for the identity (required)")
	tenantDeletionCmd.PersistentFlags().String("otp", "", otpFlagHelp)

	tenantDeletionStatusCmd.Flags().BoolVar(&tdWait, "wait", false, "poll until the target is reached")
	tenantDeletionStatusCmd.Flags().StringVar(&tdUntil, "until", string(deletions.TargetErased),
		"required result: erased (data established as gone) or complete (erasure finalized)")
	tenantDeletionStatusCmd.Flags().StringVar(&tdEpoch, "epoch", "",
		"bind to the deletion at exactly this epoch (RFC 3339, as printed by this command)")
	tenantDeletionStatusCmd.Flags().StringVarP(&tdOutput, "output", "o", "table", "output format: table or json")
	tenantDeletionStatusCmd.Flags().DurationVar(&tdTimeout, "timeout", 30*time.Minute, "how long --wait polls before giving up")
	tenantDeletionStatusCmd.Flags().DurationVar(&tdEvery, "interval", 10*time.Second, "how often --wait polls")

	tenantDeletionCmd.AddCommand(tenantDeletionStatusCmd)
	rootCmd.AddCommand(tenantDeletionCmd)
}

func runTenantDeletionStatus(cmd *cobra.Command, args []string) error {
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return err
	}
	if tdEmail == "" || tdPassword == "" {
		return fmt.Errorf("--email and --password are required")
	}
	target := deletions.Target(tdUntil)
	if target != deletions.TargetErased && target != deletions.TargetComplete {
		return fmt.Errorf("--until must be %q or %q", deletions.TargetErased, deletions.TargetComplete)
	}
	if tdOutput != "table" && tdOutput != "json" {
		return fmt.Errorf("--output must be table or json, not %q", tdOutput)
	}
	if tdEvery <= 0 || tdTimeout <= 0 {
		return fmt.Errorf("--interval and --timeout must be positive")
	}
	adminURL := sim.AdminURL(server, tls)
	endpoints := sim.ResolveEndpoints(server, "", "", tls)
	session := apiclient.NewAdminSession(nil, endpoints.UserGraphQL, tdEmail, tdPassword, recordedEndpointVersions(cmd, adminURL)...).WithOTP(otpFunc(otpFlag(cmd)))
	return tenantDeletionStatus(cmd.Context(), cmd, session, adminURL, args[0], tdEpoch, target)
}

// tenantDeletionStatus is the command body over an injectable client.
func tenantDeletionStatus(ctx context.Context, cmd *cobra.Command, c deletions.Client,
	adminURL, token, epoch string, target deletions.Target) error {
	if ctx == nil {
		ctx = context.Background()
	}
	out := cmd.OutOrStdout()
	asJSON := tdOutput == "json"
	// With -o json stdout carries the deletion record and nothing else, so progress goes to stderr.
	progress := out
	if asJSON {
		progress = cmd.ErrOrStderr()
	}
	var d *deletions.Deletion
	var err error
	if tdWait {
		wctx, cancel := context.WithTimeout(ctx, tdTimeout)
		defer cancel()
		d, err = deletions.Wait(wctx, c, adminURL, token, epoch, target, tdEvery, func(p *deletions.Deletion) {
			fmt.Fprintf(progress, "waiting: %s\n", p.Awaiting)
		})
	} else {
		d, err = deletions.Lookup(ctx, c, adminURL, token, epoch)
		if err == nil && d == nil {
			err = fmt.Errorf("no deletion record for tenant %q: it was never deleted, or the token is not spelled as stored", token)
		}
	}
	if d != nil {
		if asJSON {
			if jerr := deletions.PrintJSON(out, d); jerr != nil && err == nil {
				err = jerr
			}
		} else {
			deletions.Print(out, d)
		}
	}
	if err != nil {
		return err
	}
	if !deletions.Reached(d, target) {
		return fmt.Errorf("tenant %q is not %s", token, target)
	}
	return nil
}
