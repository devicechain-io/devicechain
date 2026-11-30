// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"sync"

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
//   - at start: a broker that admits the anonymous probe is a refusal to start (newBoundary);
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
