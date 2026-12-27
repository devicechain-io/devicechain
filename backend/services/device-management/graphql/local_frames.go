// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
)

// LocalFrameResolver exposes a local coordinate frame.
type LocalFrameResolver struct{ M model.LocalFrame }

func (r *LocalFrameResolver) Id() gql.ID               { return gql.ID(fmt.Sprint(r.M.ID)) }
func (r *LocalFrameResolver) CreatedAt() *string       { return util.FormatTime(r.M.CreatedAt) }
func (r *LocalFrameResolver) UpdatedAt() *string       { return util.FormatTime(r.M.UpdatedAt) }
func (r *LocalFrameResolver) DeletedAt() *string       { return util.FormatTime(r.M.DeletedAt.Time) }
func (r *LocalFrameResolver) Token() string            { return r.M.Token }
func (r *LocalFrameResolver) Name() *string            { return util.NullStr(r.M.Name) }
func (r *LocalFrameResolver) Description() *string     { return util.NullStr(r.M.Description) }
func (r *LocalFrameResolver) Revision() int32          { return r.M.Revision }
func (r *LocalFrameResolver) Latitude() float64        { return r.M.Latitude }
func (r *LocalFrameResolver) Longitude() float64       { return r.M.Longitude }
func (r *LocalFrameResolver) ElevationMeters() float64 { return r.M.ElevationMeters }
func (r *LocalFrameResolver) YawDegrees() float64      { return r.M.YawDegrees }

// LocalFrameRevisionResolver exposes one placement a frame has had.
type LocalFrameRevisionResolver struct{ M model.LocalFrameRevision }

func (r *LocalFrameRevisionResolver) Revision() int32          { return r.M.Revision }
func (r *LocalFrameRevisionResolver) CreatedAt() *string       { return util.FormatTime(r.M.CreatedAt) }
func (r *LocalFrameRevisionResolver) Latitude() float64        { return r.M.Latitude }
func (r *LocalFrameRevisionResolver) Longitude() float64       { return r.M.Longitude }
func (r *LocalFrameRevisionResolver) ElevationMeters() float64 { return r.M.ElevationMeters }
func (r *LocalFrameRevisionResolver) YawDegrees() float64      { return r.M.YawDegrees }

// LocalFrameSearchResultsResolver exposes one page of frames.
type LocalFrameSearchResultsResolver struct {
	M model.LocalFrameSearchResults
	S *SchemaResolver
	C context.Context
}

func (r *LocalFrameSearchResultsResolver) Results() []*LocalFrameResolver {
	out := make([]*LocalFrameResolver, 0, len(r.M.Results))
	for _, f := range r.M.Results {
		out = append(out, &LocalFrameResolver{M: f})
	}
	return out
}

func (r *LocalFrameSearchResultsResolver) Pagination() *SearchResultsPaginationResolver {
	return &SearchResultsPaginationResolver{M: r.M.Pagination, S: r.S, C: r.C}
}

// LocalFrames lists the tenant's frames.
func (r *SchemaResolver) LocalFrames(ctx context.Context, args struct {
	Criteria model.LocalFrameSearchCriteria
}) (*LocalFrameSearchResultsResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).LocalFrames(ctx, args.Criteria)
	if err != nil {
		return nil, err
	}
	return &LocalFrameSearchResultsResolver{M: *found, S: r, C: ctx}, nil
}

// LocalFramesByToken finds frames by token.
func (r *SchemaResolver) LocalFramesByToken(ctx context.Context, args struct {
	Tokens []string
}) ([]*LocalFrameResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).LocalFramesByToken(ctx, args.Tokens)
	if err != nil {
		return nil, err
	}
	out := make([]*LocalFrameResolver, 0, len(found))
	for _, f := range found {
		out = append(out, &LocalFrameResolver{M: *f})
	}
	return out, nil
}

// LocalFrameRevisions lists the placements a frame has had, newest first.
func (r *SchemaResolver) LocalFrameRevisions(ctx context.Context, args struct {
	Token string
}) ([]*LocalFrameRevisionResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).LocalFrameRevisions(ctx, args.Token)
	if err != nil {
		return nil, err
	}
	out := make([]*LocalFrameRevisionResolver, 0, len(found))
	for _, f := range found {
		out = append(out, &LocalFrameRevisionResolver{M: f})
	}
	return out, nil
}

// CreateLocalFrame creates a frame.
func (r *SchemaResolver) CreateLocalFrame(ctx context.Context, args struct {
	Request model.LocalFrameCreateRequest
}) (*LocalFrameResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	created, err := r.GetApi(ctx).CreateLocalFrame(ctx, &args.Request)
	if err != nil {
		return nil, err
	}
	return &LocalFrameResolver{M: *created}, nil
}

// UpdateLocalFrame applies a partial update.
func (r *SchemaResolver) UpdateLocalFrame(ctx context.Context, args struct {
	Token   string
	Request model.LocalFrameUpdateRequest
}) (*LocalFrameResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	updated, err := r.GetApi(ctx).UpdateLocalFrame(ctx, args.Token, &args.Request)
	if err != nil {
		return nil, err
	}
	return &LocalFrameResolver{M: *updated}, nil
}

// DeleteLocalFrame deletes a frame.
func (r *SchemaResolver) DeleteLocalFrame(ctx context.Context, args struct{ Token string }) (bool, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return false, err
	}
	return r.GetApi(ctx).DeleteLocalFrame(ctx, args.Token)
}
