// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
)

func (r *SchemaResolver) FleetLatestMeasurement(ctx context.Context, args struct {
	Target        model.FleetLatestTarget
	Name          string
	MaxAgeSeconds int32
}) (*FleetLatestMeasurementResolver, error) {
	result, err := r.GetApi(ctx).FleetLatestMeasurement(ctx, args.Target, args.Name, args.MaxAgeSeconds)
	if err != nil {
		return nil, err
	}
	return &FleetLatestMeasurementResolver{result}, nil
}

type FleetLatestMeasurementResolver struct{ result *model.FleetLatestMeasurement }

func (r *FleetLatestMeasurementResolver) Sum() *float64     { return r.result.Sum }
func (r *FleetLatestMeasurementResolver) Average() *float64 { return r.result.Average }
func (r *FleetLatestMeasurementResolver) Min() *float64     { return r.result.Min }
func (r *FleetLatestMeasurementResolver) Max() *float64     { return r.result.Max }
func (r *FleetLatestMeasurementResolver) Unit() *string     { return r.result.Unit }
func (r *FleetLatestMeasurementResolver) Count() int32      { return r.result.Contributing }
func (r *FleetLatestMeasurementResolver) AsOf() string      { return r.result.AsOf.Format(time.RFC3339Nano) }
func (r *FleetLatestMeasurementResolver) Coverage() *FleetLatestCoverageResolver {
	return &FleetLatestCoverageResolver{r.result}
}

type FleetLatestCoverageResolver struct{ result *model.FleetLatestMeasurement }

func (r *FleetLatestCoverageResolver) VisibleMembers() int32 { return r.result.VisibleMembers }
func (r *FleetLatestCoverageResolver) Contributing() int32   { return r.result.Contributing }
func (r *FleetLatestCoverageResolver) Stale() int32          { return r.result.Stale }
func (r *FleetLatestCoverageResolver) Missing() int32        { return r.result.Missing }
