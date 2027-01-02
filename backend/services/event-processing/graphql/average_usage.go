// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

type AverageUsageResolver struct {
	usage averages.Usage
	at    time.Time
}

func (r *SchemaResolver) LiveAverageUsage(ctx context.Context) (*AverageUsageResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	if _, ok := core.TenantFromContext(ctx); !ok {
		return nil, core.ErrNoTenant
	}
	if r.AverageUsage == nil {
		return nil, nil
	}
	rows, err := model.LoadAverageUsage(ctx, r.AverageUsage)
	if err != nil {
		return nil, err
	}
	u := &AverageUsageResolver{}
	for _, row := range rows {
		u.usage.Readings += row.Readings
		u.usage.Windows += row.Windows
		u.usage.Late += row.Late
		u.usage.TooOld += row.TooOld
		u.usage.OverLimit += row.OverLimit
		u.usage.NoRoom += row.NoRoom
		if row.SampledAt.After(u.at) {
			u.at = row.SampledAt
		}
	}
	return u, nil
}

func (u *AverageUsageResolver) Readings() int32 { return int32(u.usage.Readings) }
func (u *AverageUsageResolver) ReadingsAllowed() int32 {
	return int32(averages.DefaultLimits.TenantReadings)
}
func (u *AverageUsageResolver) Windows() int32 { return int32(u.usage.Windows) }
func (u *AverageUsageResolver) WindowsAllowed() int32 {
	return int32(averages.DefaultLimits.TenantWindows)
}
func (u *AverageUsageResolver) Late() int32      { return clampCost(u.usage.Late) }
func (u *AverageUsageResolver) TooOld() int32    { return clampCost(u.usage.TooOld) }
func (u *AverageUsageResolver) OverLimit() int32 { return clampCost(u.usage.OverLimit) }
func (u *AverageUsageResolver) NoRoom() int32    { return clampCost(u.usage.NoRoom) }
func (u *AverageUsageResolver) SampledAt() *string {
	if u.at.IsZero() {
		return nil
	}
	at := u.at.UTC().Format(time.RFC3339Nano)
	return &at
}
