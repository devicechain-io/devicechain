// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// The lamp may start polling only once its pre-hold command has made its one status move.
func TestHarborpulseHoldAwaitsHeldCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []string // one per read, the last one repeating
		limit    time.Duration
		fails    string
	}{
		{"already held", []string{"HELD"}, time.Minute, ""},
		{"queued until the sweep", []string{"QUEUED", "QUEUED", "HELD"}, time.Minute, ""},
		{"pulled before the wait ended", []string{"QUEUED", "SENT"}, time.Minute, "is SENT before its lamp polled"},
		{"no command", []string{""}, time.Minute, "has 0 commands"},
		{"never held", []string{"QUEUED"}, 200 * time.Millisecond, "still QUEUED after 200ms, want HELD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32 // the request the deadline cuts off can still be in the handler
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Query     string
					Variables map[string]any
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				data := map[string]any{}
				if strings.Contains(req.Query, "commands(") {
					status := tc.statuses[min(int(reads.Add(1)), len(tc.statuses))-1]
					results := []any{}
					if status != "" {
						results = append(results, map[string]any{"status": status})
					}
					data["commands"] = map[string]any{"results": results}
				} else {
					data, _ = (&fakeProfileServer{}).dispatch(req.Query, req.Variables)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer srv.Close()
			rt := &Runtime{Endpoints: Endpoints{CommandMgmtGraphQL: srv.URL}, Tenant: "acme",
				Session: userclient.NewTenantSession(srv.Client(), srv.URL, "sim@example.invalid", "pw", "acme")}
			err := awaitHoldBatchHeld(context.Background(), rt, tc.limit, 5*time.Millisecond)
			if tc.fails == "" && err != nil || tc.fails != "" && (err == nil || !strings.Contains(err.Error(), tc.fails)) {
				t.Fatalf("got %v, want failure %q", err, tc.fails)
			}
			if got := int(reads.Load()); got < len(tc.statuses) {
				t.Fatalf("stopped after %d reads, want at least %d", got, len(tc.statuses))
			}
		})
	}
}
