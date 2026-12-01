// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"sync"
	"testing"
)

// TickEmitsNonMeasurementEvents is a declaration, and a declaration nobody checks drifts:
// a scenario that starts posting Locations without setting it would be offered to the
// load tools and fail every run as dropping events. So every scenario whose tick emits
// here is ticked against a capturing ingress, over its own expanded devices, and the
// event types that reached the wire must agree with what its manifest declares.
func TestTickEventTypesMatchTheDeclaration(t *testing.T) {
	checked, mixed := 0, 0
	for _, id := range ManifestIds() {
		m, _ := ScenarioManifest(id)
		if m.DevicesPublishTheirOwnTelemetry {
			continue // Tick emits nothing by design; nothing to compare.
		}
		t.Run(id, func(t *testing.T) {
			types, partial := tickEventTypes(t, id)
			if partial && len(types) == 0 {
				// harborpulse's beats call the platform before anything is emitted, so a bare
				// ingress sees nothing; its declaration is read from its source (a Location
				// pass in Tick) rather than from a run.
				t.Skip("the tick needs a platform session before it emits; not checkable against a bare ingress")
			}
			if len(types) == 0 {
				t.Fatalf("one tick posted no events at all, so this check compares nothing")
			}
			nonMeasurement := false
			for typ := range types {
				if typ != measurementEventType {
					nonMeasurement = true
				}
			}
			// A tick that needs more than an ingress (harborpulse's beats call the platform's
			// GraphQL) stops part-way here, so only what it DID post can be held against the
			// declaration: a non-Measurement seen must be declared; a declaration not seen
			// is not evidence of anything.
			if partial {
				if nonMeasurement && !m.TickEmitsNonMeasurementEvents {
					t.Errorf("one (partial) tick posted event types %v, but the manifest declares "+
						"TickEmitsNonMeasurementEvents=false", sortedKeys(types))
				}
				if !nonMeasurement {
					t.Logf("the tick stopped before posting anything but Measurements; only the false direction is checked")
				}
				return
			}
			if nonMeasurement != m.TickEmitsNonMeasurementEvents {
				t.Errorf("one tick posted event types %v, but the manifest declares "+
					"TickEmitsNonMeasurementEvents=%v", sortedKeys(types), m.TickEmitsNonMeasurementEvents)
			}
			checked++
			if m.TickEmitsNonMeasurementEvents {
				mixed++
			}
		})
	}
	// Negative control: counting only fully-run ticks, with no mixed scenario among them the
	// declaration would be checked only in its false direction.
	if checked == 0 || mixed == 0 {
		t.Fatalf("checked %d scenarios, %d declaring non-Measurement events: the check is vacuous", checked, mixed)
	}
}

// tickEventTypes runs one tick and returns the event types it posted, and whether the tick
// stopped part-way (a panic for want of a platform session the bare ingress cannot give).
func tickEventTypes(t *testing.T, id string) (types map[string]int, partial bool) {
	t.Helper()
	driver, err := NewSim(id, 7, Load{})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	types = map[string]int{}
	rt := fakeIngress(t, 0, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var env struct {
			EventType string `json:"eventType"`
		}
		if err := json.Unmarshal(raw, &env); err == nil && env.EventType != "" {
			mu.Lock()
			types[env.EventType]++
			mu.Unlock()
		}
		w.WriteHeader(http.StatusAccepted)
	})
	rt.Devices = driver.Manifest().Expand(7)
	func() {
		defer func() {
			if r := recover(); r != nil {
				partial = true
				t.Logf("the tick stopped part-way: %v", r)
			}
		}()
		_ = driver.Tick(context.Background(), rt)
	}()
	mu.Lock()
	defer mu.Unlock()
	return types, partial
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
