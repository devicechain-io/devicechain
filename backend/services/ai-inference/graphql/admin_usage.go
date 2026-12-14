// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
)

// TenantInferenceUsage reads one tenant's receipts by UTC write day.
func (r *AdminResolver) TenantInferenceUsage(ctx context.Context, args struct {
	Tenant, From, To string
}) ([]usageDayResolver, error) {
	if err := auth.Authorize(ctx, auth.UsageRead); err != nil {
		return nil, err
	}
	from, err := time.Parse(time.DateOnly, args.From)
	if err != nil {
		return nil, fmt.Errorf("from must be a day written YYYY-MM-DD")
	}
	to, err := time.Parse(time.DateOnly, args.To)
	if err != nil {
		return nil, fmt.Errorf("to must be a day written YYYY-MM-DD")
	}
	days, err := apiFrom(ctx).TenantInferenceUsage(ctx, args.Tenant, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]usageDayResolver, len(days))
	for i, day := range days {
		out[i] = usageDayResolver{day}
	}
	return out, nil
}

type usageDayResolver struct{ d usagereceipt.UsageDay }

func (r usageDayResolver) Tenant() string  { return r.d.TenantId }
func (r usageDayResolver) Day() string     { return r.d.Day.Format(time.DateOnly) }
func (r usageDayResolver) Count() float64  { return float64(r.d.Count) }
func (r usageDayResolver) Quality() string { return r.d.Quality }
