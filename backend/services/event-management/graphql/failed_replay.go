// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	gql "github.com/graph-gophers/graphql-go"
)

type ReplayFailedEventsInput struct {
	IDs         *[]gql.ID
	Reason      *string
	DeviceToken *string
	SourceArea  *string
	Since       *string
	Until       *string
	Limit       int32
	DryRun      bool
	RequestID   *gql.ID
}

func replayClaims(ctx context.Context) (*auth.Claims, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	c, _ := auth.ClaimsFromContext(ctx)
	tenant, _ := core.TenantFromContext(ctx)
	if c == nil || c.TokenType != auth.TokenTypeAccess || tenant == "" || c.Tenant != tenant || c.Subject == "" {
		return nil, errors.New("failed-event replay requires a verified tenant access token")
	}
	return c, nil
}

func normalizeReplay(in ReplayFailedEventsInput, now time.Time) (processor.ReplaySelection, string, error) {
	var selection processor.ReplaySelection
	invalid := func(message string) (processor.ReplaySelection, string, error) {
		return selection, "", integrity.NewRefusal(integrity.ClassInvalid, message)
	}
	if in.Limit < 1 || in.Limit > model.MaxReplayItems {
		return invalid("limit must be between 1 and 100")
	}
	if in.IDs != nil {
		if len(*in.IDs) > model.MaxReplayItems {
			return invalid("at most 100 IDs may be supplied")
		}
		seen := make(map[string]bool)
		for _, id := range *in.IDs {
			key := string(id)
			if key == "" || model.SanitizeFailedEventText(key, 128) != key {
				return invalid("failure IDs must be nonempty and at most 128 bytes")
			}
			if !seen[key] {
				selection.IDs = append(selection.IDs, key)
				seen[key] = true
			}
		}
	}
	if len(selection.IDs) == 0 && in.Reason == nil && in.DeviceToken == nil && in.SourceArea == nil &&
		in.Since == nil && in.Until == nil {
		return invalid("supply at least one replay selector")
	}
	if in.SourceArea != nil && (strings.TrimSpace(*in.SourceArea) == "" || model.SanitizeFailedEventText(*in.SourceArea, 64) != *in.SourceArea) {
		return invalid("sourceArea must be nonempty and at most 64 bytes")
	}
	if in.DeviceToken != nil && strings.TrimSpace(*in.DeviceToken) == "" {
		return invalid("deviceToken must be nonempty")
	}
	if !in.DryRun && (in.RequestID == nil || strings.TrimSpace(string(*in.RequestID)) == "" ||
		model.SanitizeFailedEventText(string(*in.RequestID), 128) != string(*in.RequestID)) {
		return invalid("live replay requires a nonempty requestId of at most 128 bytes")
	}

	// Canonicalize the caller's instants before applying the moving read floor. A retry
	// with identical selectors must identify the same job even on a different day.
	criteria, err := toFailedEventCriteria(FailedEventSearchCriteriaInput{
		Reason: in.Reason, DeviceToken: in.DeviceToken, Since: in.Since, Until: in.Until,
	}, time.Time{})
	if err != nil {
		return selection, "", err
	}
	if in.Since == nil {
		criteria.Since = nil
	} else {
		since := criteria.Since.UTC()
		criteria.Since = &since
	}
	if criteria.Until != nil {
		until := criteria.Until.UTC()
		criteria.Until = &until
	}
	if criteria.Since != nil && criteria.Until != nil && criteria.Since.After(*criteria.Until) {
		return invalid("since must be at or before until")
	}
	selection.Criteria, selection.SourceArea, selection.Limit = criteria, in.SourceArea, int(in.Limit)
	selection.Criteria.KnownReasons = nil
	normalized, err := json.Marshal(selection)
	selection.Criteria.KnownReasons = model.KnownReasonCodes()
	floor := readFloor(now)
	if selection.Criteria.Since == nil || selection.Criteria.Since.Before(floor) {
		selection.Criteria.Since = &floor
	}
	return selection, string(normalized), err
}

func (r *SchemaResolver) ReplayFailedEvents(ctx context.Context, args struct{ Input ReplayFailedEventsInput }) (*FailedEventReplayResolver, error) {
	claims, err := replayClaims(ctx)
	if err != nil {
		return nil, err
	}
	if r.Replay == nil {
		return nil, errors.New(config.FailedEventReplayUnavailableMessage)
	}
	selection, selectors, err := normalizeReplay(args.Input, time.Now())
	if err != nil {
		return nil, err
	}
	if !gqlcore.TakeRequestBudget(ctx, "failed-event replay", model.MaxReplayItems, selection.Limit) {
		return nil, errors.New("a GraphQL request may inspect at most 100 failed-event candidates")
	}
	var requestID string
	if args.Input.RequestID != nil {
		requestID = string(*args.Input.RequestID)
	}
	job, items, err := r.Replay.Submit(ctx, selection, model.ReplayJob{
		RequestID: requestID, Selectors: selectors, Actor: claims.Subject,
	}, args.Input.DryRun)
	if err != nil {
		return nil, err
	}
	return &FailedEventReplayResolver{job: job, items: items, dryRun: args.Input.DryRun}, nil
}

