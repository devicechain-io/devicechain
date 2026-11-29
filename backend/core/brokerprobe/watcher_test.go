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

// gated is a Classifier whose first call blocks until released and answers Refused,
// and whose later calls answer Open at once.
type gated struct {
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (g *gated) Classify(context.Context) Result {
	g.mu.Lock()
	g.calls++
	first := g.calls == 1
	g.mu.Unlock()
	if !first {
		return Open
	}
	close(g.entered)
	<-g.release
	return Refused
}

// An older probe finishing after a newer one has recorded must not overwrite it: here
// the broker was seen refusing, then seen open, and the refusal arrives last.
func TestAnOlderProbeCannotOverwriteANewerResult(t *testing.T) {
	g := &gated{entered: make(chan struct{}), release: make(chan struct{})}
	counter := newTestCounter()
	w, err := NewWatcher(g, counter)
	if err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		r  Result
		ok bool
	}
	older := make(chan outcome, 1)
	go func() {
		r, ok := w.ProbeNow(context.Background())
		older <- outcome{r, ok}
	}()
	<-g.entered
	if r, ok := w.ProbeNow(context.Background()); r != Open || !ok {
		t.Fatalf("newer probe = %q, %v; want open, recorded", r, ok)
	}
	close(g.release)
	o := <-older
	if o.ok {
		t.Error("the older probe's result was recorded over the newer one")
	}
	if w.BoundaryHeld() {
		t.Error("held after an open broker was seen; the older refusal overwrote it")
	}
	// Both answers are counted: the open one must reach the alert either way.
	for r, want := range map[Result]float64{Open: 1, Refused: 1} {
		if got := testutil.ToFloat64(counter.WithLabelValues(string(r))); got != want {
			t.Errorf("%s = %v, want %v", r, got, want)
		}
	}
}

func TestTheCounterIsPreSeededAndCountsEveryResult(t *testing.T) {
	w, _, counter := newTestWatcher(t, Open, Refused, Refused, Unreachable, Inconclusive)
	if got := testutil.CollectAndCount(counter); got != len(Results) {
		t.Fatalf("series before any probe = %d, want %d pre-seeded", got, len(Results))
	}
	for range 5 {
		w.ProbeNow(context.Background())
	}
	for r, want := range map[Result]float64{Open: 1, Refused: 2, Unreachable: 1, Inconclusive: 1} {
		if got := testutil.ToFloat64(counter.WithLabelValues(string(r))); got != want {
			t.Errorf("%s = %v, want %v", r, got, want)
		}
	}
}

func TestNewWatcherRefusesWhatItCannotRunWith(t *testing.T) {
	if _, err := NewWatcher(nil, newTestCounter()); err == nil {
		t.Error("NewWatcher accepted a nil classifier")
	}
	if _, err := NewWatcher(&scripted{answers: []Result{Refused}}, nil); err == nil {
		t.Error("NewWatcher accepted a nil counter")
	}
	wrong := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "x", Help: "x"}, []string{"a", "b"})
	if _, err := NewWatcher(&scripted{answers: []Result{Refused}}, wrong); err == nil {
		t.Error("NewWatcher accepted a counter with the wrong labels")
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
