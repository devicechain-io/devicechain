// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog/log"
)

// SubscriptionsPerTenantField is the tier setting and its tenantGovernance field.
const SubscriptionsPerTenantField = "subscriptionsPerTenant"

const subscriptionAllowanceQuery = "query { tenantGovernance { " + SubscriptionsPerTenantField + " } }"

type subscriptionAllowanceResponse struct {
	TenantGovernance struct {
		SubscriptionsPerTenant int `json:"subscriptionsPerTenant"`
	} `json:"tenantGovernance"`
}

var subscriptionAllowanceFailures = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "devicechain", Subsystem: "graphql", Name: "subscription_allowance_failures_total",
	Help: "Failures resolving the tier subscription allowance, by stage (seam, mint, or read).",
}, []string{"stage"})

// SubscriptionAllowanceFromSeam reads a tier ceiling over a service-owned tenant:read
// seam. Nil on a setup error leaves admission on the instance allowance.
func SubscriptionAllowanceFromSeam(seam svcclient.Seam, err error) func(string) int {
	if err != nil {
		subscriptionAllowanceFailures.WithLabelValues("seam").Inc()
		log.Warn().Err(err).Msg("Cannot configure tier subscription allowance lookup; using instance allowance")
		return nil
	}
	return newSubscriptionAllowanceResolver(seam).resolve
}

func newSubscriptionAllowanceResolver(seam svcclient.Seam) *tenantResolver[int] {
	fetch := func(ctx context.Context, tenant string) (int, error) {
		var out subscriptionAllowanceResponse
		if err := seam.Client.Query(ctx, seam.URL, tenant, subscriptionAllowanceQuery, nil, &out); err != nil {
			if !errors.Is(err, context.Canceled) {
				stage := "read"
				if errors.Is(err, svcclient.ErrServiceToken) {
					stage = "mint"
				}
				subscriptionAllowanceFailures.WithLabelValues(stage).Inc()
			}
			return 0, err
		}
		return out.TenantGovernance.SubscriptionsPerTenant, nil
	}
	// The cache refreshes off the admission path. Zero tells the ledger to apply
	// its instance allowance on a cold or failed read, or when the tier has no limit.
	resolver := newTenantResolver(fetch, 0, "subscription-allowance")
	resolver.fallbackOnFailure = true
	return resolver
}
