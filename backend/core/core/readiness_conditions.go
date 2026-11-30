// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rs/zerolog/log"
)

// readinessCondition is one extra condition /readyz requires. failing remembers the last answer so
// a condition that stays unmet is logged once, when it turns unmet, and not on every probe.
type readinessCondition struct {
	name    string
	check   func() error
	failing atomic.Bool
}

// readyConditionsMu serializes writers of Microservice.readyConditions; readers never take it.
var readyConditionsMu sync.Mutex

// AddReadinessCondition makes /readyz answer 503 while check returns an error, on top of the
// readiness gate, the drain and the liveness latch. It is for a precondition the service can only
// detect at run time and that a restart would not fix, so it must not be a liveness failure: a
// mounted file the kubelet has not projected yet is the case it was added for.
//
// 🔴 THE REASON GOES TO THE LOG, NEVER TO THE PROBE BODY. The body stays the generic "not ready"
// every other cause gives, because the probe routes are reachable by callers who have no business
// reading why a pod is unready. The log line names the condition and the error, once each time
// the condition turns unmet, so a check's error must never carry anything secret (a path is
// fine; the content of the file at that path is not).
//
// A nil check panics: a condition that could never be evaluated would otherwise read as met.
// Call it before the server starts; it is safe to call concurrently with the probe regardless.
func (ms *Microservice) AddReadinessCondition(name string, check func() error) {
	if check == nil || strings.TrimSpace(name) == "" {
		panic("core: AddReadinessCondition needs a name and a check")
	}
	readyConditionsMu.Lock()
	defer readyConditionsMu.Unlock()
	var next []*readinessCondition
	if cur := ms.readyConditions.Load(); cur != nil {
		next = append(next, *cur...)
	}
	next = append(next, &readinessCondition{name: name, check: check})
	ms.readyConditions.Store(&next)
}

// readinessConditionsMet evaluates every condition (all of them, so each logs its own
// transition) and reports whether all are met.
func (ms *Microservice) readinessConditionsMet() bool {
	cur := ms.readyConditions.Load()
	if cur == nil {
		return true
	}
	met := true
	for _, c := range *cur {
		err := c.check()
		if err == nil {
			if c.failing.Swap(false) {
				log.Info().Str("area", ms.FunctionalArea).Str("condition", c.name).Msg("Readiness condition met again.")
			}
			continue
		}
		met = false
		if !c.failing.Swap(true) {
			log.Warn().Str("area", ms.FunctionalArea).Str("condition", c.name).Err(err).
				Msg("Readiness condition not met: /readyz answers 503 until it is.")
		}
	}
	return met
}
