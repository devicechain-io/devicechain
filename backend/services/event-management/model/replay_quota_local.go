// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"sync"
	"sync/atomic"
)

// LocalCreditHolder owns the requests and counters for one publishing incarnation.
// Only replies to requests issued by this holder can install counters.
type LocalCreditHolder struct {
	api    *Api
	name   string
	mu     sync.Mutex
	open   map[string]*LocalCredits
	closed map[string]struct{}
	fenced bool
}

const localClosedLimit = 1024

func NewLocalCreditHolder(api *Api, holder string) *LocalCreditHolder {
	return &LocalCreditHolder{api: api, name: holder, open: make(map[string]*LocalCredits), closed: make(map[string]struct{})}
}

// Request registers a fresh issue ID. Retries use the returned request unchanged.
func (h *LocalCreditHolder) Request(scope string, tokens int64) ReplayQuotaIssue {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fenced {
		return ReplayQuotaIssue{}
	}
	id := rand.Text()
	h.open[id] = nil
	return ReplayQuotaIssue{RequestID: id, Holder: h.name, Scope: scope, Tokens: tokens}
}

// CancelRequest forgets an issue the holder has abandoned. An active grant must be stopped.
func (h *LocalCreditHolder) CancelRequest(req ReplayQuotaIssue) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[req.RequestID] == nil {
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

	active, requested := h.open[r.RequestID]
	_, closed := h.closed[r.ID]
	if h.fenced || !requested || closed || r.Holder != h.name || r.ID == "" {
		return c
	}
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
	c.remaining.Store(r.Tokens)
	h.open[r.RequestID] = c
	return c
}

// Fence retires this incarnation and irreversibly stops all its local spending.
func (h *LocalCreditHolder) Fence() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fenced = true
	for _, c := range h.open {
		if c != nil {
			c.stopLocked()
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
	remaining   atomic.Int64
	spent       int64 // guarded by holder.mu
}

const stoppedCredits = -1

// Spend takes n tokens, or none if the grant cannot be used. Check the primary before
// spending so an idle holder learns of promotion even if its grant was lost in failover.
// This read does not mutate the ledger or take the tenant quota lock.
func (c *LocalCredits) Spend(ctx context.Context, n int64) bool {
	if n < 0 || c.remaining.Load() < n {
		return false
	}
	epoch, err := replayQuotaEpoch(c.holder.api.RDB.DB(ctx))
	if err != nil {
		return false
	}
	if epoch != c.Reservation.Epoch {
		c.Stop()
		return false
	}
	for {
		left := c.remaining.Load()
		if left < n || left == stoppedCredits {
			return false
		}
		if c.remaining.CompareAndSwap(left, left-n) {
			return true
		}
	}
}

// Remaining reports what can still be spent. It is zero once spending has stopped.
func (c *LocalCredits) Remaining() int64 {
	return max(c.remaining.Load(), 0)
}

// Stop ends spending and reports how many tokens were spent. Every later Spend fails, and a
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
