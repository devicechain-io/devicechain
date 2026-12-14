// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"
	"errors"
	"fmt"
	"time"

	core "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// ErrNoTenantIncarnation is user-management's definite answer that the tenant has no active
// incarnation. Any other error from ReadTenantIncarnation leaves the answer unknown.
var ErrNoTenantIncarnation = errors.New("no verified active tenant incarnation")

// ErrUnrecognizedTenantLifecycle accompanies ErrNoTenantIncarnation when user-management
// reported a lifecycle state other than "active" or "purging". It is still no active
// incarnation, so a door refuses it as before, but it is not a known deletion: a caller about
// to do something irreversible on the strength of absence (acknowledging queued records
// unpublished) must treat it as indeterminate.
var ErrUnrecognizedTenantLifecycle = errors.New("unrecognized tenant lifecycle state")

// lifecyclePurging is user-management's only non-active tenant lifecycle state.
const lifecyclePurging = "purging"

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
		if failureCause(err) == core.CeilingUnknownTenant {
			return time.Time{}, ErrNoTenantIncarnation
		}
		return time.Time{}, err
	}
	row := out.TenantGovernance
	if row.PurgeState == lifecyclePurging {
		return time.Time{}, ErrNoTenantIncarnation
	}
	if lifecycleDeleted(row.PurgeState) {
		return time.Time{}, fmt.Errorf("%w: %w %q", ErrNoTenantIncarnation, ErrUnrecognizedTenantLifecycle, row.PurgeState)
	}
	// A partial response cannot establish absence or identify the active incarnation.
	if row.PurgeState == "" || row.Incarnation.IsZero() {
		return time.Time{}, errors.New("incomplete tenant incarnation response")
	}
	return row.Incarnation, nil
}
