// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package loadtest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProjectionSummaryQueriesTheDriveWindowAndCounters(t *testing.T) {
	start := time.Unix(1000, 0)
	end := start.Add(5 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const want = `sum(increase(devicechain_devicestate_state_parent_writes_total{namespace="perf"}[300000ms])) / (sum(increase(devicechain_devicestate_state_admitted_events_total{namespace="perf"}[300000ms])) > 0)`
		if r.URL.Path != "/prom/api/v1/query" || r.URL.Query().Get("query") != want || r.URL.Query().Get("time") != "1300" {
			t.Errorf("unexpected projection query: %s", r.URL)
		}
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"value":[1300,"0.25"]}]}}`)
	}))
	defer server.Close()

	projection := ProjectionMetrics{Prometheus: server.URL + "/prom", Namespace: "perf"}
	got, err := projection.parentWritesPerEvent(context.Background(), start, end)
	if err != nil || got != 0.25 {
		t.Fatalf("summary = %v, %v, want 0.25", got, err)
	}
	report := MQTTReport{CommittedParentWritesPerEvent: &got}
	data, err := report.JSON()
	if err != nil || !strings.Contains(string(data), `"committedParentWritesPerEvent": 0.25`) {
		t.Fatalf("ratio absent from the JSON summary: %s (%v)", data, err)
	}
}

func TestProjectionSummaryRejectsMissingAndNonfiniteEvidence(t *testing.T) {
	for _, result := range []string{`[]`, `[{"value":[1300,"NaN"]}]`, `[{"value":[1300,"+Inf"]}]`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
		}))
		projection := ProjectionMetrics{Prometheus: server.URL, Namespace: "perf"}
		start := time.Unix(1000, 0)
		_, err := projection.parentWritesPerEvent(context.Background(), start, start.Add(5*time.Minute))
		server.Close()
		if err == nil {
			t.Errorf("accepted invalid projection result %s", result)
		}
	}
}
