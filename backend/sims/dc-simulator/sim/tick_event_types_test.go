// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// TickEmitsNonMeasurementEvents is a declaration, and a declaration nobody checks drifts:
// a scenario that starts posting Locations without setting it would be offered to the
// load tools and fail every run as dropping events. So every scenario whose tick emits
// here is ticked against a capturing ingress, over its own expanded devices, and the
// event types that reached the wire must agree with what its manifest declares.
func TestTickEventTypesMatchTheDeclaration(t *testing.T) {
	eligible, checked, mixed := 0, 0, 0
	for _, id := range ManifestIds() {
		m, _ := ScenarioManifest(id)
		if m.DevicesPublishTheirOwnTelemetry {
			continue // Tick emits nothing by design; nothing to compare.
		}
		eligible++
		t.Run(id, func(t *testing.T) {
			types := tickEventTypes(t, id)
			if len(types) == 0 {
				t.Fatalf("one tick posted no events at all, so this check compares nothing")
			}
			nonMeasurement := false
			for typ := range types {
				if typ != measurementEventType {
					nonMeasurement = true
				}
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
	// Negative control: with no mixed scenario among them the declaration would be checked
	// only in its false direction.
	// Every emitting scenario must have been compared — none dropped out quietly.
	if checked == 0 || mixed == 0 || checked != eligible {
		t.Fatalf("checked %d of %d emitting scenarios, %d declaring non-Measurement events: the check is vacuous or incomplete",
			checked, eligible, mixed)
	}
}

// tickEventTypes runs one whole tick against a fake platform and returns the event types
// that reached the ingress. The fake is one server playing every endpoint a tick may call:
// the ingress records each event's type, the user API signs the session in, and every
// other GraphQL call is answered with empty data. A scenario whose tick also drives the
// platform (harborpulse's beats, its day's jobs) therefore runs to the end, failing those
// calls as errors the tick logs, rather than stopping before it emits — so every
// scenario's declaration is checked against a complete tick. A panic fails the test.
func tickEventTypes(t *testing.T, id string) map[string]int {
	t.Helper()
	driver, err := NewSim(id, 7, Load{})
	if err != nil {
		t.Fatal(err)
	}
	if race, ok := driver.(*droneRace); ok {
		if err := race.prepare(raceEpoch); err != nil {
			t.Fatal(err)
		}
		race.recording = json.NewEncoder(io.Discard)
	}
	var mu sync.Mutex
	types := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/events") {
			var env struct {
				EventType string `json:"eventType"`
			}
			if err := json.Unmarshal(raw, &env); err == nil && env.EventType != "" {
				mu.Lock()
				types[env.EventType]++
				mu.Unlock()
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(raw, &req)
		data := map[string]any{}
		switch {
		case strings.Contains(req.Query, "login("):
			data["login"] = map[string]any{"identityToken": "identity"}
		case strings.Contains(req.Query, "selectTenant("), strings.Contains(req.Query, "refresh("):
			field := "selectTenant"
			if strings.Contains(req.Query, "refresh(") {
				field = "refresh"
			}
			data[field] = map[string]any{"accessToken": "access", "refreshToken": "refresh", "expiresAt": "2099-01-01T00:00:00Z"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	rt := &Runtime{
		Tenant: "acme", InstanceId: "sim", HTTPClient: srv.Client(),
		Devices: driver.Manifest().Expand(7),
		Endpoints: Endpoints{
			UserGraphQL: srv.URL, DeviceMgmtGraphQL: srv.URL, DashboardMgmtGraphQL: srv.URL, Ingress: srv.URL,
			EventMgmtWS: srv.URL, EventProcessingWS: srv.URL, EventProcessingGraphQL: srv.URL,
			CommandMgmtGraphQL: srv.URL, DeviceStateGraphQL: srv.URL, OutboundConnectorsGraphQL: srv.URL,
			NotificationMgmtGraphQL: srv.URL, Integrations: srv.URL + "/ingest", UpdateMgmtGraphQL: srv.URL,
		},
		Session: userclient.NewTenantSession(srv.Client(), srv.URL, "sim@example.invalid", "pw", "acme"),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = driver.Tick(ctx, rt)
	mu.Lock()
	defer mu.Unlock()
	return types
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
