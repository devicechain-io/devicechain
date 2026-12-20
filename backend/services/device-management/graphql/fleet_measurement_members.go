// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"gorm.io/gorm"
)

func (r *SchemaResolver) FleetMeasurementMembers(ctx context.Context, args struct {
	Target model.FleetMeasurementTarget
	Cap    int32
}) ([]*FleetMeasurementMemberResolver, error) {
	members, err := r.GetApi(ctx).FleetMeasurementMembers(ctx, args.Target, int(args.Cap))
	var refusal *model.FleetOperationError
	if errors.Is(err, gorm.ErrRecordNotFound) || (errors.As(err, &refusal) && refusal.Code == string(model.RejectGroupNotFound)) {
		return nil, auth.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	out := make([]*FleetMeasurementMemberResolver, 0, len(members))
	for _, member := range members {
		out = append(out, &FleetMeasurementMemberResolver{member: member})
	}
	return out, nil
}

type FleetMeasurementMemberResolver struct{ member model.EntityMember }

func (r *FleetMeasurementMemberResolver) ID() string {
	return strconv.FormatUint(uint64(r.member.Id), 10)
}
func (r *FleetMeasurementMemberResolver) Token() string { return r.member.Token }
