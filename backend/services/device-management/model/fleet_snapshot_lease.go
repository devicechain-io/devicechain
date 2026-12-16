// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"sync/atomic"
	"time"
)

// snapshotLease is one published activation: open until a deadline, in a generation.
// The generation changes every time activation closes, so a check taken under one open
// lease can never be validated by a later reopening.
type snapshotLease struct {
	until time.Time
	gen   uint64
	open  bool
}

// snapshotLeaseCell holds the deadline and the generation together in ONE atomic
// pointer, so no reader can pair a fresh deadline with a stale generation or the other
// way round. The only transitions are:
//   - close: an open lease is replaced by a closed one in the next generation;
//   - expiry: a reader that finds an open lease past its deadline closes it the same way;
//   - renewal: an open, still-live lease is replaced by one with a new deadline in the
//     same generation, by compare-and-swap from the exact pointer that was judged live;
//   - opening: a closed lease is replaced by an open one in the closed lease's generation,
//     which no open lease has used before.
//
// A renewal or opening whose compare-and-swap loses closes instead of retrying.
type snapshotLeaseCell struct{ p atomic.Pointer[snapshotLease] }

var snapshotLeaseNone = &snapshotLease{}

// current returns the lease as of now, closing an expired one first.
func (c *snapshotLeaseCell) current(now time.Time) *snapshotLease {
	for {
		cur := c.p.Load()
		if cur == nil {
			if c.p.CompareAndSwap(nil, snapshotLeaseNone) {
				return snapshotLeaseNone
			}
			continue
		}
		if !cur.open || now.Before(cur.until) {
			return cur
		}
		c.p.CompareAndSwap(cur, &snapshotLease{gen: cur.gen + 1})
	}
}

// close withdraws an open lease. A closed one stays as it is.
func (c *snapshotLeaseCell) close() {
	for {
		cur := c.p.Load()
		if cur == nil || !cur.open {
			return
		}
		if c.p.CompareAndSwap(cur, &snapshotLease{gen: cur.gen + 1}) {
			return
		}
	}
}

// publish renews or opens from from, which the caller judged with current at now. It
// returns the lease it stored, or nil after closing: when until is not after now, when
// from is an open lease that is no longer live, or when the cell changed since.
func (c *snapshotLeaseCell) publish(from *snapshotLease, now, until time.Time) *snapshotLease {
	if from == nil || !now.Before(until) || (from.open && !now.Before(from.until)) {
		c.close()
		return nil
	}
	next := &snapshotLease{until: until, gen: from.gen, open: true}
	if !c.p.CompareAndSwap(from, next) {
		c.close()
		return nil
	}
	return next
}

// holds reports whether l is still the open lease's generation at now, and now is
// still before l's own deadline: a renewal never extends a check taken earlier.
func (c *snapshotLeaseCell) holds(l snapshotLease, now time.Time) bool {
	cur := c.current(now)
	return l.open && cur.open && cur.gen == l.gen && now.Before(l.until)
}

// Store and Load keep the earlier pointer-shaped surface for the ledger participant and
// its tests: Store(nil) closes, Store(&t) renews or opens to t, Load returns the open
// deadline or nil.
func (c *snapshotLeaseCell) Store(until *time.Time) {
	now := time.Now()
	if until == nil {
		c.close()
		return
	}
	c.publish(c.current(now), now, *until)
}

func (c *snapshotLeaseCell) Load() *time.Time {
	cur := c.current(time.Now())
	if !cur.open {
		return nil
	}
	until := cur.until
	return &until
}

// snapshotActivationSource is the one activation interface every snapshot write checks,
// whichever route proves the writers converged: the opted-in census or the rollout
// ledger participant. A write takes the lease before BEGIN, bounds its transaction by the
// lease's deadline, and requires holdsSnapshotLease before it commits.
type snapshotActivationSource interface {
	snapshotLease() (snapshotLease, bool)
	holdsSnapshotLease(snapshotLease) bool
}

// snapshotSource is the installed route, or nil when snapshot activation has none. The
// census, installed only on an opted-in replica, is the route there.
func (api *Api) snapshotSource() snapshotActivationSource {
	switch {
	case api == nil:
		return nil
	case api.snapshotScale != nil:
		return api.snapshotScale
	case api.fleetSnapshots != nil:
		return api.fleetSnapshots
	}
	return nil
}

func (api *Api) snapshotLease() (snapshotActivationSource, snapshotLease, bool) {
	src := api.snapshotSource()
	if src == nil {
		return nil, snapshotLease{}, false
	}
	l, ok := src.snapshotLease()
	return src, l, ok
}

// snapshotGuard returns a check that stays true only while the lease open now stays
// open in its generation and before its deadline. Always false when nothing is open.
func (api *Api) snapshotGuard() func() bool {
	src, l, ok := api.snapshotLease()
	if !ok {
		return func() bool { return false }
	}
	return func() bool { return src.holdsSnapshotLease(l) }
}
