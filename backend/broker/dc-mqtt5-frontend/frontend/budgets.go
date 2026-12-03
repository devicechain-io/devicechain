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
)

// Charge small publishes a minimum so a tenant cannot fill the shared JetStream
// request window with packets that consume very few bytes.
func publishCharge(bytes int) int {
	return max(bytes, maxTenantPublishBytes/64)
}

type tenantBudget struct {
	sockets       int
	subscriptions int
	bytes         int
	second        int64
	publishes     int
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
	}
	if tenant.publishes >= maxTenantPublishesPerSecond || tenant.bytes+bytes > maxTenantPublishBytes {
		return false
	}
	tenant.publishes++
	tenant.bytes += bytes
	c.publishBytes += bytes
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
		c.publishBytes -= bytes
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
