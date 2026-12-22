// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/rdb"
	gql "github.com/graph-gophers/graphql-go"
)

// GraphQL representation of the relationship anchor input. The target is named by
// its stable per-tenant token (ADR-044), not a device-management row id.
type EventAnchorInput struct {
	Type  string
	Token string
}

// GraphQL representation of the event search criteria input.
type EventSearchCriteriaInput struct {
	IncludeTotal *bool
	PageNumber   int32
	PageSize     int32
	DeviceToken  *string
	EventTypes   *[]int32
	StartTime    *string
	EndTime      *string
	Anchor       *EventAnchorInput
}

// Convert a GraphQL criteria input into the model search criteria.
func toEventSearchCriteria(in EventSearchCriteriaInput) (model.EventSearchCriteria, error) {
	criteria := model.EventSearchCriteria{
		IncludeTotal: in.IncludeTotal,
		Pagination: rdb.Pagination{
			PageNumber: in.PageNumber,
			PageSize:   in.PageSize,
		},
	}

	if in.DeviceToken != nil {
		criteria.DeviceToken = in.DeviceToken
	}

	if in.EventTypes != nil {
		types := make([]eventtype.EventType, 0, len(*in.EventTypes))
		for _, t := range *in.EventTypes {
			types = append(types, eventtype.EventType(t))
		}
		criteria.EventTypes = types
	}

	if in.StartTime != nil {
		t, err := time.Parse(time.RFC3339, *in.StartTime)
		if err != nil {
			return criteria, err
		}
		criteria.StartTime = &t
	}

	if in.EndTime != nil {
		t, err := time.Parse(time.RFC3339, *in.EndTime)
		if err != nil {
			return criteria, err
		}
		criteria.EndTime = &t
	}

	if in.Anchor != nil {
		if !model.IsAnchorType(in.Anchor.Type) {
			return criteria, fmt.Errorf("unknown anchor type %q", in.Anchor.Type)
		}
		atype := in.Anchor.Type
		atoken := in.Anchor.Token
		criteria.AnchorType = &atype
		criteria.AnchorToken = &atoken
	}

	return criteria, nil
}

// GraphQL representation of the measurement aggregation criteria input.
type MeasurementAggregationCriteriaInput struct {
	DeviceToken     *string
	Name            *string
	EventTypes      *[]int32
	StartTime       *string
	EndTime         *string
	Anchor          *EventAnchorInput
	IntervalSeconds int32
}

// Convert a GraphQL aggregation criteria input into the model criteria.
func toMeasurementAggregationCriteria(in MeasurementAggregationCriteriaInput) (model.MeasurementAggregationCriteria, error) {
	criteria := model.MeasurementAggregationCriteria{
		Name:            in.Name,
		IntervalSeconds: int64(in.IntervalSeconds),
	}

	if in.IntervalSeconds < 1 {
		return criteria, fmt.Errorf("intervalSeconds must be >= 1")
	}

	if in.DeviceToken != nil {
		criteria.DeviceToken = in.DeviceToken
	}

	if in.EventTypes != nil {
		types := make([]eventtype.EventType, 0, len(*in.EventTypes))
		for _, t := range *in.EventTypes {
			types = append(types, eventtype.EventType(t))
		}
		criteria.EventTypes = types
	}

	if in.StartTime != nil {
		t, err := time.Parse(time.RFC3339, *in.StartTime)
		if err != nil {
			return criteria, err
		}
		criteria.StartTime = &t
	}

	if in.EndTime != nil {
		t, err := time.Parse(time.RFC3339, *in.EndTime)
		if err != nil {
			return criteria, err
		}
		criteria.EndTime = &t
	}

	if in.Anchor != nil {
		if !model.IsAnchorType(in.Anchor.Type) {
			return criteria, fmt.Errorf("unknown anchor type %q", in.Anchor.Type)
		}
		atype := in.Anchor.Type
		atoken := in.Anchor.Token
		criteria.AnchorType = &atype
		criteria.AnchorToken = &atoken
	}

	return criteria, nil
}

// The five event reads ADMIT scoped callers (ADR-081): a member whose access is limited
// to some customers sees only the events recorded while the device belonged to one of
// them. The resolvers do no filtering of their own and need none — every read is a gorm
// read of an event model under THIS request context, whose claims carry the scope, and
// core/rdb's scope callback adds each model's rule (model/scope_rules.go) to it. That is
// why the request ctx, not a derived tenant-only one, is what reaches the Api: a context
// with a tenant and no claims is unscoped.

