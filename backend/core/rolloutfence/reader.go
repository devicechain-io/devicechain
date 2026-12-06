// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

type snapshot struct {
	floors    map[string]int64
	pending   map[string]PendingRaise
	expiresAt time.Time
}

// Reader refreshes committed floors off the request path. Allows reads a
// single in-memory snapshot for the entire requirement.
type Reader struct {
	ledger  *Ledger
	refresh sync.Mutex
	current atomic.Pointer[snapshot]
}

func (l *Ledger) NewReader() *Reader { return &Reader{ledger: l} }

func (r *Reader) Refresh(ctx context.Context) error {
	r.refresh.Lock()
	defer r.refresh.Unlock()

	expiresAt := time.Now().Add(r.ledger.lifetime)
	floors, pending, err := r.ledger.floorState(r.ledger.db.WithContext(ctx), nil)
	if err != nil {
		r.current.Store(nil)
		return err
	}
	r.current.Store(&snapshot{floors: floors, pending: pending, expiresAt: expiresAt})
	return nil
}

func (r *Reader) Allows(required map[string]int64) bool {
	s := r.current.Load()
	if s == nil || !time.Now().Before(s.expiresAt) || !validRequirements(required) {
		return false
	}
	for area, level := range required {
		if s.pending[area].Epoch != 0 || s.floors[area] < level {
			return false
		}
	}
	return true
}

// Pending reports a prepared but uncommitted raise from the current snapshot.
func (r *Reader) Pending(area string) (PendingRaise, bool) {
	s := r.current.Load()
	if s == nil || !time.Now().Before(s.expiresAt) {
		return PendingRaise{}, false
	}
	pending, ok := s.pending[area]
	return pending, ok
}

// RunParticipant refreshes the reader and renews the startup registration
// immediately and on every tick until shutdown. The heartbeat closure uses
// the current projected token. The ledger retains the incarnation until drain.
func (r *Reader) RunParticipant(ctx context.Context, period time.Duration, heartbeat func(context.Context) error, report func(error)) error {
	if period <= 0 || period >= r.ledger.lifetime || heartbeat == nil || report == nil {
		return errors.New("rollout fence: heartbeat, error reporter and period shorter than the heartbeat lifetime required")
	}
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, period)
		err := r.Refresh(attempt)
		cancel()
		if err != nil {
			report(err)
		}
		attempt, cancel = context.WithTimeout(ctx, period)
		err = heartbeat(attempt)
		cancel()
		if err != nil {
			report(err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	r.current.Store(nil)
	return ctx.Err()
}
