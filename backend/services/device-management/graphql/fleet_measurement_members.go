// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/limit"
	"gorm.io/gorm"
)

func (r *SchemaResolver) FleetMeasurementMembers(ctx context.Context, args struct {
	Target model.FleetMeasurementTarget
	Cap    int32
}) ([]*FleetMeasurementMemberResolver, error) {
	members, err := r.GetApi(ctx).FleetMeasurementMembers(ctx, args.Target, int(args.Cap))
	return fleetMembers(members), fleetMemberError(err)
}

func fleetMemberError(err error) error {
	var refusal *model.FleetOperationError
	if errors.Is(err, gorm.ErrRecordNotFound) || (errors.As(err, &refusal) && refusal.Code == string(model.RejectGroupNotFound)) {
		return auth.ErrForbidden
	}
	return err
}

func fleetMembers(members []model.EntityMember) []*FleetMeasurementMemberResolver {
	out := make([]*FleetMeasurementMemberResolver, 0, len(members))
	for _, member := range members {
		out = append(out, &FleetMeasurementMemberResolver{member: member})
	}
	return out
}

type FleetMeasurementMemberResolver struct{ member model.EntityMember }

func (r *FleetMeasurementMemberResolver) ID() string {
	return strconv.FormatUint(uint64(r.member.Id), 10)
}
func (r *FleetMeasurementMemberResolver) Token() string { return r.member.Token }

type fleetRoster struct{ roster *model.FleetRoster }

func (r *SchemaResolver) FleetMeasurementRoster(ctx context.Context, args struct {
	GroupToken string
	Cap        int32
}) (*fleetRoster, error) {
	if !gqlcore.TakeRequestBudget(ctx, "fleetMeasurementRoster", 1, 1) {
		return nil, limit.Exceeded("fleet rosters per operation", 2, 1)
	}
	roster, err := r.GetApi(ctx).FleetMeasurementRoster(ctx, args.GroupToken, int(args.Cap))
	if err != nil {
		return nil, fleetMemberError(err)
	}
	return &fleetRoster{roster}, nil
}

func (r *fleetRoster) GroupID() string { return strconv.FormatUint(uint64(r.roster.GroupID), 10) }
func (r *fleetRoster) Version() int32  { return r.roster.Version }
func (r *fleetRoster) Epoch() string   { return r.roster.Epoch }
func (r *fleetRoster) Members() []*FleetMeasurementMemberResolver {
	return fleetMembers(r.roster.Members)
}
