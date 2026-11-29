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
	// state before the first probe and after a probe panicked.
	last Result
	// at is when last was recorded.
	at time.Time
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
// when ctx is done.
func (w *Watcher) Run(ctx context.Context) {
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
// result was recorded: the probe panicked (the panic is recovered, logged, and clears
// the last result, so the watcher reads as not held), or ctx was done by the time it
// answered (a probe cut short by shutdown says nothing about the broker).
//
// A caller deciding whether to start at all calls this once before Run.
func (w *Watcher) ProbeNow(ctx context.Context) (result Result, ok bool) {
	defer func() {
		if p := recover(); p != nil {
			w.mu.Lock()
			w.last, w.at = "", w.now()
			w.mu.Unlock()
			log.Error().Interface("panic", p).Msg("The broker probe panicked; the broker boundary now reads as NOT held until a probe completes.")
			result, ok = "", false
		}
	}()
	r := w.classifier.Classify(ctx)
	if ctx.Err() != nil {
		return "", false
	}
	w.record(r)
	return r, true
}

// record stores r and counts it.
func (w *Watcher) record(r Result) {
	w.mu.Lock()
	previous := w.last
	w.last, w.at = r, w.now()
	w.mu.Unlock()
	w.counter.WithLabelValues(string(r)).Inc()
	if r == Open && previous != Open {
		log.Error().Msg("The broker accepted an anonymous connection: the broker boundary is NOT held.")
	} else if r != Open && previous == Open {
		log.Info().Str("result", string(r)).Msg("The broker no longer accepts an anonymous connection; the broker boundary is held again.")
	}
}

// BoundaryHeld reports whether the broker is known to refuse an anonymous client.
//
// It is true only when the most recent recorded result is Refused or Unreachable AND
// it was recorded less than three intervals ago. Before the first probe, after a probe
// panicked, and once the last result has gone stale, it is false. The check names the
// two results that hold rather than excluding Open, so a result this code does not
// know reads as not held.
func (w *Watcher) BoundaryHeld() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last != Refused && w.last != Unreachable {
		return false
	}
	return w.now().Sub(w.at) < staleAfterIntervals*w.interval
}
