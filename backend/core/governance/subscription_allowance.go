// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"

	"github.com/devicechain-io/dc-microservice/svcclient"
)

// SubscriptionsPerTenantField is the tier setting and its tenantGovernance field.
const SubscriptionsPerTenantField = "subscriptionsPerTenant"

const subscriptionAllowanceQuery = "query { tenantGovernance { " + SubscriptionsPerTenantField + " } }"

type subscriptionAllowanceResponse struct {
	TenantGovernance struct {
		SubscriptionsPerTenant int `json:"subscriptionsPerTenant"`
	} `json:"tenantGovernance"`
}

// NewSubscriptionAllowanceResolver reads the tier ceiling over a tenant:read
// service token. The shared tenant cache refreshes off the admission path and
// keeps the last successful value on errors. Zero leaves the platform fallback
// to the subscription ledger, including during a rolling upgrade or a cold read.
func NewSubscriptionAllowanceResolver(client *svcclient.Client, umURL string) func(string) int {
	fetch := func(ctx context.Context, tenant string) (int, error) {
		var out subscriptionAllowanceResponse
		if err := client.Query(ctx, umURL, tenant, subscriptionAllowanceQuery, nil, &out); err != nil {
			return 0, err
		}
		return out.TenantGovernance.SubscriptionsPerTenant, nil
	}
	return newTenantResolver(fetch, 0, "subscription-allowance").resolve
}
