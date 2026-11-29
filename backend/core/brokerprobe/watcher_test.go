// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package brokerprobe

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// scripted is a Classifier that answers from a list, then repeats the last answer.
// A "panic" entry panics.
type scripted struct {
	mu      sync.Mutex
	answers []Result
	calls   int
}

const panicResult Result = "panic"

func (s *scripted) Classify(context.Context) Result {
	s.mu.Lock()
	i := s.calls
	if i >= len(s.answers) {
		i = len(s.answers) - 1
	}
	r := s.answers[i]
	s.calls++
	s.mu.Unlock()
	if r == panicResult {
		panic("scripted probe panic")
	}
	return r
}

// fakeClock is a settable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Name: MetricName, Help: MetricHelp}, []string{MetricLabel})
}

func newTestWatcher(t *testing.T, answers ...Result) (*Watcher, *fakeClock, *prometheus.CounterVec) {
	t.Helper()
	counter := newTestCounter()
	w, err := NewWatcher(&scripted{answers: answers}, counter)
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	w.now = clock.now
	return w, clock, counter
}

func TestBoundaryHeldFollowsTheLastResult(t *testing.T) {
	w, _, _ := newTestWatcher(t, Refused, Open, Unreachable, Inconclusive, Refused)
	if w.BoundaryHeld() {
		t.Fatal("held before any probe; a watcher with no answer must read as not held")
	}
	for i, want := range []bool{true, false, true, false, true} {
		r, ok := w.ProbeNow(context.Background())
		if !ok {
			t.Fatalf("probe %d recorded nothing", i)
		}
		if got := w.BoundaryHeld(); got != want {
			t.Errorf("after %q: BoundaryHeld = %v, want %v", r, got, want)
		}
	}
}

func TestAStaleResultIsNotHeld(t *testing.T) {
	w, clock, _ := newTestWatcher(t, Refused)
	w.ProbeNow(context.Background())
	clock.advance(staleAfterIntervals*DefaultInterval - time.Second)
	if !w.BoundaryHeld() {
		t.Fatal("not held just inside three intervals")
	}
	clock.advance(time.Second)
	if w.BoundaryHeld() {
		t.Error("held three intervals after the last probe; a stalled watcher must not vouch for the boundary")
	}
	// A fresh probe restores it.
	w.ProbeNow(context.Background())
	if !w.BoundaryHeld() {
		t.Error("not held after a fresh refused probe")
	}
}

func TestAPanickingProbeIsRecoveredAndNotHeld(t *testing.T) {
	w, _, counter := newTestWatcher(t, Refused, panicResult, Refused)
	w.ProbeNow(context.Background())
	if !w.BoundaryHeld() {
		t.Fatal("not held after refused")
	}
	if _, ok := w.ProbeNow(context.Background()); ok {
		t.Error("a panicking probe reported a result")
	}
	if w.BoundaryHeld() {
		t.Error("held after a probe panicked; the earlier refused must not survive it")
	}
	w.ProbeNow(context.Background())
	if !w.BoundaryHeld() {
		t.Error("not held after the next refused probe")
	}
	if got := testutil.ToFloat64(counter.WithLabelValues(string(Refused))); got != 2 {
		t.Errorf("refused count = %v, want 2 (the panic counts nothing)", got)
	}
}