// EventsArgs adds cursor continuation only to the base-event search.
type EventsArgs struct {
	Criteria EventSearchCriteriaInput
	After    *string
}

// List base events that match the given criteria.
func (r *SchemaResolver) Events(ctx context.Context, args EventsArgs) (*EventSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.EventRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	criteria, err := toEventSearchCriteria(args.Criteria)
	if err != nil {
		return nil, err
	}
	criteria.After = args.After
	found, err := api.Events(ctx, criteria)
	if err != nil {
		return nil, err
	}
	return &EventSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// List location events that match the given criteria.
//
// Gated on LocationRead — NOT EventRead — because a device's position is a distinct
// capability from its telemetry: knowing where a vehicle or a person is differs in
// kind from knowing how warm it is, and location:read is deliberately absent from
// the read-only viewer baseline so it is only ever held by deliberate grant.
//
// 🔴 The check is location:read ALONE, never "event:read AND location:read". A
// subject granted only location access must be able to read position, and a subject
// holding only event:read must not — an added conjunction would break the first and
// an AuthorizeAny would break the second, quietly restoring the very equivalence the
// separate authority exists to end.
func (r *SchemaResolver) LocationEvents(ctx context.Context, args struct {
	Criteria EventSearchCriteriaInput
}) (*LocationEventSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.LocationRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	criteria, err := toEventSearchCriteria(args.Criteria)
	if err != nil {
		return nil, err
	}
	found, err := api.LocationEvents(ctx, criteria)
	if err != nil {
		return nil, err
	}
	return &LocationEventSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// List measurement events that match the given criteria.
func (r *SchemaResolver) MeasurementEvents(ctx context.Context, args struct {
	Criteria EventSearchCriteriaInput
}) (*MeasurementEventSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.EventRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	criteria, err := toEventSearchCriteria(args.Criteria)
	if err != nil {
		return nil, err
	}
	found, err := api.MeasurementEvents(ctx, criteria)
	if err != nil {
		return nil, err
	}
	return &MeasurementEventSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// Aggregate measurement values into fixed-width time buckets (TimescaleDB
// time_bucket), grouped by measurement name.
func (r *SchemaResolver) BucketedMeasurements(ctx context.Context, args struct {
	Criteria MeasurementAggregationCriteriaInput
}) ([]*MeasurementBucketResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.EventRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	criteria, err := toMeasurementAggregationCriteria(args.Criteria)
	if err != nil {
		return nil, err
	}
	buckets, err := api.BucketedMeasurements(ctx, criteria)
	if err != nil {
		return nil, err
	}
	return mapResolvers(buckets, func(m model.MeasurementBucket) *MeasurementBucketResolver {
		return &MeasurementBucketResolver{M: m, S: r, C: ctx}
	}), nil
}

// List state change (presence transition) events that match the given criteria. Gated on
// EventRead like the other event reads; a scoped caller sees only the transitions recorded
// while the device belonged to one of their customers (StateChangeEvent.ScopedBy).
func (r *SchemaResolver) StateChangeEvents(ctx context.Context, args struct {
	Criteria EventSearchCriteriaInput
	After    *string
}) (*StateChangeEventSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.EventRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	criteria, err := toEventSearchCriteria(args.Criteria)
	if err != nil {
		return nil, err
	}
	criteria.After = args.After
	if args.After != nil && !gql.HasSelectedField(ctx, "pagination.totalRecords") {
		criteria.IncludeTotal = new(false)
	}
	found, err := api.StateChangeEvents(ctx, criteria)
	if err != nil {
		return nil, err
	}
	return &StateChangeEventSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// List alert events that match the given criteria.
func (r *SchemaResolver) AlertEvents(ctx context.Context, args struct {
	Criteria EventSearchCriteriaInput
}) (*AlertEventSearchResultsResolver, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.EventRead); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	criteria, err := toEventSearchCriteria(args.Criteria)
	if err != nil {
		return nil, err
	}
	found, err := api.AlertEvents(ctx, criteria)
	if err != nil {
		return nil, err
	}
	return &AlertEventSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}
