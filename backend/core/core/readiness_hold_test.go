// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// heldProbes builds a Microservice whose gate is OPEN, not draining and live, so every
// change in /readyz below is a hold's doing.
func heldProbes(t *testing.T, area string) (*Microservice, *ReadinessGate, func(path string) (int, string)) {
	t.Helper()
	ms := &Microservice{FunctionalArea: area}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	gate := NewReadinessGate()
	gate.MarkReadyWithoutAuthSurface()
	ms.RegisterProbes(gate)
	status := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		ms.OpsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}
	return ms, gate, status
}

func TestAReadinessHoldServesTheChartsProbeContract(t *testing.T) {
	ms, _, status := heldProbes(t, "hold-area")
	for _, p := range probeContract {
		if got, _ := status(p.path); got != p.whenReady {
			t.Fatalf("%s before any hold = %d, want %d", p.path, got, p.whenReady)
		}
	}

	ms.HoldReadiness("broker-boundary-open")
	for _, p := range probeContract {
		got, body := status(p.path)
		if got != p.whenHeld {
			t.Errorf("%s while held = %d, want %d", p.path, got, p.whenHeld)
		}
		// The hold's name goes to the log, not to a body any caller can read.
		if strings.Contains(body, "broker") {
			t.Errorf("%s leaks the hold's name in its body: %q", p.path, body)
		}
	}

	ms.ReleaseReadiness("broker-boundary-open")
	for _, p := range probeContract {
		if got, _ := status(p.path); got != p.whenReady {
			t.Errorf("%s once released = %d, want %d", p.path, got, p.whenReady)
		}
	}
}

func TestTwoHoldsNeedTwoReleasesAndOneNameIsOneHold(t *testing.T) {
	ms, _, status := heldProbes(t, "hold-two")
	readyz := func() int { code, _ := status("/readyz"); return code }

	ms.HoldReadiness("a")
	ms.HoldReadiness("b")
	ms.ReleaseReadiness("a")
	if got := readyz(); got != http.StatusServiceUnavailable {
		t.Errorf("/readyz with hold b still set = %d, want 503", got)
	}
	ms.ReleaseReadiness("b")
	if got := readyz(); got != http.StatusOK {
		t.Errorf("/readyz with both released = %d, want 200", got)
	}

	// Holding one name twice is one hold: one release clears it.
	ms.HoldReadiness("a")
	ms.HoldReadiness("a")
	ms.ReleaseReadiness("a")
	if got := readyz(); got != http.StatusOK {
		t.Errorf("/readyz after holding a twice and releasing it once = %d, want 200", got)
	}

	// Releasing a name that is not held changes nothing, and does not cancel another.
	ms.HoldReadiness("b")
	ms.ReleaseReadiness("never-held")
	if got := readyz(); got != http.StatusServiceUnavailable {
		t.Errorf("/readyz after releasing an unheld name = %d, want 503", got)
	}
}

// A hold must not touch the gate: WaitReady still returns, so consumers keep running,
// and the gate still reads ready once the hold is released.
func TestAReadinessHoldLeavesTheGateAlone(t *testing.T) {
	ms, gate, _ := heldProbes(t, "hold-gate")
	ms.HoldReadiness("x")
	if !gate.Ready() {
		t.Error("a hold closed the readiness gate")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := gate.WaitReady(ctx); err != nil {
		t.Errorf("WaitReady under a hold = %v; consumers parked on the gate must keep running", err)
	}
	if err := ms.Live(); err != nil {
		t.Errorf("a hold marked the process not live: %v", err)
	}
}

// Holds are taken and released from several goroutines (a watcher, the probe handler).
// Run under -race.
func TestReadinessHoldsAreConcurrencySafe(t *testing.T) {
	ms, _, status := heldProbes(t, "hold-race")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			name := fmt.Sprintf("h%d", i)
			for range 100 {
				ms.HoldReadiness(name)
				_, _ = status("/readyz")
				ms.ReleaseReadiness(name)
			}
		}()
	}
	wg.Wait()
	if got, _ := status("/readyz"); got != http.StatusOK {
		t.Errorf("/readyz after every hold was released = %d, want 200", got)
	}
}
