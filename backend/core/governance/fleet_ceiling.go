// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// The tier keys are also the nullable tenantGovernance fields.
const (
	FleetTargetsPerOperationField = "fleetTargetsPerOperation"
	FleetUnpostedLinesField       = "fleetUnpostedLines"
	FleetEvidenceOpenLinesField   = "fleetEvidenceOpenLines"
	FleetRetainedLinesField       = "fleetRetainedLines"
	FleetAttemptsPerSecondField   = "fleetAttemptsPerSecond"
)

// FleetCeilings applies only to snapshot operations. Instance limits, operation
// counts, create quotas and explicit lists remain independently bounded by ledger.
type FleetCeilings struct {
	TargetsPerOperation int
	UnpostedLines       int
	EvidenceOpenLines   int
	RetainedLines       int
	AttemptsPerSecond   int
}

// FleetCeilingMaxima is shared by the tier writer and the enforcing reader.
func FleetCeilingMaxima() map[string]int {
	return map[string]int{
		FleetTargetsPerOperationField: 100_000,
		FleetUnpostedLinesField:       100_000,
		FleetEvidenceOpenLinesField:   100_000,
		FleetRetainedLinesField:       500_000,
		FleetAttemptsPerSecondField:   400,
	}
}

const fleetCeilingQuery = "query { tenantGovernance { " + FleetTargetsPerOperationField + " " +
	FleetUnpostedLinesField + " " + FleetEvidenceOpenLinesField + " " +
	FleetRetainedLinesField + " " + FleetAttemptsPerSecondField + " } }"

// FleetCeilingResolver reads all five budgets together without caching grants.
type FleetCeilingResolver struct {
	client *svcclient.Client
	url    string
}

func NewFleetCeilingResolver(client *svcclient.Client, url string) *FleetCeilingResolver {
	return &FleetCeilingResolver{client: client, url: url}
}

// Resolve inherits only explicit nulls. A failed or incomplete query
// (including an older schema rejecting the selection) grants nothing.
func (r *FleetCeilingResolver) Resolve(ctx context.Context, tenant string) (FleetCeilings, error) {
	if tenant == "" || strings.TrimSpace(tenant) != tenant {
		return FleetCeilings{}, errors.New("governance: invalid fleet tenant")
	}
	if scoped, ok := core.TenantFromContext(ctx); ok && scoped != tenant {
		return FleetCeilings{}, errors.New("governance: fleet tenant does not match context")
	}
	if r == nil || r.client == nil || r.url == "" {
		return FleetCeilings{}, errors.New("governance: fleet ceiling resolver unavailable")
	}
	var out struct {
		TenantGovernance map[string]*int `json:"tenantGovernance"`
	}
	if err := r.client.Query(ctx, r.url, tenant, fleetCeilingQuery, nil, &out); err != nil {
		return FleetCeilings{}, err
	}
	fields := out.TenantGovernance
	if fields == nil {
		return FleetCeilings{}, errors.New("governance: missing fleet governance response")
	}
	for key, max := range FleetCeilingMaxima() {
		v, ok := fields[key]
		if !ok {
			return FleetCeilings{}, fmt.Errorf("governance: missing %s ceiling", key)
		}
		if v != nil && (*v <= 0 || *v > max) {
			return FleetCeilings{}, fmt.Errorf("governance: invalid %s ceiling %d", key, *v)
		}
	}
	value := func(key string, fallback int) int {
		if v := fields[key]; v != nil {
			return *v
		}
		return fallback
	}
	return FleetCeilings{
		TargetsPerOperation: value(FleetTargetsPerOperationField, ledger.MaxLinesPerOperation),
		UnpostedLines:       value(FleetUnpostedLinesField, ledger.TenantUnpostedLines),
		EvidenceOpenLines:   value(FleetEvidenceOpenLinesField, ledger.TenantEvidenceOpenLines),
		RetainedLines:       value(FleetRetainedLinesField, ledger.TenantRetainedLines),
		AttemptsPerSecond:   value(FleetAttemptsPerSecondField, ledger.TenantPostsPerSecond),
	}, nil
}
