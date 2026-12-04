// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIngestUsageRecorderDrainsIntoBoundedReports(t *testing.T) {
	r := NewIngestUsageRecorder()
	reports := r.Reports("es/a")
	require.Len(t, reports, 1, "an idle reporter still sends a heartbeat")
	require.Empty(t, reports[0].Tenants)

	r.Add("acme", 3)
	r.Add("acme", 4)
	r.Add("", 5)
	r.Add("zero", 0)
	for i := 0; i < maxIngestUsageTenantsPerReport+1; i++ {
		r.Add(fmt.Sprintf("t%04d", i), 1)
	}
	reports = r.Reports("es/a")
	require.Len(t, reports, 2)
	total := map[string]int64{}
	for _, report := range reports {
		require.LessOrEqual(t, len(report.Tenants), maxIngestUsageTenantsPerReport)
		data, err := json.Marshal(report)
		require.NoError(t, err)
		decoded, ok := DecodeIngestUsageReport(data)
		require.True(t, ok, "every report the recorder makes must be one the tracker accepts")
		for tenant, n := range decoded.Tenants {
			total[tenant] += n
		}
	}
	require.EqualValues(t, 7, total["acme"])
	require.NotContains(t, total, "zero")
	require.Len(t, total, maxIngestUsageTenantsPerReport+2)
	require.Empty(t, r.Reports("es/a")[0].Tenants, "a drained interval is not reported twice")
}

func TestDecodeIngestUsageReportRefusesMalformedReports(t *testing.T) {
	for _, raw := range []string{
		`not json`,
		`{"tenants":{"acme":1}}`,
		`{"reporter":"x","tenants":{"":1}}`,
		`{"reporter":"x","tenants":{"acme":0}}`,
		`{"reporter":"x","tenants":{"acme":-4}}`,
		`{"reporter":"` + strings.Repeat("r", maxIngestUsageReporterBytes+1) + `"}`,
		`{"reporter":"x","tenants":{"` + strings.Repeat("t", maxIngestUsageTenantBytes+1) + `":1}}`,
	} {
		_, ok := DecodeIngestUsageReport([]byte(raw))
		require.False(t, ok, raw)
	}
	report, ok := DecodeIngestUsageReport([]byte(`{"reporter":"x","tenants":{"acme":2}}`))
	require.True(t, ok)
	require.EqualValues(t, 2, report.Tenants["acme"])
}

func TestIngestUsageTrackerKnowsOnlyWhatItHeard(t *testing.T) {
	window := 5 * time.Second
	tracker := NewIngestUsageTracker(window)
	t0 := time.Unix(1_000, 0)
	_, known := tracker.Rate("acme", t0)
	require.False(t, known, "no reporter heard: usage is unknown, not zero")

	tracker.Observe(IngestUsageReport{Reporter: "es/a"}, t0)
	rate, known := tracker.Rate("acme", t0)
	require.True(t, known)
	require.Zero(t, rate)

	tracker.Observe(IngestUsageReport{Reporter: "es/a", Tenants: map[string]int64{"acme": 100}}, t0.Add(time.Second))
	tracker.Observe(IngestUsageReport{Reporter: "lwm2m/b", Tenants: map[string]int64{"acme": 50}}, t0.Add(2*time.Second))
	rate, known = tracker.Rate("acme", t0.Add(2*time.Second))
	require.True(t, known)
	require.InDelta(t, 150/window.Seconds(), rate, 1e-9, "every reporter's admissions add up")
	rate, _ = tracker.Rate("other", t0.Add(2*time.Second))
	require.Zero(t, rate)

	rate, known = tracker.Rate("acme", t0.Add(6*time.Second+time.Millisecond))
	require.True(t, known, "lwm2m/b was heard within the window")
	require.InDelta(t, 50/window.Seconds(), rate, 1e-9, "samples older than the window no longer count")

	_, known = tracker.Rate("acme", t0.Add(8*time.Second))
	require.False(t, known, "every reporter has gone quiet: usage is unknown again")
}

// Between two sweeps (at most one a second), a sample that has just aged out of the window must
// stop counting at once: the sweep's schedule is not the window.
func TestIngestUsageTrackerAgesSamplesBetweenSweeps(t *testing.T) {
	window := 5 * time.Second
	tracker := NewIngestUsageTracker(window)
	t0 := time.Unix(2_000, 0)
	tracker.Observe(IngestUsageReport{Reporter: "es/a", Tenants: map[string]int64{"acme": 100}}, t0.Add(time.Second))
	tracker.Observe(IngestUsageReport{Reporter: "es/a"}, t0.Add(5900*time.Millisecond))
	rate, known := tracker.Rate("acme", t0.Add(6200*time.Millisecond))
	require.True(t, known)
	require.Zero(t, rate, "a sample older than the window counted because no sweep had run yet")
}
