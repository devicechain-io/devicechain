// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"sync"

	"github.com/rs/zerolog/log"
)

// readinessHolds is the set of named, revocable holds on readiness. It is usable at
// its zero value, so a struct literal Microservice has no holds, like one built by
// NewMicroservice.
type readinessHolds struct {
	mu   sync.Mutex
	held map[string]struct{}
}

// HoldReadiness takes this pod out of its Service endpoints until ReleaseReadiness is
// called with the same name: /readyz answers 503 while any hold is set.
//
// It is for a condition that makes this process unfit to SERVE but that the process
// itself can see clear — the first caller is the automation area, which must not take
// traffic while the broker accepts an anonymous client (IL-S2b), and which takes the
// hold back once a later probe is refused again.
//
// 🔴 A HOLD IS NOT THE READINESS GATE AND NOT LIVENESS, and it touches neither:
//
//   - the ReadinessGate latch, WaitReady and the gate's validator are unchanged, so NATS
//     consumers parked on WaitReady keep running and a request already admitted still
//     authenticates — a hold pulls the pod from its endpoints, it does not pause it;
//   - /healthz is unchanged, so a held pod is never restarted. A restart would come back
//     into the same condition, which is the crash loop MarkNotLive warns about.
//
// Holds are keyed by name. Holding a name already held changes nothing (one release
// clears it); two different names are two holds and need two releases. Safe for
// concurrent use.
func (ms *Microservice) HoldReadiness(name string) {
	h := &ms.readinessHolds
	h.mu.Lock()
	if h.held == nil {
		h.held = make(map[string]struct{})
	}
	_, already := h.held[name]
	h.held[name] = struct{}{}
	h.mu.Unlock()
	if !already {
		// The reason goes to the log, never to the probe body (see RegisterProbes).
		log.Warn().Str("area", ms.FunctionalArea).Str("hold", name).Msg("Readiness is held: /readyz answers 503 until the hold is released.")
	}
}

// ReleaseReadiness clears the hold HoldReadiness set under name. Releasing a name that
// is not held changes nothing.
func (ms *Microservice) ReleaseReadiness(name string) {
	h := &ms.readinessHolds
	h.mu.Lock()
	_, was := h.held[name]
	delete(h.held, name)
	h.mu.Unlock()
	if was {
		log.Info().Str("area", ms.FunctionalArea).Str("hold", name).Msg("A readiness hold was released.")
	}
}

// readinessHeld reports whether any hold is set.
func (ms *Microservice) readinessHeld() bool {
	h := &ms.readinessHolds
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.held) > 0
}
