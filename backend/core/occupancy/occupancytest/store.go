// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package occupancytest is an in-memory occupancy.Store for tests: linearizable, with the
// entry expiry and the revision checks the broker's key-value bucket has, on a clock the
// test moves and with failures the test switches on.
//
// What it reproduces of the real store, which the tests in core/messaging hold the real
// one to as well: Get on an absent or expired key answers occupancy.ErrNotFound; Create
// over a live key and Update at another revision answer occupancy.ErrConflict; Create over
// an expired key succeeds; every write restarts the entry's lifetime.
package occupancytest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/occupancy"
)

// ErrDown is what every call answers while the store is failing.
var ErrDown = errors.New("occupancytest: store is down")

// Clock is a clock a test moves by hand, safe to share between ledgers and a store.
type Clock struct {
	mu   sync.Mutex
	now  time.Time
	wall bool
}

// NewClock starts a clock at an arbitrary fixed instant.
func NewClock() *Clock { return &Clock{now: time.Unix(1_800_000_000, 0)} }

// WallClock is a clock that reads the real time, for a test that drives a ledger's own
// background timers (which run on the real clock) and needs the store to expire entries
// on the same one. It cannot be moved.
func WallClock() *Clock { return &Clock{wall: true} }

// Now is the current instant.
func (c *Clock) Now() time.Time {
	if c.wall {
		return time.Now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	if c.wall {
		panic("occupancytest: a wall clock cannot be advanced")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type entry struct {
	value []byte
	rev   uint64
	at    time.Time
}

// Store is the fake. The zero value is not usable; build one with NewStore.
type Store struct {
	clock *Clock
	ttl   time.Duration

	mu      sync.Mutex
	entries map[string]entry
	rev     uint64
	down    bool
	calls   int
}

// NewStore builds a store whose entries expire ttl after their last write on clock.
func NewStore(clock *Clock, ttl time.Duration) *Store {
	return &Store{clock: clock, ttl: ttl, entries: map[string]entry{}}
}

// SetDown makes every call fail (true) or work again (false).
func (s *Store) SetDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// Calls is how many calls the store has answered, failures included.
func (s *Store) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// Value is a key's live value, or nil.
func (s *Store) Value(key string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.live(key)
	if !ok {
		return nil
	}
	return e.value
}

// live returns a key's entry unless it is absent or expired. The caller holds mu.
func (s *Store) live(key string) (entry, bool) {
	e, ok := s.entries[key]
	if !ok || s.clock.Now().Sub(e.at) >= s.ttl {
		return entry{}, false
	}
	return e, true
}

// enter counts a call and reports whether it should fail. The caller holds mu.
func (s *Store) enter(ctx context.Context) error {
	s.calls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.down {
		return ErrDown
	}
	return nil
}

func (s *Store) put(key string, value []byte) uint64 {
	s.rev++
	s.entries[key] = entry{value: append([]byte(nil), value...), rev: s.rev, at: s.clock.Now()}
	return s.rev
}

func (s *Store) Get(ctx context.Context, key string) ([]byte, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx); err != nil {
		return nil, 0, err
	}
	e, ok := s.live(key)
	if !ok {
		return nil, 0, occupancy.ErrNotFound
	}
	return append([]byte(nil), e.value...), e.rev, nil
}

func (s *Store) Create(ctx context.Context, key string, value []byte) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx); err != nil {
		return 0, err
	}
	if _, ok := s.live(key); ok {
		return 0, occupancy.ErrConflict
	}
	return s.put(key, value), nil
}

func (s *Store) Update(ctx context.Context, key string, value []byte, rev uint64) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx); err != nil {
		return 0, err
	}
	if e, ok := s.live(key); !ok || e.rev != rev {
		return 0, occupancy.ErrConflict
	}
	return s.put(key, value), nil
}

func (s *Store) Put(ctx context.Context, key string, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx); err != nil {
		return err
	}
	s.put(key, value)
	return nil
}

func (s *Store) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx); err != nil {
		return err
	}
	delete(s.entries, key)
	return nil
}
