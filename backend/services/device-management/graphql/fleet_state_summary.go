// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
)

// The fleet state summary door. It needs device:read and ADMITS a member limited to part of the
// tenant, as the snapshot doors do (fleetSnapshotCaller): the target is named under the caller's
// scope, and the devices that are counted are read through the Device model's own scope rule, so
// a scoped caller is counted only the devices it can read now. It writes nothing, so a service
// token and an agent-origin token may call it.

type FleetStateTargetInput struct {
	SnapshotToken *string
	GroupToken    *string
	GroupVersion  *int32
}

func (r *SchemaResolver) FleetStateSummary(ctx context.Context, args struct {
	Target  FleetStateTargetInput
	GroupBy string
	First   *int32
}) (*FleetStateSummaryResolver, error) {
	if _, err := fleetSnapshotCaller(ctx); err != nil {
		return nil, err
	}
	// An omitted or null first takes the default; an explicit zero is out of range, and is
	// refused here because the model reads zero as "the default".
	first := int32(model.DefaultFleetStateBuckets)
	if args.First != nil {
		first = *args.First
	}
	if first < 1 {
		return nil, &model.FleetOperationError{Code: model.FleetCodeInvalidRequest, Message: "first must be at least 1"}
	}
	target := model.FleetStateTarget{GroupVersion: args.Target.GroupVersion}
	if args.Target.SnapshotToken != nil {
		target.SnapshotToken = *args.Target.SnapshotToken
	}
	if args.Target.GroupToken != nil {
		target.GroupToken = *args.Target.GroupToken
	}
	summary, err := r.GetApi(ctx).FleetStateSummary(ctx, target, model.FleetStateDimension(args.GroupBy), int(first))
	if err != nil {
		return nil, err
	}
	return &FleetStateSummaryResolver{M: *summary}, nil
}

type FleetStateSummaryResolver struct {
	M model.FleetStateSummary
}

func (r *FleetStateSummaryResolver) GroupBy() string { return string(r.M.GroupBy) }
func (r *FleetStateSummaryResolver) AsOf() string {
	return r.M.AsOf.UTC().Format(time.RFC3339Nano)
}
func (r *FleetStateSummaryResolver) GroupVersion() *int32 {
	if !r.M.GroupVersion.Valid {
		return nil
	}
	v := r.M.GroupVersion.Int32
	return &v
}
func (r *FleetStateSummaryResolver) DeviceCount() int32 { return r.M.DeviceCount }
func (r *FleetStateSummaryResolver) Buckets() []*FleetStateBucketResolver {
	out := make([]*FleetStateBucketResolver, 0, len(r.M.Buckets))
	for _, b := range r.M.Buckets {
		out = append(out, &FleetStateBucketResolver{M: b})
	}
	return out
}
func (r *FleetStateSummaryResolver) OtherCount() int32      { return r.M.OtherCount }
func (r *FleetStateSummaryResolver) TruncatedBuckets() bool { return r.M.TruncatedBuckets }

type FleetStateBucketResolver struct {
	M model.FleetStateBucket
}

func (r *FleetStateBucketResolver) Value() string { return r.M.Value }
func (r *FleetStateBucketResolver) Count() int32  { return r.M.Count }
