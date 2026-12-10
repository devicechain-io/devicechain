// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// LocalCreditHolder owns the requests and counters for one publishing incarnation.
// Only replies to requests issued by this holder can install counters.
type LocalCreditHolder struct {
	name   string
	mu     sync.Mutex
	open   map[string]localCreditRequest
	closed map[string]struct{}
	fenced bool
}

type localCreditRequest struct {
	tenant   string
	scope    string
	deadline time.Time
	credits  *LocalCredits
}

const localClosedLimit = 1024

// localCreditClock is the lease clock. Production reads the process's monotonic clock; a test
// that drives the store clock by hand drives this one with it.
var localCreditClock = time.Now

func NewLocalCreditHolder(_ *Api, holder string) *LocalCreditHolder {
	return &LocalCreditHolder{name: holder, open: make(map[string]localCreditRequest), closed: make(map[string]struct{})}
}

// Request registers a fresh issue ID and starts its monotonic lease timer before the
// authority can issue it. Retries reuse the request and its original deadline.
func (h *LocalCreditHolder) Request(ctx context.Context, scope string, tokens int64) ReplayQuotaIssue {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || scope == "" || tokens < 1 {
		return ReplayQuotaIssue{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fenced {
		return ReplayQuotaIssue{}
	}
	id := rand.Text()
	h.open[id] = localCreditRequest{tenant: tenant, scope: scope, deadline: localCreditClock().Add(replayQuotaLeaseTTL)}
	return ReplayQuotaIssue{RequestID: id, Holder: h.name, Scope: scope, Tokens: tokens}
}

// CancelRequest forgets an issue the holder has abandoned. An active grant must be stopped.
func (h *LocalCreditHolder) CancelRequest(req ReplayQuotaIssue) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[req.RequestID].credits == nil {
		delete(h.open, req.RequestID)
	}
}

func (h *LocalCreditHolder) rememberClosed(id string) {
	if len(h.closed) >= localClosedLimit {
		// An evicted reply would still need its original, now retired request.
		clear(h.closed)
	}
	h.closed[id] = struct{}{}
}

// Accept returns the shared counter for an open reply, or stopped credits for a reply
// that cannot be used. A closed reply retires its request even if it arrives first.
func (h *LocalCreditHolder) Accept(r ReplayQuotaReservation) *LocalCredits {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := &LocalCredits{Reservation: r, holder: h}
	c.remaining.Store(stoppedCredits)

	request, requested := h.open[r.RequestID]
	_, closed := h.closed[r.ID]
	if h.fenced || !requested || closed || r.Holder != h.name || r.ID == "" {
		return c
	}
	if r.TenantId != request.tenant || r.Scope != request.scope {
		return c
	}
	active := request.credits
	if active != nil && r.ID != active.Reservation.ID {
		return c
	}
	if r.State != ReplayQuotaOpen || r.Tokens <= 0 {
		if active != nil {
			active.stopLocked()
		} else {
			delete(h.open, r.RequestID)
			h.rememberClosed(r.ID)
		}
		return c
	}
	if active != nil {
		return active
	}
	c.deadline = request.deadline
	c.tenant, c.scope = request.tenant, request.scope
	c.remaining.Store(r.Tokens)
	request.credits = c
	h.open[r.RequestID] = request
	return c
}

// Fence retires this incarnation and irreversibly stops all its local spending.
func (h *LocalCreditHolder) Fence() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fenced = true
	for _, request := range h.open {
		if request.credits != nil {
			request.credits.stopLocked()
		}
	}
	clear(h.open)
	clear(h.closed)
}

// LocalCredits counts admissions for one grant. Stop ends spending irreversibly, and
// only after Stop has returned may the holder close the reservation in the ledger.
type LocalCredits struct {
	Reservation ReplayQuotaReservation
	holder      *LocalCreditHolder
	tenant      string
	scope       string
	deadline    time.Time
	remaining   atomic.Int64
	spent       int64 // guarded by holder.mu
}

const stoppedCredits = -1

// Spend admits n tokens for the tenant and source scope using the local counter and lease deadline.
func (c *LocalCredits) Spend(ctx context.Context, scope string, n int64) bool {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant != c.tenant || scope != c.scope || n < 0 {
		return false
	}
	for {
		left := c.remaining.Load()
		if left < n || !c.leaseActive() {
			return false
		}
		if c.remaining.CompareAndSwap(left, left-n) {
			// Burn the debit if the lease expired during the attempt.
			return c.leaseActive()
		}
	}
}

func (c *LocalCredits) leaseActive() bool { return localCreditClock().Before(c.deadline) }

// Remaining reports what can still be spent before the lease expires.
func (c *LocalCredits) Remaining() int64 {
	if !c.leaseActive() {
		return 0
	}
	return max(c.remaining.Load(), 0)
}

// Stop ends spending and reports how many tokens were debited. Every later Spend fails, and a
// later Stop reports the same total.
func (c *LocalCredits) Stop() int64 {
	c.holder.mu.Lock()
	defer c.holder.mu.Unlock()
	return c.stopLocked()
}

func (c *LocalCredits) stopLocked() int64 {
	if remaining := c.remaining.Swap(stoppedCredits); remaining != stoppedCredits {
		c.spent = c.Reservation.Tokens - remaining
		delete(c.holder.open, c.Reservation.RequestID)
		c.holder.rememberClosed(c.Reservation.ID)
	}
	return c.spent
}
