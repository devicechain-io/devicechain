// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"
)

// Why an accepted plan is not being read. The agent reports these to the platform.
const (
	HaltedExpired  = "the platform has not refreshed this plan in time"
	HaltedAtSite   = "reading is stopped at the site"
	HaltedStopping = "a worker of the previous plan has not stopped yet"
	HaltedSpool    = "the local spool is nearly full"
)

// ErrStopped tells a worker that its plan was replaced, removed or stopped.
var ErrStopped = errors.New("the plan of this worker has ended")

// Reading is one good value of one metric of one child device.
type Reading struct {
	Child, Metric string
	Value         float64
	At            time.Time
}

// Sample is what a driver read for one point of its source. At is when that read completed. A read
// that failed carries Err, and then Value is never looked at.
type Sample struct {
	Point int
	Value float64
	At    time.Time
	Err   error
}

// Emit takes the samples of one round of reading. After an error the driver returns: what could
// not be kept is lost and counted, never offered a second time.
type Emit func(samples []Sample) error

// Driver reads one source until ctx ends or the connection fails. The supervisor runs it again
// after an error, with a growing delay, so a driver has no retry loop of its own.
type Driver func(ctx context.Context, src Source, dial Dial, emit Emit) error

// SinkWait bounds a Sink. Ending a plan waits for a value on its way out before it waits for the
// workers, so this is shorter than that second wait.
const SinkWait = 3 * time.Second

// Sink keeps the readings of one round, all of one source, and says how many it kept. It returns
// within SinkWait.
type Sink func(ctx context.Context, readings []Reading) (kept int, err error)

// Supervisor runs at most one plan at a time.
type Supervisor struct {
	gateway  string
	site     Site
	drivers  map[string]Driver
	sink     Sink
	log      *slog.Logger
	joinWait time.Duration
	changed  chan struct{}
	// crowded says that the spool must be left to other devices. It may ask a server.
	crowded func() bool
	paused  atomic.Bool // its last answer
	// until is a copy of deadline for workers, which must not wait for control.
	until  atomic.Pointer[time.Time]
	kept   atomic.Int64
	faults atomic.Int64
	active atomic.Bool

	// control admits one start or stop of workers at a time.
	control  sync.Mutex
	plan     *Plan // what the platform wants
	deadline time.Time
	running  *Plan // what workers were started for
	cancel   context.CancelFunc
	workers  chan struct{} // closed when every worker that was ever started has returned
	halted   string

	// fence is held for reading while a value leaves, and for writing while generation moves. So
	// when a plan has ended, no value of it is on its way and none can follow.
	fence      sync.RWMutex
	generation uint64
}

// New builds a supervisor for the children of one gateway. It has no plan yet.
func New(gateway string, site Site, drivers map[string]Driver, sink Sink, crowded func() bool, log *slog.Logger) *Supervisor {
	none := make(chan struct{})
	close(none)
	return &Supervisor{gateway: gateway, site: site, drivers: drivers, sink: sink, crowded: crowded, log: log,
		joinWait: 5 * time.Second, changed: make(chan struct{}, 1), workers: none}
}

// Judge says whether this agent can and may run a plan, without running it.
func (s *Supervisor) Judge(raw []byte) (*Plan, error) {
	p, err := Parse(raw, s.gateway, s.drivers)
	if err != nil || p == nil {
		return nil, err
	}
	if err := s.site.allows(p); err != nil {
		return nil, err
	}
	return p, nil
}

// Set replaces the plan and may run it for lease. A nil plan reads nothing. When it returns, no
// value of the previous plan can be emitted any more.
func (s *Supervisor) Set(plan *Plan, lease time.Duration) {
	if plan.reads() {
		s.paused.Store(s.crowded())
	}
	s.control.Lock()
	defer s.control.Unlock()
	s.plan = plan
	s.allowFor(lease)
	s.reconcile()
}

// Renew lets the current plan run for lease from now.
func (s *Supervisor) Renew(lease time.Duration) {
	s.control.Lock()
	defer s.control.Unlock()
	s.allowFor(lease)
	s.reconcile()
}

func (s *Supervisor) allowFor(lease time.Duration) {
	until := time.Now().Add(lease)
	s.deadline = until
	s.until.Store(&until)
}

// may is asked right before every connect and every request, so that nothing waits for the next
// look of Watch.
func (s *Supervisor) may(ctx context.Context) error {
	until := s.until.Load()
	if ctx.Err() != nil || until == nil || !time.Now().Before(*until) || s.site.stopped() {
		return ErrStopped
	}
	return nil
}

// Halted says why the plan is not running, or "" when it runs or asks for nothing.
func (s *Supervisor) Halted() string {
	s.control.Lock()
	defer s.control.Unlock()
	return s.halted
}

