// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"github.com/devicechain-io/dc-device-state/internal/coalesce"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

type coalescingMetrics struct {
	reasons *prometheus.CounterVec
	devices prometheus.Gauge
	bytes   prometheus.Gauge
	events  prometheus.Observer
}

func newCoalescingMetrics(ms *core.Microservice) coalescingMetrics {
	reasons := ms.NewCounterVec("state_coalesce_flushes_total", "Projection windows flushed by reason.", []string{"reason"})
	for _, reason := range []string{flushWindow, flushDevices, flushBytes, flushMembers, flushDrain, flushCanceled} {
		reasons.WithLabelValues(reason)
	}
	return coalescingMetrics{
		reasons: reasons,
		devices: ms.NewGauge("state_coalesce_buffer_devices", "Tenant-scoped devices buffered in projection windows."),
		bytes:   ms.NewGauge("state_coalesce_buffer_bytes", "Delivery and expanded payload bytes charged to projection windows."),
		events: ms.NewHistogramVec("state_coalesce_events_per_write",
			"Admitted event members per device fold in a committed coalescing-path transaction.",
			nil, []float64{1, 2, 4, 8, 16, 32, 64, 128, 256}).WithLabelValues(),
	}
}

// RecordParentWrites is wired to the model's commit report for both writer paths.
func (m *StateMetrics) RecordParentWrites(rows int64) {
	m.parentWrites.Add(float64(rows))
}

func (m *StateMetrics) bufferWindow(devices, bytes int) {
	if m != nil && m.coalescing.devices != nil {
		m.coalescing.devices.Add(float64(devices))
		m.coalescing.bytes.Add(float64(bytes))
	}
}

func (m *StateMetrics) flushWindow(reason string, devices, bytes int) {
	if m != nil && m.coalescing.reasons != nil {
		m.coalescing.reasons.WithLabelValues(reason).Inc()
		m.bufferWindow(-devices, -bytes)
	}
}

func (m *StateMetrics) folded(batch []pendingMerge) {
	if m == nil || m.coalescing.events == nil {
		return
	}
	counts := make(map[coalesce.Key]int)
	for _, p := range batch {
		counts[deviceKey(p)]++
	}
	for _, count := range counts {
		m.coalescing.events.Observe(float64(count))
	}
}
