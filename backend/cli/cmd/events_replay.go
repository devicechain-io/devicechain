// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dcctl/failedevents"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

func init() {
	var opts failedevents.ReplayOptions
	var since, until, output string
	cmd := &cobra.Command{
		Use:   "replay",
		Short: "Replay failed events into a tenant's history (Preview)",
		Long: `Replay failed events into a tenant's history, after the cause of the failure is corrected.

Preview. Off until an operator runs "dcctl upgrade PROVIDER INSTANCE --failed-event-replay".
The command first asks the instance whether it accepts replays and stops before sending
anything when it does not, dry runs included. Only events that failed after replay was
switched on can be replayed.

At least one selector is required, and all selectors must match. Use --dry-run to see what
would happen to each event. A submitted job is followed until every event has a result; its
ID is printed first, so "dcctl events failed replays JOB" can show it again.

To recover a submission whose answer was lost, repeat it with the same --request-id and the
same selectors. --since and --until must be RFC3339 times in both runs: a duration such as
6h means another time on every run, and the repeat is refused.

It needs device:write on the tenant, and is refused for a member whose access is limited
to some customers.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			input := opts
			for flag, value := range map[string]string{"since": since, "until": until} {
				if value == "" {
					continue
				}
				instant, err := parseWhen(flag, value)
				if err != nil {
					return err
				}
				if flag == "since" {
					input.Since = &instant
				} else {
					input.Until = &instant
				}
			}
			return runFailedReplay(cmd, input, output)
		},
	}
	f := cmd.Flags()
	f.StringArrayVar(&opts.IDs, "id", nil, "opaque failure ID (repeatable)")
	f.StringVar(&opts.Reason, "reason", "", "filter by failure reason")
	f.StringVar(&opts.Device, "device", "", "filter by the claimed device token")
	f.StringVar(&opts.SourceArea, "source-area", "", "filter by the service that recorded the failure")
	f.StringVar(&since, "since", "", "include failures since an RFC3339 time or relative duration")
	f.StringVar(&until, "until", "", "include failures until an RFC3339 time or relative duration")
	f.IntVar(&opts.Limit, "limit", 100, "maximum candidates (1–100)")
	f.BoolVar(&opts.DryRun, "dry-run", false, "report what would happen to each event without replaying it")
	f.StringVar(&opts.RequestID, "request-id", "", "reuse this ID with the same selectors to recover an earlier submission; --since and --until must be RFC3339 times, not durations")
	f.StringVarP(&output, "output", "o", "table", "output format (table or json)")
	eventsFailedCmd.AddCommand(cmd, newFailedReplaysCommand())
}

func newFailedReplaysCommand() *cobra.Command {
	var limit int
	var output string
	cmd := &cobra.Command{
		Use:   "replays [JOB]",
		Short: "List a tenant's recent replay jobs, or show one (Preview)",
		Long: `List a tenant's recent failed-event replay jobs, newest first. With a job ID, show what
happened to each event in that job.

Preview. Stored jobs stay readable while the instance does not accept new replays.

It needs device:write on the tenant, and is refused for a member whose access is limited
to some customers.`,
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			server, tls, err := targetFlags(cmd)
			if err != nil {
				return err
			}
			if err := checkReplayFlags(output); err != nil {
				return err
			}
			if limit < 1 || limit > 50 {
				return fmt.Errorf("--limit must be from 1 to 50")
			}
			if len(args) == 1 && cmd.Flags().Changed("limit") {
				return fmt.Errorf("--limit applies to the list and not to a single job")
			}
			endpoint := sim.EventManagementGraphQL(server, tls)
			client, err := pinnedTenantSession(cmd, server, tls, sim.ResolveEndpoints(server, "", "", tls).UserGraphQL,
				evEmail, evPassword, &evTenant, false, recordedEndpointVersions(cmd, endpoint)...)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				job, err := failedevents.ReplayStatus(cmd.Context(), client, endpoint, args[0])
				if err != nil {
					return err
				}
				if job == nil {
					return fmt.Errorf("replay job %s could not be found", args[0])
				}
				return printReplayResult(cmd, output, *job)
			}
			jobs, err := failedevents.RecentReplays(cmd.Context(), client, endpoint, limit)
			if err != nil {
				return err
			}
			if output == "json" {
				return failedevents.PrintJSON(cmd.OutOrStdout(), jobs)
			}
			return failedevents.PrintReplays(cmd.OutOrStdout(), jobs)
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 10, "most jobs to list (1–50)")
	cmd.Flags().StringVarP(&output, "output", "o", "table", "output format (table or json)")
	return cmd
}

func checkReplayFlags(output string) error {
	if strings.TrimSpace(evTenant) == "" || evEmail == "" || evPassword == "" {
		return fmt.Errorf("--tenant, --email and --password are required")
	}
	if output != "table" && output != "json" {
		return fmt.Errorf("--output must be table or json")
	}
	return nil
}

func printReplayResult(cmd *cobra.Command, output string, result failedevents.ReplayResult) error {
	if output == "json" {
		return failedevents.PrintJSON(cmd.OutOrStdout(), result)
	}
	return failedevents.PrintReplay(cmd.OutOrStdout(), result)
}

func runFailedReplay(cmd *cobra.Command, opts failedevents.ReplayOptions, output string) error {
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return err
	}
	if err := checkReplayFlags(output); err != nil {
		return err
	}
	if opts.Limit < 1 || opts.Limit > 100 || len(opts.IDs) > 100 {
		return fmt.Errorf("--limit and --id accept at most 100 candidates and --limit must be positive")
	}
	if len(opts.IDs) == 0 && opts.Reason == "" && opts.Device == "" && opts.SourceArea == "" &&
		opts.Since == nil && opts.Until == nil {
		return fmt.Errorf("provide at least one replay selector")
	}
	if opts.Reason != "" {
		opts.Reason, err = failedevents.NormalizeReason(opts.Reason)
		if err != nil {
			return err
		}
	}
	if !opts.DryRun && opts.RequestID == "" {
		opts.RequestID = rand.Text()
	}
	opts.Endpoint = sim.EventManagementGraphQL(server, tls)
	endpoints := sim.ResolveEndpoints(server, "", "", tls)
	client, err := pinnedTenantSession(cmd, server, tls, endpoints.UserGraphQL, evEmail, evPassword, &evTenant, !opts.DryRun,
		recordedEndpointVersions(cmd, opts.Endpoint)...)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	available, err := failedevents.ReplayAvailable(ctx, client, opts.Endpoint)
	if err != nil {
		return err
	}
	if !available {
		return errors.New("failed-event replay is switched off on this instance; nothing was replayed")
	}
	result, err := failedevents.Replay(ctx, client, opts)
	if !opts.DryRun {
		if result.ID != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Replay job %s (request %s)\n", result.ID, opts.RequestID)
		} else if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Replay request %s\n", opts.RequestID)
		}
	}
	if err != nil {
		return err
	}
	for !result.Complete && !opts.DryRun {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		current, err := failedevents.ReplayStatus(ctx, client, opts.Endpoint, result.ID)
		if err != nil {
			return err
		}
		if current == nil {
			return fmt.Errorf("replay job %s could not be found", result.ID)
		}
		result = *current
	}
	return printReplayResult(cmd, output, result)
}