func (r *SchemaResolver) FailedEventReplay(ctx context.Context, args struct{ ID gql.ID }) (*FailedEventReplayResolver, error) {
	if _, err := replayClaims(ctx); err != nil {
		return nil, err
	}
	job, items, err := r.GetApi(ctx).ReplayStatus(ctx, string(args.ID))
	if job == nil || err != nil {
		return nil, err
	}
	return &FailedEventReplayResolver{job: job, items: items}, nil
}

func (r *SchemaResolver) FailedEventReplayAvailable(ctx context.Context) (bool, error) {
	if _, err := replayClaims(ctx); err != nil {
		return false, err
	}
	return r.Replay != nil && r.Replay.Unavailable == nil, nil
}

func (r *SchemaResolver) FailedEventReplays(ctx context.Context, args struct{ Limit int32 }) ([]*FailedEventReplaySummaryResolver, error) {
	if _, err := replayClaims(ctx); err != nil {
		return nil, err
	}
	if args.Limit < 1 || args.Limit > 50 {
		return nil, integrity.NewRefusal(integrity.ClassInvalid, "limit must be between 1 and 50")
	}
	jobs, counts, err := r.GetApi(ctx).RecentReplays(ctx, int(args.Limit))
	if err != nil {
		return nil, err
	}
	byJob := make(map[string]map[string]int32, len(jobs))
	for _, c := range counts {
		if byJob[c.JobID] == nil {
			byJob[c.JobID] = make(map[string]int32)
		}
		byJob[c.JobID][c.Status] = c.Items
	}
	return mapResolvers(jobs, func(job model.ReplayJob) *FailedEventReplaySummaryResolver {
		return &FailedEventReplaySummaryResolver{job: job, counts: byJob[job.ID]}
	}), nil
}

type FailedEventReplaySummaryResolver struct {
	job    model.ReplayJob
	counts map[string]int32
}

func (r *FailedEventReplaySummaryResolver) ID() gql.ID          { return gql.ID(r.job.ID) }
func (r *FailedEventReplaySummaryResolver) RequestedBy() string { return r.job.Actor }
func (r *FailedEventReplaySummaryResolver) Complete() bool      { return r.counts[model.ReplayPending] == 0 }
func (r *FailedEventReplaySummaryResolver) CreatedAt() string {
	return r.job.CreatedAt.UTC().Format(time.RFC3339Nano)
}
func (r *FailedEventReplaySummaryResolver) Counts() []*FailedEventReplayCountResolver {
	return replayCounts(r.counts)
}

type FailedEventReplayResolver struct {
	job    *model.ReplayJob
	items  []model.ReplayItem
	dryRun bool
}

func (r *FailedEventReplayResolver) ID() *gql.ID {
	if r.job.ID == "" {
		return nil
	}
	id := gql.ID(r.job.ID)
	return &id
}

func (r *FailedEventReplayResolver) DryRun() bool    { return r.dryRun }
func (r *FailedEventReplayResolver) Truncated() bool { return r.job.Truncated }
func (r *FailedEventReplayResolver) Complete() bool {
	return !slices.ContainsFunc(r.items, func(item model.ReplayItem) bool { return item.Status == model.ReplayPending })
}

type FailedEventReplayCountResolver struct {
	status string
	count  int32
}

func (r *FailedEventReplayCountResolver) Status() string { return r.status }
func (r *FailedEventReplayCountResolver) Count() int32   { return r.count }

func (r *FailedEventReplayResolver) Counts() []*FailedEventReplayCountResolver {
	counts := make(map[string]int32)
	for _, item := range r.items {
		counts[item.Status]++
	}
	return replayCounts(counts)
}

func replayCounts(counts map[string]int32) []*FailedEventReplayCountResolver {
	out := make([]*FailedEventReplayCountResolver, 0, len(counts))
	for _, status := range []string{model.ReplayReplayed, model.ReplayDuplicate, model.ReplayStillFailing,
		model.ReplayNotReplayable, model.ReplayPayloadGone, model.ReplayWouldReplay, model.ReplayUnavailable, model.ReplayPending} {
		if count := counts[status]; count != 0 {
			out = append(out, &FailedEventReplayCountResolver{status: status, count: count})
		}
	}
	return out
}

func (r *FailedEventReplayResolver) Items() []*FailedEventReplayItemResolver {
	return mapResolvers(r.items, func(m model.ReplayItem) *FailedEventReplayItemResolver {
		return &FailedEventReplayItemResolver{m: m}
	})
}

type FailedEventReplayItemResolver struct{ m model.ReplayItem }

func (r *FailedEventReplayItemResolver) FailureID() gql.ID          { return gql.ID(r.m.FailureID) }
func (r *FailedEventReplayItemResolver) Status() string             { return r.m.Status }
func (r *FailedEventReplayItemResolver) DetailCode() string         { return r.m.DetailCode }
func (r *FailedEventReplayItemResolver) OriginalReasonCode() *int32 { return r.m.OriginalReason }
func (r *FailedEventReplayItemResolver) NewReasonCode() *int32      { return r.m.NewReason }

func (r *FailedEventReplayItemResolver) OriginalReason() *string {
	return replayReasonName(r.m.OriginalReason)
}

func (r *FailedEventReplayItemResolver) NewReason() *string {
	return replayReasonName(r.m.NewReason)
}

func replayReasonName(code *int32) *string {
	if code == nil {
		return nil
	}
	name := reasonEnum(*code)
	return &name
}
