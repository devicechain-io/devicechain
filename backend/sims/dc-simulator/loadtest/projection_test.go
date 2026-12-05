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

const projectionRatioQuery = `sum(increase(devicechain_devicestate_state_parent_writes_total{namespace="perf"}[300000ms])) / (sum(increase(devicechain_devicestate_state_admitted_events_total{namespace="perf"}[300000ms])) > 0)`

const projectionCoverageQuery = `count(count_over_time(up{namespace="perf",service="device-state"}[300000ms])) - (count((count_over_time(up{namespace="perf",service="device-state"}[300000ms]) >= 2)` +
	` and on (job, instance, pod) (count_over_time(devicechain_devicestate_state_parent_writes_total{namespace="perf"}[300000ms]) >= 2)` +
	` and on (job, instance, pod) (count_over_time(devicechain_devicestate_state_admitted_events_total{namespace="perf"}[300000ms]) >= 2)) or vector(0))`

func TestProjectionSummaryQueriesTheDriveWindowAndCounters(t *testing.T) {
	start := time.Unix(1000, 0)
	end := start.Add(5 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prom/api/v1/query" || r.URL.Query().Get("time") != "1300" {
			t.Errorf("unexpected projection query: %s", r.URL)
		}
		switch query := r.URL.Query().Get("query"); query {
		case projectionCoverageQuery:
			writeProjectionVector(w, `[{"value":[1300,"0"]}]`)
		case projectionRatioQuery:
			writeProjectionVector(w, `[{"value":[1300,"0.25"]}]`)
		default:
			t.Errorf("unexpected PromQL: %s", query)
		}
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
			if r.URL.Query().Get("query") == projectionCoverageQuery {
				writeProjectionVector(w, `[{"value":[1300,"0"]}]`)
			} else {
				writeProjectionVector(w, result)
			}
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

func TestProjectionSummaryRejectsPartialReplicaCoverage(t *testing.T) {
	for _, tt := range []struct {
		name, coverage, want string
	}{
		{"one or more targets with fewer than two samples", `[{"value":[1300,"1"]}]`, "partial"},
		{"no observed targets", `[]`, "unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("query") == projectionCoverageQuery {
					writeProjectionVector(w, tt.coverage)
				} else {
					// increase() still returns a finite ratio from the replicas it can use.
					writeProjectionVector(w, `[{"value":[1300,"0.25"]}]`)
				}
			}))
			defer server.Close()
			projection := ProjectionMetrics{Prometheus: server.URL, Namespace: "perf"}
			start := time.Unix(1000, 0)
			if ratio, err := projection.parentWritesPerEvent(context.Background(), start, start.Add(5*time.Minute)); err == nil || ratio != 0 || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("projection = %v, %v, want an unavailable ratio and %q coverage error", ratio, err, tt.want)
			}
		})
	}
}

func writeProjectionVector(w http.ResponseWriter, result string) {
	fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":%s}}`, result)
}
