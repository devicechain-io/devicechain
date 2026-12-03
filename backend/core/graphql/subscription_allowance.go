// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/occupancy"
)

// subscriptionsPerTenant names the bound in a refusal, beside "subscriptions per
// connection": the two read as a pair, and a client can tell which one it met.
const subscriptionsPerTenant = "subscriptions per tenant"

// NewSubscriptionLedger builds the ledger a SubscriptionHandler counts each tenant's
// subscriptions in.
//
// store is where the replicas that serve subscriptions meet (the instance's
// subscription-occupancy bucket); nil counts inside this process only, which is the whole
// tenant for a service that runs one replica and has no broker. maxPerTenant is the
// platform allowance from the instance document.
//
// 🔴 A NON-POSITIVE ALLOWANCE IS THE PLATFORM DEFAULT, NOT "NONE" AND NOT "UNLIMITED". Zero
// is what a dropped assignment, a hand-built handler and an instance document that never ran
// ApplyDefaults all produce, and a ledger given zero refuses every subscription of every
// tenant.
//
// The allowance is one number for every tenant today. It is resolved per admission through
// a function of the tenant on purpose: a tenant tier that carries its own number changes
// what that function answers and nothing else here.
func NewSubscriptionLedger(store occupancy.Store, maxPerTenant int) *occupancy.Ledger {
	return newSubscriptionLedger(store, maxPerTenant, 0)
}

// newSubscriptionLedger is NewSubscriptionLedger with the lease a test may shorten; zero
// is the bucket's entry lifetime.
func newSubscriptionLedger(store occupancy.Store, maxPerTenant int, lease time.Duration) *occupancy.Ledger {
	if lease <= 0 {
		lease = kv.SubscriptionOccupancyTTL
	}
	if maxPerTenant <= 0 {
		maxPerTenant = config.DefaultGraphQLMaxSubscriptionsPerTenant
	}
	return occupancy.New(occupancy.Config{
		What:     subscriptionsPerTenant,
		Limit:    func(string) int { return maxPerTenant },
		Store:    store,
		LeaseTTL: lease,
		OnAdmission: func(o occupancy.Outcome) {
			subscriptionAdmissions.WithLabelValues(string(o)).Inc()
		},
		OnSync: func(ok bool) {
			result := "ok"
			if !ok {
				result = "failed"
			}
			subscriptionOccupancySyncs.WithLabelValues(result).Inc()
		},
		OnHeld: func(delta int) { subscriptionsHeld.Add(float64(delta)) },
	})
}

// subscriptionAdmissions counts every tenant subscription the allowance decided, by how.
// Labels are fixed; no tenant is exposed.
var subscriptionAdmissions = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "devicechain", Subsystem: "graphql", Name: "subscription_admissions_total",
	Help: "GraphQL subscriptions decided against their tenant's allowance, by result: admitted " +
		"(within the allowance across every replica), refused (the tenant holds its allowance) " +
		"or admitted_unshared (the shared count was unreachable, so the allowance was applied " +
		"to this replica's own count).",
}, []string{"result"})

// subscriptionOccupancySyncs counts this replica's round trips to the shared count.
var subscriptionOccupancySyncs = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "devicechain", Subsystem: "graphql", Name: "subscription_occupancy_sync_total",
	Help: "Round trips this replica made to the shared per-tenant subscription count, by result " +
		"(ok or failed). A write that lost to another replica and was decided again is neither.",
}, []string{"result"})

// subscriptionsHeld is how many tenant subscriptions this replica counts as open.
var subscriptionsHeld = promauto.NewGauge(prometheus.GaugeOpts{
	Namespace: "devicechain", Subsystem: "graphql", Name: "subscriptions_held",
	Help: "GraphQL subscriptions this replica holds open and counts against a tenant's allowance.",
})

func init() {
	// Every result exists from the start, so a replica that has refused nothing exports a
	// zero rather than no series, and a rate over it has something to read.
	for _, o := range []occupancy.Outcome{occupancy.Admitted, occupancy.Refused, occupancy.Unshared} {
		subscriptionAdmissions.WithLabelValues(string(o))
	}
	for _, r := range []string{"ok", "failed"} {
		subscriptionOccupancySyncs.WithLabelValues(r)
	}
}