// Reads reports whether there is a plan that asks for readings.
func (s *Supervisor) Reads() bool {
	s.control.Lock()
	defer s.control.Unlock()
	return s.plan.reads()
}

// Counts are the readings kept, and the reads, connections and writes that failed.
func (s *Supervisor) Counts() (kept, faults int64) { return s.kept.Load(), s.faults.Load() }

// Paused reports whether the spool was too full to read at the last look.
func (s *Supervisor) Paused() bool { return s.paused.Load() }

// Active reports whether workers are running for a plan. It never waits.
func (s *Supervisor) Active() bool { return s.active.Load() }

// Changed has a value after Halted changed by itself.
func (s *Supervisor) Changed() <-chan struct{} { return s.changed }

// Watch ends a plan when its time is up, the site stops it or the spool is nearly full, until ctx
// ends. Then it stops everything.
func (s *Supervisor) Watch(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.Set(nil, 0)
			return
		case <-tick.C:
			s.paused.Store(s.Reads() && s.crowded())
			s.control.Lock()
			before := s.halted
			s.reconcile()
			if s.halted != before {
				select {
				case s.changed <- struct{}{}:
				default:
				}
			}
			s.control.Unlock()
		}
	}
}

// reconcile makes what runs match what may run. The caller holds control.
func (s *Supervisor) reconcile() {
	why := ""
	switch {
	case !s.plan.reads():
	case s.site.stopped():
		why = HaltedAtSite
	case !time.Now().Before(s.deadline):
		why = HaltedExpired
	case s.paused.Load():
		why = HaltedSpool
	}
	if s.running != nil && (s.running != s.plan || why != "") {
		s.stop()
	}
	if s.plan.reads() && s.running == nil && why == "" {
		select {
		case <-s.workers:
			s.start()
		default:
			// Two workers must never talk to one controller. The next tick looks again.
			why = HaltedStopping
		}
	}
	if why != s.halted {
		s.log.Info("industrial reads", "halted", why)
	}
	s.halted = why
}

func (s *Supervisor) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.running, s.cancel, s.workers = s.plan, cancel, make(chan struct{})
	s.active.Store(true)
	var group sync.WaitGroup
	for _, src := range s.plan.Sources {
		emit := s.emitter(ctx, s.generation, src)
		dial := s.dialer(ctx, src.Endpoint)
		group.Go(func() { s.work(ctx, src, dial, emit) })
	}
	go func(done chan struct{}) {
		group.Wait()
		close(done)
	}(s.workers)
}

func (s *Supervisor) stop() {
	s.cancel()
	s.fence.Lock()
	s.generation++
	s.fence.Unlock()
	s.running = nil
	s.active.Store(false)
	select {
	case <-s.workers:
	case <-time.After(s.joinWait):
		s.log.Error("a worker for industrial reads does not stop; nothing it reads is used")
	}
}

func (s *Supervisor) work(ctx context.Context, src Source, dial Dial, emit Emit) {
	const first, longest = time.Second, time.Minute
	for wait := first; ctx.Err() == nil; wait = min(2*wait, longest) {
		began := time.Now()
		err := s.drive(ctx, src, dial, emit)
		if ctx.Err() != nil {
			return
		}
		s.faults.Add(1)
		if time.Since(began) > longest {
			wait = first
		}
		s.log.Warn("industrial source failed; trying again", "endpoint", src.Endpoint, "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(wait/2 + rand.N(wait/2)):
		}
	}
}

// drive keeps a fault in one driver from ending the agent, which also carries everyone else's data.
func (s *Supervisor) drive(ctx context.Context, src Source, dial Dial, emit Emit) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("driver panic: %v", r)
		}
	}()
	return s.drivers[src.Driver](ctx, src, dial, emit)
}

func (s *Supervisor) emitter(ctx context.Context, generation uint64, src Source) Emit {
	return func(samples []Sample) error {
		readings := make([]Reading, 0, len(samples))
		for _, sample := range samples {
			if sample.Err != nil || sample.At.IsZero() || sample.Point < 0 || sample.Point >= len(src.Points) {
				s.faults.Add(1)
				continue
			}
			point := src.Points[sample.Point]
			value, ok := point.convert(sample.Value)
			if !ok {
				s.faults.Add(1)
				continue
			}
			readings = append(readings, Reading{point.Child, point.Metric, value, sample.At})
		}
		s.fence.RLock()
		defer s.fence.RUnlock()
		if s.generation != generation {
			return ErrStopped
		}
		if len(readings) == 0 {
			return nil
		}
		kept, err := s.sink(ctx, readings)
		s.kept.Add(int64(kept))
		s.faults.Add(int64(len(readings) - kept))
		return err
	}
}
