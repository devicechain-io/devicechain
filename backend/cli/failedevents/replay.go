// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package failedevents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

type ReplayOptions struct {
	Options
	IDs        []string
	SourceArea string
	RequestID  string
	DryRun     bool
}

type ReplayResult struct {
	ID        string        `json:"id"`
	DryRun    bool          `json:"dryRun"`
	Truncated bool          `json:"truncated"`
	Complete  bool          `json:"complete"`
	Counts    []ReplayCount `json:"counts"`
	Items     []ReplayItem  `json:"items"`
}

// ReplaySummary is a replay job without its events.
type ReplaySummary struct {
	ID          string        `json:"id"`
	CreatedAt   string        `json:"createdAt"`
	RequestedBy string        `json:"requestedBy"`
	Complete    bool          `json:"complete"`
	Counts      []ReplayCount `json:"counts"`
}

type ReplayCount struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}

type ReplayItem struct {
	FailureID          string `json:"failureId"`
	Status             string `json:"status"`
	DetailCode         string `json:"detailCode"`
	OriginalReason     string `json:"originalReason"`
	OriginalReasonCode *int   `json:"originalReasonCode"`
	NewReason          string `json:"newReason"`
	NewReasonCode      *int   `json:"newReasonCode"`
}

const replayFields = `id dryRun truncated complete counts { status count }
	items { failureId status detailCode originalReason originalReasonCode newReason newReasonCode }`

const replayMutation = `mutation ReplayFailedEvents($input: ReplayFailedEventsInput!) {
	replayFailedEvents(input: $input) { ` + replayFields + ` }
}`

const replayStatusQuery = `query FailedEventReplay($id: ID!) {
	failedEventReplay(id: $id) { ` + replayFields + ` }
}`

const replayAvailableQuery = `query FailedEventReplayAvailable { failedEventReplayAvailable }`

const replaysQuery = `query FailedEventReplays($limit: Int!) {
	failedEventReplays(limit: $limit) { id createdAt requestedBy complete counts { status count } }
}`

// ReplayAvailable asks whether the instance accepts replays now.
func ReplayAvailable(ctx context.Context, client Client, endpoint string) (bool, error) {
	var out struct{ FailedEventReplayAvailable bool }
	err := client.Query(ctx, endpoint, replayAvailableQuery, nil, &out)
	return out.FailedEventReplayAvailable, replayServerError(err)
}

// RecentReplays lists the tenant's newest replay jobs.
func RecentReplays(ctx context.Context, client Client, endpoint string, limit int) ([]ReplaySummary, error) {
	out := struct{ FailedEventReplays []ReplaySummary }{FailedEventReplays: []ReplaySummary{}}
	err := client.Query(ctx, endpoint, replaysQuery, map[string]any{"limit": limit}, &out)
	return out.FailedEventReplays, replayServerError(err)
}

func Replay(ctx context.Context, client Client, opts ReplayOptions) (ReplayResult, error) {
	input := map[string]any{"limit": opts.Limit, "dryRun": opts.DryRun}
	if len(opts.IDs) > 0 {
		ids := make([]any, len(opts.IDs))
		for i, id := range opts.IDs {
			ids[i] = id
		}
		input["ids"] = ids
	}
	for key, value := range map[string]string{
		"reason": opts.Reason, "deviceToken": opts.Device, "sourceArea": opts.SourceArea, "requestId": opts.RequestID,
	} {
		if value != "" {
			input[key] = value
		}
	}
	if opts.Since != nil {
		input["since"] = opts.Since.Format(time.RFC3339Nano)
	}
	if opts.Until != nil {
		input["until"] = opts.Until.Format(time.RFC3339Nano)
	}
	var out struct{ ReplayFailedEvents ReplayResult }
	err := client.Query(ctx, opts.Endpoint, replayMutation, map[string]any{"input": input}, &out)
	return out.ReplayFailedEvents, replayServerError(err)
}

func ReplayStatus(ctx context.Context, client Client, endpoint, id string) (*ReplayResult, error) {
	var out struct{ FailedEventReplay *ReplayResult }
	err := client.Query(ctx, endpoint, replayStatusQuery, map[string]any{"id": id}, &out)
	return out.FailedEventReplay, replayServerError(err)
}

// replayServerError recognises an event-management that predates replay from the
// refusal's messages, which userclient keeps for matching but never prints.
func replayServerError(err error) error {
	var messages []string
	var gql *userclient.GraphQLError
	var unsupported *userclient.UnsupportedFeatureError
	switch {
	case errors.As(err, &gql):
		messages = gql.Messages
	case errors.As(err, &unsupported):
		messages = unsupported.Messages
	}
	for _, message := range messages {
		if strings.Contains(message, `Cannot query field "failedEventReplayAvailable" on type "Query"`) ||
			strings.Contains(message, `Cannot query field "failedEventReplays" on type "Query"`) {
			return errors.New("this instance does not support failed-event replay; it needs event-management v2.1 or later")
		}
		if strings.Contains(message, `Cannot query field "replayFailedEvents" on type "Mutation"`) ||
			strings.Contains(message, `Cannot query field "failedEventReplay" on type "Query"`) ||
			strings.Contains(message, `Unknown type "ReplayFailedEventsInput"`) {
			return errors.New("failed-event replay requires an upgraded event-management API (v1.12 or later)")
		}
	}
	return err
}

func PrintReplay(w io.Writer, result ReplayResult) error {
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "FAILURE ID\tSTATUS\tDETAIL\tORIGINAL REASON\tNEW REASON")
	for _, item := range result.Items {
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", item.FailureID, item.Status, item.DetailCode, item.OriginalReason, item.NewReason)
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if result.Truncated {
		_, err := fmt.Fprintln(w, "More failures matched than this request could include.")
		return err
	}
	return nil
}

// PrintReplays prints one line per job, with its outcomes in the order the server counts them.
func PrintReplays(w io.Writer, jobs []ReplaySummary) error {
	if len(jobs) == 0 {
		_, err := fmt.Fprintln(w, "No replay jobs.")
		return err
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "JOB\tSUBMITTED\tBY\tCOMPLETE\tRESULTS")
	for _, job := range jobs {
		counts := make([]string, len(job.Counts))
		for i, c := range job.Counts {
			counts[i] = fmt.Sprintf("%s=%d", c.Status, c.Count)
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%t\t%s\n", job.ID, job.CreatedAt, job.RequestedBy, job.Complete, strings.Join(counts, " "))
	}
	return table.Flush()
}
