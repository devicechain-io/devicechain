// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// dropSeries gathers the registry and returns the value of every
// devicechain_sparkplugingest_ingest_drops_total series, by reason.
func dropSeries(t *testing.T, registry *prometheus.Registry) map[string]float64 {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, f := range families {
		if f.GetName() != "devicechain_sparkplugingest_ingest_drops_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			require.Len(t, m.GetLabel(), 1)
			require.Equal(t, "reason", m.GetLabel()[0].GetName())
			out[m.GetLabel()[0].GetValue()] = m.GetCounter().GetValue()
		}
	}
	return out
}

// The service's own buildMetrics wires the by-reason drop counter, registers it under its own
// name, and exports all six reasons at zero BEFORE any drop: the host tolerates a nil counter
// and the other tests build their own, so without this a missing initializer passes everything
// while the shipped alert loses its input. The registry is gathered BEFORE any child is touched,
// so a series that exists only because the test asked for it cannot satisfy the check.
func TestBuildMetricsExportsEveryDropReasonAtZero(t *testing.T) {
	registry := newTestMicroservice(t)

	metrics := buildMetrics()

	require.Equal(t, map[string]float64{
		"backpressure":    0,
		"no_publisher":    0,
		"queue_full":      0,
		"retry_exhausted": 0,
		"shutdown":        0,
		"unplaced":        0,
	}, dropSeries(t, registry), "every drop reason must be exported at zero from start")

	require.NotNil(t, metrics.IngestDrops, "buildMetrics must wire IngestDrops")
	metrics.IngestDrops.WithLabelValues("backpressure").Add(2)
	metrics.IngestDrops.WithLabelValues("unplaced").Inc()

	got := dropSeries(t, registry)
	require.Equal(t, float64(2), got["backpressure"])
	require.Equal(t, float64(1), got["unplaced"])
	require.Equal(t, float64(0), got["retry_exhausted"])
}
