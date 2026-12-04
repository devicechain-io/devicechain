// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/brokerprobe"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

// boundaryCondition is the name of the readiness condition the broker boundary registers.
const boundaryCondition = "broker boundary"

// errBrokerOpenAtStart is the refusal to start: the broker let an anonymous client in.
var errBrokerOpenAtStart = errors.New("automation: the message broker accepted an anonymous connection, so this area refuses to start; " +
	"turn broker authentication on (an auth callout or per-area logins) and start the area again")

// errBoundaryNotHeld is the readiness condition's failure. It goes to the log, never to the probe body.
var errBoundaryNotHeld = errors.New("the broker is not known to refuse an anonymous client")

// boundary is the area's broker precondition, on this pod: the broker must refuse a client that
// presents nothing, because this area holds no broker credential and its safety rests on nothing
// else being able to reach the broker either.
//
// It answers in three places, all from the same watcher:
//
//   - at start: a broker that admits the anonymous probe is a refusal to start (newBoundary),
//     held for long enough that the admission is scraped (openBrokerRefusal);
//   - readiness: while the boundary is not held — the broker admitted a later probe, the probe
//     could not tell, or no probe has completed for three intervals — /readyz is 503. It is a
//     readiness CONDITION, so /startupz and /healthz do not read it and a held pod is never
//     restarted into the same broker;
//   - the work itself: Held is the plane's BoundaryHeld, so every mutation that could lead an
//     intent to act is refused BOUNDARY_NOT_HELD. Readiness only pulls the pod from its Service
//     endpoints; it does not stop a request that reaches the pod directly.
//
// A later probe that is refused (or denied at the network) releases all three.
type boundary struct {
	watcher *brokerprobe.Watcher

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// newBoundary builds the watcher over classifier, counting on the area's
// devicechain_automation_broker_probe_total, probes once, and refuses to start when that probe
// found the broker open. Any other first answer starts the pod; one that does not hold the
// boundary starts it unready, and the next probe asks again.
func newBoundary(ctx context.Context, ms *core.Microservice, classifier brokerprobe.Classifier) (*boundary, error) {
	counter := ms.NewCounterVec(brokerprobe.MetricName, brokerprobe.MetricHelp, []string{brokerprobe.MetricLabel})
	w, err := brokerprobe.NewWatcher(classifier, counter)
	if err != nil {
		return nil, err
	}
	if r, ok := w.ProbeNow(ctx); ok && r == brokerprobe.Open {
		return nil, errBrokerOpenAtStart
	}
	b := &boundary{watcher: w}
	ms.AddReadinessCondition(boundaryCondition, b.condition)
	if !b.Held() {
		log.Warn().Msg("The broker boundary is not held at start: the area starts unready and refuses intent changes until a probe shows the broker refuses an anonymous client.")
	}
	return b, nil
}

// Held reports whether the broker is known, now, to refuse an anonymous client. A nil boundary is
// not held.
func (b *boundary) Held() bool {
	return b != nil && b.watcher.BoundaryHeld()
}

// condition is the readiness condition.
func (b *boundary) condition() error {
	if !b.Held() {
		return errBoundaryNotHeld
	}
	return nil
}

// errNoBoundary refuses to start a pod whose initialization built no boundary.
var errNoBoundary = errors.New("automation: the broker boundary was not built; the area does not serve without it")

// start runs the watcher until stop. Starting twice is a no-op. A nil boundary is an error, never
// a pod that serves unwatched.
func (b *boundary) start() error {
	if b == nil {
		return errNoBoundary
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.cancel, b.done = cancel, done
	go func() {
		defer close(done)
		b.watcher.Run(ctx)
	}()
	return nil
}

// stop ends the watcher and waits for it. Once it returns the boundary reads as not held, which
// is the fail-closed answer for a pod that has stopped checking. Stopping a boundary never started
// (or nil) is a no-op.
func (b *boundary) stop() {
	if b == nil {
		return
	}
	b.mu.Lock()
	cancel, done := b.cancel, b.done
	b.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// openBrokerRefusalHold is how long a pod that found the broker open at start serves its
// operations port before it exits.
//
// 🔴 THE REFUSAL IS HELD SO THE ADMISSION IS SCRAPED, AND THAT IS WHAT MAKES ITS ALERT REAL. The
// pod exits without ever serving its plane, but an exit at once would also take the operations
// port with it, before Prometheus had read devicechain_automation_broker_probe_total{result="open"}
// even once, and AutomationBrokerAcceptedAnonymousClient could never fire for the one case it
// exists for. It is bounded on both sides:
//   - ABOVE ONE SCRAPE INTERVAL, Prometheus's own default of a minute, with room for the first
//     scrape of a pod that has just been discovered;
//   - BELOW THE STARTUP PROBE'S BUDGET (values.yaml startupProbe: 5 s × 30), so the refusal ends
//     the container with its own error rather than the kubelet ending it first.
//
// Pinned by TestTheOpenBrokerRefusalOutlastsAScrapeAndNotTheStartupProbe.
const openBrokerRefusalHold = 90 * time.Second

// refusal is how a pod that found the broker open at start refuses: it serves the operations
// port (metrics, not ready, not started) for hold, or until ctx ends, then returns
// errBrokerOpenAtStart. port is where it serves; serving, when set, is told the bound address
// (a test's seam).
type refusal struct {
	port    int32
	hold    time.Duration
	serving func(addr string)
}

// openBrokerRefusal is the pod's refusal: the operations port, for openBrokerRefusalHold.
var openBrokerRefusal = refusal{port: core.OpsPort, hold: openBrokerRefusalHold}

// brokerOpenAtStart is set by initialization when the broker admitted an anonymous client: the
// start step then serves the refusal (refusal.serve) instead of starting anything. It is a flag
// and not a returned error because the operations server must be built on the START path (an
// http.Server cannot be restarted), while the routes it serves are registered once, on the
// initialize path (refusal.prepare).
var brokerOpenAtStart bool

// prepare registers the operations routes the refusal serves, once. The probes read a nil
// readiness gate, so /readyz and /startupz answer 503 throughout and the pod never joins its
// Service's endpoints; /metrics answers, which is the point; /healthz answers 200 (it is not read
// before the startup probe passes, which it never does).
func (r refusal) prepare(ms *core.Microservice) {
	ms.RegisterProbes(nil)
}

// refuse is prepare and serve in one step, for a caller that owns neither phase.
func (r refusal) refuse(ctx context.Context, ms *core.Microservice) error {
	r.prepare(ms)
	return r.serve(ctx, ms)
}

// serve serves ms's operations endpoints for the hold and then refuses to start. Nothing else is
// built or served: no plane, no store, no reconciler.
//
// The refusal is never weakened by the serving: a port that cannot be bound still refuses, with
// both reasons.
func (r refusal) serve(ctx context.Context, ms *core.Microservice) error {
	srv := core.NewHttpServerForHandler(r.port, ms.OpsMux())
	if err := srv.Start(); err != nil {
		return errors.Join(errBrokerOpenAtStart, fmt.Errorf("the operations port could not serve the refusal: %w", err))
	}
	if r.serving != nil {
		r.serving(srv.Addr())
	}
	log.Error().Err(errBrokerOpenAtStart).Dur("hold", r.hold).
		Msg("The broker admitted an anonymous client at start. Serving metrics, not ready, for the hold so the admission is scraped, then exiting.")
	t := time.NewTimer(r.hold)
	select {
	case <-t.C:
	case <-ctx.Done():
		t.Stop()
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		log.Warn().Err(err).Msg("The operations port did not shut down cleanly while refusing to start.")
	}
	return errBrokerOpenAtStart
}