func TestAProbeCutShortByShutdownRecordsNothing(t *testing.T) {
	w, _, counter := newTestWatcher(t, Refused, Open)
	w.ProbeNow(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := w.ProbeNow(ctx); ok {
		t.Error("a probe under a cancelled context recorded a result")
	}
	if got := testutil.ToFloat64(counter.WithLabelValues(string(Open))); got != 0 {
		t.Errorf("open count = %v, want 0", got)
	}
	if w.BoundaryHeld() {
		t.Error("held after a probe was cut short; the earlier refused must not survive it")
	}
}

func TestRunClearsTheObservationWhenItStops(t *testing.T) {
	s := signalling{calls: make(chan struct{})}
	w, err := NewWatcher(s, newTestCounter())
	if err != nil {
		t.Fatal(err)
	}
	w.interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	// The second call begins only after the first answer (refused) was recorded.
	for range 2 {
		<-s.calls
	}
	if !w.BoundaryHeld() {
		t.Fatal("not held while Run is probing a refusing broker")
	}
	cancel()
	go func() {
		for range s.calls {
		}
	}()
	<-done
	close(s.calls)
	if w.BoundaryHeld() {
		t.Error("held after Run returned; a stopped watcher must not vouch for the boundary")
	}
}

// gated is a Classifier whose first call signals entered, blocks until released and
// answers first; every later call signals later and answers rest at once.
type gated struct {
	first, rest Result
	entered     chan struct{}
	release     chan struct{}
	later       chan struct{}
	mu          sync.Mutex
	calls       int
}

func newGated(first, rest Result) *gated {
	return &gated{first: first, rest: rest, entered: make(chan struct{}), release: make(chan struct{}), later: make(chan struct{}, 8)}
}

func (g *gated) Classify(context.Context) Result {
	g.mu.Lock()
	g.calls++
	isFirst := g.calls == 1
	g.mu.Unlock()
	if !isFirst {
		g.later <- struct{}{}
		return g.rest
	}
	close(g.entered)
	<-g.release
	return g.first
}

type probeOutcome struct {
	r  Result
	ok bool
}

// runSerializedPair starts probe A (gated), then probe B while A is in flight, checks
// that B does not begin until A has finished, and returns both outcomes.
func runSerializedPair(t *testing.T, w *Watcher, g *gated) (a, b probeOutcome) {
	t.Helper()
	aDone := make(chan probeOutcome, 1)
	go func() { r, ok := w.ProbeNow(context.Background()); aDone <- probeOutcome{r, ok} }()
	<-g.entered
	bDone := make(chan probeOutcome, 1)
	go func() { r, ok := w.ProbeNow(context.Background()); bDone <- probeOutcome{r, ok} }()
	// An absence can only be shown by waiting; this bounds how long the second probe
	// is given to (wrongly) start alongside the first.
	select {
	case <-g.later:
		t.Fatal("a second probe ran while the first was still in flight")
	case <-time.After(200 * time.Millisecond):
	}
	close(g.release)
	a = <-aDone
	<-g.later
	b = <-bDone
	return a, b
}

// The broker is seen refusing, then seen open. Recorded in observation order, the
// watcher ends not held.
func TestProbesAreSerializedSoTheLaterObservationWins(t *testing.T) {
	g := newGated(Refused, Open)
	w, err := NewWatcher(g, newTestCounter())
	if err != nil {
		t.Fatal(err)
	}
	a, b := runSerializedPair(t, w, g)
	if !a.ok || a.r != Refused || !b.ok || b.r != Open {
		t.Fatalf("outcomes = %+v, %+v; want refused then open, both recorded", a, b)
	}
	if w.BoundaryHeld() {
		t.Error("held after the later probe saw the broker open")
	}
}

// The reverse: the probe that STARTED first is the one that sees the broker open. Its
// admission must be recorded, not discarded for having started earlier.
func TestAnEarlierStartedProbesAdmissionIsNotDiscarded(t *testing.T) {
	g := newGated(Open, Refused)
	counter := newTestCounter()
	w, err := NewWatcher(g, counter)
	if err != nil {
		t.Fatal(err)
	}
	a, b := runSerializedPair(t, w, g)
	if !a.ok || a.r != Open {
		t.Errorf("the first probe's admission = %+v; want open, recorded", a)
	}
	if !b.ok || b.r != Refused {
		t.Errorf("the second probe = %+v; want refused, recorded", b)
	}
	if got := testutil.ToFloat64(counter.WithLabelValues(string(Open))); got != 1 {
		t.Errorf("open count = %v, want 1", got)
	}
}

// A probe still in flight when the watcher stops must not restore a held state after
// the stop cleared it.
func TestAProbeInFlightAtStopDoesNotRecord(t *testing.T) {
	g := newGated(Refused, Refused)
	w, err := NewWatcher(g, newTestCounter())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan probeOutcome, 1)
	go func() { r, ok := w.ProbeNow(context.Background()); done <- probeOutcome{r, ok} }()
	<-g.entered
	w.stop() // what Run does as it returns
	close(g.release)
	if o := <-done; o.ok {
		t.Errorf("a probe that began before the stop recorded %q", o.r)
	}
	if w.BoundaryHeld() {
		t.Error("held after the watcher stopped")
	}
	// A probe begun after the stop records as usual.
	if _, ok := w.ProbeNow(context.Background()); !ok || !w.BoundaryHeld() {
		t.Error("a probe begun after the stop did not record")
	}
}

// signalling is a Classifier that refuses and reports each call on a channel.
type signalling struct{ calls chan struct{} }

func (s signalling) Classify(context.Context) Result {
	s.calls <- struct{}{}
	return Refused
}

// Run probes at start, keeps probing on the interval, and returns when its context is
// done.
func TestRunProbesAtStartAndOnTheInterval(t *testing.T) {
	s := signalling{calls: make(chan struct{})}
	w, err := NewWatcher(s, newTestCounter())
	if err != nil {
		t.Fatal(err)
	}
	w.interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	for i := range 3 {
		select {
		case <-s.calls:
		case <-time.After(5 * time.Second):
			t.Fatalf("Run made only %d probes in 5s", i)
		}
	}
	// The first two probes were recorded before the third began.
	if !w.BoundaryHeld() {
		t.Error("not held while Run is probing a refusing broker")
	}
	cancel()
	// Drain a probe that may be in flight on the cancelled context.
	go func() {
		for range s.calls {
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
	close(s.calls)
}
