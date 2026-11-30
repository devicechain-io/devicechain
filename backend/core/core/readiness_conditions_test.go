// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// A readiness condition holds /readyz at 503 while it fails, on an OPEN gate that is not draining
// and a live process, so the 503 is the condition's doing; it does not touch liveness; it releases
// as soon as the check passes; and the reason never reaches the body.
func TestAReadinessConditionHoldsReadyzWithoutLeakingItsReason(t *testing.T) {
	ms := &Microservice{FunctionalArea: "condition-area"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	gate := NewReadinessGate()
	gate.MarkReadyWithoutAuthSurface()
	ms.RegisterProbes(gate)

	var fail atomic.Bool
	fail.Store(true)
	ms.AddReadinessCondition("mint credential", func() error {
		if fail.Load() {
			return errors.New("/var/run/secret/automation/credential: peer not configured")
		}
		return nil
	})
	probe := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		ms.OpsMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}

	code, body := probe("/readyz")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz with a failing condition = %d, want 503", code)
	}
	if strings.Contains(body, "credential") || strings.Contains(body, "/var/run") {
		t.Fatalf("/readyz leaks the condition's reason: %q", body)
	}
	if code, _ := probe("/healthz"); code != http.StatusOK {
		t.Fatalf("/healthz with a failing readiness condition = %d, want 200: a readiness condition is not a liveness failure", code)
	}

	fail.Store(false)
	if code, _ := probe("/readyz"); code != http.StatusOK {
		t.Fatalf("/readyz once the condition passes = %d, want 200", code)
	}
}

// With no condition registered /readyz is exactly what it was.
func TestNoReadinessConditionIsMet(t *testing.T) {
	if !(&Microservice{}).readinessConditionsMet() {
		t.Fatal("a Microservice with no readiness condition reads unready")
	}
}

// A nil check would read as met forever; it is refused at registration.
func TestANilReadinessConditionPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("AddReadinessCondition accepted a nil check")
		}
	}()
	(&Microservice{}).AddReadinessCondition("nothing", nil)
}
