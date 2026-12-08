// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/failedevents"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

const (
	failedEventReplayAvailable   = false
	failedEventReplayUnavailable = "Failed-event replay is not available in this release"
	failedEventReplayPlanned     = "It is planned for a later release."
)

func init() {
	var opts failedevents.ReplayOptions
	var since, until, output string
	cmd := &cobra.Command{
		Use:          "replay",
		Short:        failedEventReplayUnavailable,
		Long:         failedEventReplayUnavailable + ", including dry runs. " + failedEventReplayPlanned,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !failedEventReplayAvailable {
				return errors.New(failedEventReplayUnavailable + ". " + failedEventReplayPlanned)
			}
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
	f.BoolVar(&opts.DryRun, "dry-run", false, "preview a replay (unavailable in this release)")
	f.StringVar(&opts.RequestID, "request-id", "", "reuse this ID with the same selectors to recover an earlier submission")
	f.StringVarP(&output, "output", "o", "table", "output format (table or json)")
	eventsFailedCmd.AddCommand(cmd)
}

func runFailedReplay(cmd *cobra.Command, opts failedevents.ReplayOptions, output string) error {
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return err
	}
	if strings.TrimSpace(evTenant) == "" || evEmail == "" || evPassword == "" {
		return fmt.Errorf("--tenant, --email and --password are required")
	}
	if output != "table" && output != "json" {
		return fmt.Errorf("--output must be table or json")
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
	client := apiclient.NewTenantSession(nil, endpoints.UserGraphQL, evEmail, evPassword, evTenant, recordedEndpointVersions(cmd, opts.Endpoint)...).
		WithOTP(otpFunc(otpFlag(cmd)))
	ctx := cmd.Context()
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
	if output == "json" {
		return failedevents.PrintJSON(cmd.OutOrStdout(), result)
	}
	return failedevents.PrintReplay(cmd.OutOrStdout(), result)
}
