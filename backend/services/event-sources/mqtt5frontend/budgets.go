// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import "time"

const (
	maxTrackedTenants           = 1024
	maxTenantSockets            = 32
	maxTenantSubscriptions      = 64
	maxReplicaSubscriptions     = 512
	maxTenantPublishBytes       = 4 << 20
	maxTenantPublishesPerSecond = 256
	maxTenantBytesPerSecond     = 16 << 20

	// Every SUBSCRIBE and UNSUBSCRIBE filter costs broker work (a NATS subscribe or unsubscribe and
	// a flush on the shared connection) even when it only replaces a subscription, so the active-
	// subscription caps above do not bound it. These buckets do, per connection and per tenant.
	connSubscriptionOpBurst     = 128
	connSubscriptionOpsPerSec   = 16
	tenantSubscriptionOpBurst   = 256
	tenantSubscriptionOpsPerSec = 64
)

// opBucket is a token bucket; its zero value is full.
type opBucket struct {
	spent float64 // tokens drawn and not yet refilled
	last  time.Time
}

func (b *opBucket) refill(now time.Time, perSecond float64) {
	if !b.last.IsZero() {
		b.spent = max(0, b.spent-now.Sub(b.last).Seconds()*perSecond)
	}
	b.last = now
}

func (b *opBucket) allows(n int, burst float64) bool {
	return b.spent+float64(n) <= burst
}

// replenished reports whether the bucket is full again at now, without changing it.
func (b *opBucket) replenished(now time.Time, perSecond float64) bool {
	return b.last.IsZero() || b.spent-now.Sub(b.last).Seconds()*perSecond <= 0
}

type tenantBudget struct {
	sockets       int
	subscriptions int
	bytes         int
	second        int64
	publishes     int
	trafficBytes  int
	subscribeOps  opBucket
}

func (c *conn) chargePublish(bytes int) bool {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant := c.budget
	if tenant == nil {
		return s.cfg.Instance == ""
	}
	now := time.Now().Unix()
	if now > tenant.second {
		tenant.second = now
		tenant.publishes = 0
		tenant.trafficBytes = 0
	}
	if tenant.publishes >= maxTenantPublishesPerSecond || tenant.bytes+bytes > maxTenantPublishBytes ||
		tenant.trafficBytes+bytes > maxTenantBytesPerSecond {
		return false
	}
	tenant.publishes++
	tenant.trafficBytes += bytes
	tenant.bytes += bytes
	return true
}

func (c *conn) releasePublish(bytes int) {
	if bytes == 0 {
		return
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.budget != nil {
		c.budget.bytes -= bytes
		c.s.pruneBudget(c.grant.Tenant, c.budget, time.Now().Unix())
	}
}

// pruneBudget needs s.mu. A publish in progress keeps its tenant's budget alive.
func (s *Server) pruneBudget(tenant string, b *tenantBudget, now int64) {
	// Nor is a tenant's subscription-operation budget reset by closing its last socket.
	if b.sockets == 0 && b.bytes == 0 && b.second < now && s.tenantBudgets[tenant] == b &&
		b.subscribeOps.replenished(time.Unix(now, 0), tenantSubscriptionOpsPerSec) {
		delete(s.tenantBudgets, tenant)
	}
}

func (c *conn) reserveSubscription() bool {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.budget == nil {
		return s.cfg.Instance == ""
	}
	if c.budget.subscriptions >= maxTenantSubscriptions || s.subscriptions >= maxReplicaSubscriptions {
		return false
	}
	c.budget.subscriptions++
	c.subscriptionCount++
	s.subscriptions++
	return true
}

func (c *conn) releaseSubscription() {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if c.budget != nil {
		c.budget.subscriptions--
		c.subscriptionCount--
		c.s.subscriptions--
	}
}

// chargeSubscriptionOps draws n filter operations from the connection's and the tenant's buckets
// BEFORE any broker work; false means the packet is refused whole and the connection closed.
func (c *conn) chargeSubscriptionOps(n int) bool {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	c.subscriptionOps.refill(now, connSubscriptionOpsPerSec)
	if !c.subscriptionOps.allows(n, connSubscriptionOpBurst) {
		return false
	}
	if c.budget != nil {
		c.budget.subscribeOps.refill(now, tenantSubscriptionOpsPerSec)
		if !c.budget.subscribeOps.allows(n, tenantSubscriptionOpBurst) {
			return false
		}
		c.budget.subscribeOps.spent += float64(n)
	}
	c.subscriptionOps.spent += float64(n)
	return true
}
