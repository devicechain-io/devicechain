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
//
// 🔴 PROBES ARE SERIALIZED, WHOLE. One probe at a time runs from connect to record, so
// the order results are recorded in is the order they were observed in. Ordering by
// when a probe STARTED is not the same thing: a probe that started first can be the
// one that sees the broker open last, and discarding it would hide an admission.
type Watcher struct {
	classifier Classifier
	counter    *prometheus.CounterVec
	interval   time.Duration
	now        func() time.Time

	// probing is a one-slot semaphore held across a whole probe. A channel rather than
	// a mutex so a probe waiting its turn still honours its context.
	probing chan struct{}

	mu sync.Mutex
	// last is the most recent recorded result; "" means there is none, which is the
	// state before the first probe, after a probe panicked or was cut short, and after
	// Run returned.
	last Result
	// at is when last was recorded.
	at time.Time
	// epoch advances when Run returns. A probe records only if the epoch it began in is
	// still current, so a probe still in flight when the watcher stopped cannot restore
	// a held state after the stop cleared it.
	epoch uint64
}

// NewWatcher builds a watcher over classifier that counts every result on counter.
// The counter must have exactly the label MetricLabel; every result's series is
// pre-seeded at zero, so each exists from the first scrape.
//
// 🔴 READ result="open" AS A VALUE, NEVER THROUGH increase(). The zero does not make
// increase() safe: an admission is often the first thing a scrape sees of the series, which
// is then first seen already at 1, with no rise to read. The counter is per process and
// only ever rises, so `> 0` means "this process saw the broker open at least once".
//
// 🔴 AND AN ADMISSION AT START IS SCRAPED ONLY IF THE CALLER WAITS FOR IT. A caller that
// refuses to start on an open broker and exits at once takes its metrics with it, so no
// alert over this counter could report that case. The automation area therefore serves its
// operations port, not ready, for longer than a scrape interval before it exits.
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
		probing:    make(chan struct{}, 1),
	}, nil
}

// Run probes once immediately and then every interval until ctx is done. It returns
// when ctx is done, and stops the watcher as it does: the observation is cleared and
// any probe still in flight will not record, so a watcher that has stopped does not
// vouch for the boundary.
func (w *Watcher) Run(ctx context.Context) {
	defer w.stop()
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
//   - ctx was done before or while it ran: a probe cut short says nothing about the
//     broker;
//   - the watcher stopped (Run returned) after this probe began.
//
// The first two also clear the observation, so the watcher reads as not held until a
// probe completes. Probes run one at a time; a call waits for the one in flight. A
// caller deciding whether to start at all calls this once before Run.
func (w *Watcher) ProbeNow(ctx context.Context) (result Result, ok bool) {
	w.mu.Lock()
	epoch := w.epoch
	w.mu.Unlock()
	select {
	case w.probing <- struct{}{}:
	case <-ctx.Done():
		w.clear()
		return "", false
	}
	defer func() { <-w.probing }()
	defer func() {
		if p := recover(); p != nil {
			w.clear()
			log.Error().Interface("panic", p).Msg("The broker probe panicked; the broker boundary now reads as NOT held until a probe completes.")
			result, ok = "", false
		}
	}()
	r := w.classifier.Classify(ctx)
	if ctx.Err() != nil {
		w.clear()
		return "", false
	}
	return r, w.record(epoch, r)
}

// stop ends the watcher's lifecycle: the observation is cleared and every probe that
// began before now is barred from recording.
func (w *Watcher) stop() {
	w.mu.Lock()
	w.epoch++
	w.last, w.at = "", w.now()
	w.mu.Unlock()
}

// clear drops the observation.
func (w *Watcher) clear() {
	w.mu.Lock()
	w.last, w.at = "", w.now()
	w.mu.Unlock()
}

// holds reports whether r, when fresh, holds the boundary. It names the two results
// that do rather than excluding Open, so a result this code does not know does not.
func holds(r Result) bool {
	return r == Refused || r == Unreachable
}

// record counts r and, unless the watcher stopped after the probe began, stores it.
// Every completed answer is counted either way: an open broker seen once is worth an
// alert even if the watcher had already stopped.
func (w *Watcher) record(epoch uint64, r Result) bool {
	w.counter.WithLabelValues(string(r)).Inc()
	w.mu.Lock()
	if epoch != w.epoch {
		w.mu.Unlock()
		return false
	}
	previous := w.last
	w.last, w.at = r, w.now()
	w.mu.Unlock()
	switch {
	case r == Open && previous != Open:
		log.Error().Msg("The broker accepted an anonymous connection: the broker boundary is NOT held.")
	case r == Inconclusive && previous != Inconclusive:
		log.Warn().Msg("The broker probe could not tell whether an anonymous client would be admitted; the broker boundary reads as NOT held.")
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
