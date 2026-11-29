// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package brokerprobe

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// DefaultInterval is how often the Watcher probes after the first probe at start.
const DefaultInterval = 60 * time.Second

// staleAfterIntervals is how many intervals a result stays usable. A watcher that has
// not completed a probe for this long reads as NOT held, whatever it last saw: a
// stalled loop must not keep vouching for a boundary it has stopped checking.
const staleAfterIntervals = 3

// MetricName, MetricHelp and MetricLabel describe the probe counter. The caller
// registers it through its microservice, which fills the namespace and subsystem, so
// for the automation area it reads devicechain_automation_broker_probe_total:
//
//	ms.NewCounterVec(brokerprobe.MetricName, brokerprobe.MetricHelp, []string{brokerprobe.MetricLabel})
const (
	MetricName  = "broker_probe_total"
	MetricHelp  = "Anonymous broker connection probes by result (open means an anonymous client was let in)."
	MetricLabel = "result"
)

// Classifier makes one probe. *Probe is the production one.
type Classifier interface {
	Classify(ctx context.Context) Result
}

// Watcher probes at start and every interval, and answers BoundaryHeld from the most
// recent completed probe. It is safe for concurrent use.
type Watcher struct {
	classifier Classifier
	counter    *prometheus.CounterVec
	interval   time.Duration
	now        func() time.Time

	mu sync.Mutex
	// last is the most recent recorded result; "" means there is none, which is the
	// state before the first probe, after a probe panicked or was cut short, and after
	// Run returned.
	last Result
	// at is when last was recorded.
	at time.Time
	// started numbers probes in the order they began; recorded is the number of the
	// probe whose result last holds. A probe that finishes after a later-started one
	// has recorded is discarded, so an older observation never overwrites a newer one.
	started  uint64
	recorded uint64
}

// NewWatcher builds a watcher over classifier that counts every result on counter.
// The counter must have exactly the label MetricLabel; every result's series is
// pre-seeded at zero so an alert on increase() sees the first open.
//
// A nil classifier or counter is refused rather than tolerated: a watcher with no
// probe would answer "not held" forever for a reason nobody could see, and one with no
// counter would leave the open-broker alert blind.
func NewWatcher(classifier Classifier, counter *prometheus.CounterVec) (*Watcher, error) {
	if classifier == nil {
		return nil, errors.New("brokerprobe: watcher needs a classifier")
	}
	if counter == nil {
		return nil, errors.New("brokerprobe: watcher needs a counter")
	}
	for _, r := range Results {
		if _, err := counter.GetMetricWithLabelValues(string(r)); err != nil {
			return nil, fmt.Errorf("brokerprobe: counter does not take the label %q: %w", MetricLabel, err)
		}
	}
	return &Watcher{
		classifier: classifier,
		counter:    counter,
		interval:   DefaultInterval,
		now:        time.Now,
	}, nil
}

// Run probes once immediately and then every interval until ctx is done. It returns
// when ctx is done, and clears the observation as it does: a watcher that has stopped
// does not vouch for the boundary.
func (w *Watcher) Run(ctx context.Context) {
	defer w.clear(0)
	w.ProbeNow(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.ProbeNow(ctx)
		}
	}
}

// ProbeNow runs one probe, records it, and returns its result. ok is false when no
// result was recorded:
//
//   - the probe panicked: the panic is recovered and logged;
//   - ctx was done by the time it answered: a probe cut short by shutdown says nothing
//     about the broker;
//   - a probe that began later had already recorded: the older answer is discarded.
//
// The first two also clear the observation, so the watcher reads as not held until a
// probe completes. A caller deciding whether to start at all calls this once before Run.
func (w *Watcher) ProbeNow(ctx context.Context) (result Result, ok bool) {
	w.mu.Lock()
	w.started++
	gen := w.started
	w.mu.Unlock()
	defer func() {
		if p := recover(); p != nil {
			w.clear(gen)
			log.Error().Interface("panic", p).Msg("The broker probe panicked; the broker boundary now reads as NOT held until a probe completes.")
			result, ok = "", false
		}
	}()
	r := w.classifier.Classify(ctx)
	if ctx.Err() != nil {
		w.clear(gen)
		return "", false
	}
	return r, w.record(gen, r)
}

// clear drops the observation. gen is the probe that asked, or 0 for the watcher
// itself; a clear is never itself overwritten by an older probe finishing later.
func (w *Watcher) clear(gen uint64) {
	w.mu.Lock()
	w.last, w.at = "", w.now()
	if gen > w.recorded {
		w.recorded = gen
	}
	w.mu.Unlock()
}

// holds reports whether r, when fresh, holds the boundary. It names the two results
// that do rather than excluding Open, so a result this code does not know does not.
func holds(r Result) bool {
	return r == Refused || r == Unreachable
}

// record counts r and, unless a later-started probe has already recorded, stores it.
// Every completed answer is counted, superseded or not: an open broker seen once is
// worth an alert even if a later probe saw it closed first.
func (w *Watcher) record(gen uint64, r Result) bool {
	w.counter.WithLabelValues(string(r)).Inc()
	w.mu.Lock()
	if gen < w.recorded {
		w.mu.Unlock()
		return false
	}
	previous := w.last
	w.last, w.at, w.recorded = r, w.now(), gen
	w.mu.Unlock()
	switch {
	case r == Open && previous != Open:
		log.Error().Msg("The broker accepted an anonymous connection: the broker boundary is NOT held.")
	case r == Inconclusive && previous != Inconclusive:
		log.Warn().Msg("The broker probe connected but could not tell whether an anonymous client would be admitted (TLS or protocol failure); the broker boundary reads as NOT held.")
	case holds(r) && !holds(previous) && previous != "":
		log.Info().Str("result", string(r)).Msg("The broker refuses an anonymous connection again; the broker boundary is held.")
	}
	return true
}

// BoundaryHeld reports whether the broker is known to refuse an anonymous client.
//
// It is true only when the most recent recorded result is Refused or Unreachable AND
// it was recorded less than three intervals ago. Before the first probe, after a probe
// panicked or was cut short, after Run returned, and once the last result has gone
// stale, it is false.
func (w *Watcher) BoundaryHeld() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !holds(w.last) {
		return false
	}
	return w.now().Sub(w.at) < staleAfterIntervals*w.interval
}
