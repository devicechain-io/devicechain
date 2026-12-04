// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"sync"
	"sync/atomic"
)

// LocalCredits spends one reservation inside the process that holds it. Spending is a single
// compare-and-swap, with no call to the store. Stop ends spending irreversibly, and only after
// Stop has returned may the holder close the reservation.
type LocalCredits struct {
	Reservation ReplayQuotaReservation
	remaining   atomic.Int64
	stop        sync.Once
	spent       int64
}

const stoppedCredits = -1

// Keep stopped counters for the life of the process. A delayed reply can arrive after
// Stop or after a closed reply, and must never install a fresh counter.
var replayLocalCredits sync.Map

func NewLocalCredits(r ReplayQuotaReservation) *LocalCredits {
	c := &LocalCredits{Reservation: r}
	c.remaining.Store(r.Tokens)
	if r.State != ReplayQuotaOpen || r.ID == "" || r.Tokens <= 0 {
		c.Stop()
	}
	if r.ID == "" {
		return c
	}
	stored, _ := replayLocalCredits.LoadOrStore(r.ID, c)
	counter := stored.(*LocalCredits)
	if r.State != ReplayQuotaOpen {
		counter.Stop()
	}
	return counter
}

// Spend takes n tokens, or none when fewer remain or spending has stopped.
func (c *LocalCredits) Spend(n int64) bool {
	if n < 0 {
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
	c.stop.Do(func() { c.spent = c.Reservation.Tokens - c.remaining.Swap(stoppedCredits) })
	return c.spent
}
