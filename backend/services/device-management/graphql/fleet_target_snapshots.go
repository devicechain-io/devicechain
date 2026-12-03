// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gql "github.com/graph-gophers/graphql-go"
)

// The fleet target snapshot doors. All three need device:read and ADMIT a member limited to part
// of the tenant (auth.AuthorizeScoped): the header is read through its own scope rule, and a
// scoped caller's members are read through the Device model's rule (see the model), so every row
// these return is filtered by the caller's scope as it is now.
//
// A service token may read: the planners of other areas page a snapshot's members under one.
// Creating is a write of up to a hundred thousand rows, made by a person under their own access
// token: an agent-origin token and a service token are refused before their authorities are read.

// fleetSnapshotCaller authorizes a snapshot door and returns the caller's sign-in name.
func fleetSnapshotCaller(ctx context.Context) (string, error) {
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceRead); err != nil {
		return "", err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	return claims.Username, nil
}

type FleetTargetSnapshotRequestInput struct {
	Token        *string
	GroupToken   *string
	GroupVersion *int32
}

func (r *SchemaResolver) FleetTargetSnapshot(ctx context.Context, args struct{ Token string }) (*FleetTargetSnapshotResolver, error) {
	if _, err := fleetSnapshotCaller(ctx); err != nil {
		return nil, err
	}
	view, err := r.GetApi(ctx).FleetTargetSnapshotByToken(ctx, args.Token)
	if err != nil || view == nil {
		return nil, err
	}
	return &FleetTargetSnapshotResolver{M: *view}, nil
}

func (r *SchemaResolver) FleetTargetSnapshotMembers(ctx context.Context, args struct {
	Token string
	After *string
	First int32
}) (*FleetTargetMemberPageResolver, error) {
	if _, err := fleetSnapshotCaller(ctx); err != nil {
		return nil, err
	}
	after := int32(0)
	if args.After != nil {
		parsed, err := model.ParseFleetTargetMemberCursor(*args.After)
		if err != nil {
			return nil, err
		}
		after = parsed
	}
	page, err := r.GetApi(ctx).FleetTargetSnapshotMembers(ctx, args.Token, after, int(args.First))
	if err != nil {
		return nil, err
	}
	return &FleetTargetMemberPageResolver{M: *page}, nil
}

func (r *SchemaResolver) CreateFleetTargetSnapshot(ctx context.Context, args struct {
	Request FleetTargetSnapshotRequestInput
}) (*FleetTargetSnapshotResolver, error) {
	if claims, ok := auth.ClaimsFromContext(ctx); ok && (auth.IsAgentOrigin(claims) || claims.TokenType == auth.TokenTypeService) {
		return nil, &model.FleetOperationError{Code: model.FleetCodeAgentNotPermitted,
			Message: "a fleet target snapshot is created by a person acting under their own access token"}
	}
	actor, err := fleetSnapshotCaller(ctx)
	if err != nil {
		return nil, err
	}
	req := &model.FleetTargetSnapshotRequest{GroupVersion: args.Request.GroupVersion}
	if args.Request.Token != nil {
		req.Token = *args.Request.Token
	}
	if args.Request.GroupToken != nil {
		req.GroupToken = *args.Request.GroupToken
	}
	view, err := r.GetApi(ctx).CreateFleetTargetSnapshot(ctx, req, actor)
	if err != nil {
		return nil, err
	}
	return &FleetTargetSnapshotResolver{M: *view}, nil
}

// ---- resolvers ----

type FleetTargetSnapshotResolver struct {
	M model.FleetTargetSnapshotView
}

func (r *FleetTargetSnapshotResolver) Token() string { return r.M.Snapshot.Token }
func (r *FleetTargetSnapshotResolver) GroupToken() *string {
	token := r.M.Snapshot.GroupToken
	return &token
}
func (r *FleetTargetSnapshotResolver) GroupVersion() *int32 {
	if !r.M.Snapshot.GroupVersion.Valid {
		return nil
	}
	v := r.M.Snapshot.GroupVersion.Int32
	return &v
}
func (r *FleetTargetSnapshotResolver) DeviceCount() int32 { return r.M.DeviceCount }
func (r *FleetTargetSnapshotResolver) Complete() bool     { return r.M.Snapshot.Complete() }
func (r *FleetTargetSnapshotResolver) CreatedAt() string {
	return r.M.Snapshot.CreatedAt.UTC().Format(time.RFC3339Nano)
}
func (r *FleetTargetSnapshotResolver) ExpiresAt() string {
	return r.M.Snapshot.ExpiresAt.UTC().Format(time.RFC3339Nano)
}

type FleetTargetMemberPageResolver struct {
	M model.FleetTargetMemberPage
}

func (r *FleetTargetMemberPageResolver) Members() []*FleetTargetMemberResolver {
	out := make([]*FleetTargetMemberResolver, 0, len(r.M.Members))
	for _, m := range r.M.Members {
		out = append(out, &FleetTargetMemberResolver{M: m})
	}
	return out
}

func (r *FleetTargetMemberPageResolver) NextCursor() *string {
	if r.M.NextAfter == 0 {
		return nil
	}
	cursor := strconv.FormatInt(int64(r.M.NextAfter), 10)
	return &cursor
}

type FleetTargetMemberResolver struct {
	M model.FleetTargetSnapshotMember
}

func (r *FleetTargetMemberResolver) Ordinal() int32 { return r.M.Ordinal }
func (r *FleetTargetMemberResolver) DeviceId() gql.ID {
	return gql.ID(strconv.FormatInt(r.M.DeviceId, 10))
}
func (r *FleetTargetMemberResolver) DeviceIncarnation() string {
	return strconv.FormatInt(r.M.DeviceIncarnation, 10)
}
func (r *FleetTargetMemberResolver) DeviceToken() string { return r.M.DeviceToken }
