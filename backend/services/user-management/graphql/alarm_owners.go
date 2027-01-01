// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/identity"
)

type alarmOwnerResolver struct{ member identity.AlarmOwnerMember }

func (r alarmOwnerResolver) Reference() string    { return r.member.Reference }
func (r alarmOwnerResolver) DisplayName() *string { return r.member.DisplayName }
func (r alarmOwnerResolver) Available() bool      { return r.member.Available }
func (r alarmOwnerResolver) LocationRead() bool   { return r.member.LocationRead }

type alarmOwnerResultResolver struct{ result identity.AlarmOwnerResult }

func (r alarmOwnerResultResolver) Reference() string    { return r.result.Reference }
func (r alarmOwnerResultResolver) CanWrite() bool       { return r.result.CanWrite }
func (r alarmOwnerResultResolver) CanReadMembers() bool { return r.result.CanReadMembers }
func (r alarmOwnerResultResolver) LocationRead() bool   { return r.result.LocationRead }
func (r alarmOwnerResultResolver) HasMore() bool        { return r.result.HasMore }
func (r alarmOwnerResultResolver) Members() []alarmOwnerResolver {
	out := make([]alarmOwnerResolver, len(r.result.Members))
	for i, member := range r.result.Members {
		out[i] = alarmOwnerResolver{member}
	}
	return out
}

func (r *SchemaResolver) alarmOwners(ctx context.Context, q identity.AlarmOwnerQuery) (*alarmOwnerResultResolver, error) {
	if !r.AlarmOwnersPreview {
		return nil, errors.New("alarm owners preview is switched off")
	}
	result, err := r.getIdentityManager(ctx).AlarmOwners(ctx, q)
	if err != nil {
		return nil, err
	}
	return &alarmOwnerResultResolver{result}, nil
}

func (r *SchemaResolver) AlarmOwnerSession(ctx context.Context) (*alarmOwnerResultResolver, error) {
	return r.alarmOwners(ctx, identity.AlarmOwnerQuery{})
}

func (r *SchemaResolver) AlarmOwnerCandidates(ctx context.Context, args struct{ PageNumber, PageSize int32 }) (*alarmOwnerResultResolver, error) {
	return r.alarmOwners(ctx, identity.AlarmOwnerQuery{Page: &rdb.Pagination{PageNumber: args.PageNumber, PageSize: args.PageSize}})
}

func (r *SchemaResolver) AlarmOwnerMembers(ctx context.Context, args struct{ References []string }) ([]alarmOwnerResolver, error) {
	reply, err := r.alarmOwners(ctx, identity.AlarmOwnerQuery{References: args.References})
	if err != nil {
		return nil, err
	}
	return reply.Members(), nil
}

func (r *SchemaResolver) AlarmOwnerTarget(ctx context.Context, args struct{ Reference string }) (*alarmOwnerResolver, error) {
	reply, err := r.alarmOwners(ctx, identity.AlarmOwnerQuery{References: []string{args.Reference}, ForWrite: true})
	if err != nil {
		return nil, err
	}
	return &alarmOwnerResolver{reply.result.Members[0]}, nil
}
