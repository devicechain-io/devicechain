// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/svcclient"
)

// ErrNoTenantIncarnation is user-management's definite answer that the tenant has no active
// incarnation. Any other error from ReadTenantIncarnation leaves the answer unknown.
var ErrNoTenantIncarnation = errors.New("no verified active tenant incarnation")

// ReadTenantIncarnation verifies the current tenant directly with user-management.
// A cached active answer could belong to a tenant that previously held the token.
func ReadTenantIncarnation(ctx context.Context, peer svcclient.Seam, tenant string) (time.Time, error) {
	var out struct {
		TenantGovernance struct {
			PurgeState  string
			Incarnation time.Time
		}
	}
	if err := peer.Client.Query(ctx, peer.URL, tenant, `query { tenantGovernance { purgeState incarnation } }`, nil, &out); err != nil {
		return time.Time{}, err
	}
	row := out.TenantGovernance
	if row.PurgeState != LifecycleActive || row.Incarnation.IsZero() {
		return time.Time{}, ErrNoTenantIncarnation
	}
	return row.Incarnation, nil
}
