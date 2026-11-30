// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"regexp"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

// The exported metric NAMES must match the regexes the shipped alerts select on.
//
// This is the seam nothing else crosses. The gauges are built by ms.NewGaugeVec,
// which composes namespace + the functional area with its dashes stripped; the
// alerts in deploy/helm/devicechain/templates/prometheusrule-replication.yaml
// select by __name__ regex. Every other test in this package reads values
// straight off the GaugeVec handle, so it never observes the rendered name at
// all — meaning a change to how that name is built (or an area whose name
// composes badly) would leave every Go test green while all four alerts silently
// selected nothing, which is the same class of silence A0 exists to end.
//
// The regexes are restated here rather than parsed out of the chart: this module
// cannot see deploy/. That is a real limitation — it pins the NAME against a copy
// of the selector, so an edit to the chart's regex alone would not fail here. It
// still catches the direction that actually happens, which is the metric name
// moving underneath a stable alert.
func TestExportedMetricNamesMatchTheAlertSelectors(t *testing.T) {
	// Names as they appear in prometheusrule-replication.yaml.
	selectors := map[string]*regexp.Regexp{
		"jetstream_replicas_desired": regexp.MustCompile(`^devicechain_.+_jetstream_replicas_desired$`),
		"jetstream_replicas_actual":  regexp.MustCompile(`^devicechain_.+_jetstream_replicas_actual$`),
		"jetstream_peers_current":    regexp.MustCompile(`^devicechain_.+_jetstream_peers_current$`),
		"jetstream_peers_online":     regexp.MustCompile(`^devicechain_.+_jetstream_peers_online$`),
		"jetstream_broker_clustered": regexp.MustCompile(`^devicechain_.+_jetstream_broker_clustered$`),
		// ...and as it appears in prometheusrule-jetstream-delivery.yaml (JetStreamDurableFallingBehind).
		"jetstream_consumer_pending_messages": regexp.MustCompile(`^devicechain_[a-z0-9]+_jetstream_consumer_pending_messages$`),
		// ...and JetStreamDurableUnreadNearFull / JetStreamStreamNearFull.
		"jetstream_consumer_unread_ratio": regexp.MustCompile(`^devicechain_[a-z0-9]+_jetstream_consumer_unread_ratio$`),
		"jetstream_stream_sink":           regexp.MustCompile(`^devicechain_[a-z0-9]+_jetstream_stream_sink$`),
		// ...and JetStreamCaptureLeaderChanged.
		"jetstream_stream_leader_changes_total": regexp.MustCompile(`^devicechain_[a-z0-9]+_jetstream_stream_leader_changes_total$`),
	}

	// Every area name the platform ships, including the ones whose names compose
	// awkwardly: dashes are stripped, so a one-word area still has to satisfy `.+`.
	for _, area := range []string{
		"device-management", "user-management", "event-processing", "event-sources",
		"event-management", "device-state", "command-delivery", "dashboard-management",
		"notification-management", "outbound-connectors", "ai-inference", "automation", "mcp",
		"lwm2m-ingest", "sparkplug-ingest", "update-management",
	} {
		// A registry per area. A Microservice registers its metrics in a registry it
		// owns, and a struct literal owns none — without this the gauges below are
		// built unregistered and there is nothing to gather.
		ms := &core.Microservice{InstanceId: "test", FunctionalArea: area}
		reg := prometheus.NewRegistry()
		ms.UseMetricsRegistry(reg)

		m := newStreamMetrics(ms)
		m.brokerClustered.Set(1)
		m.replicasDesired.WithLabelValues("s").Set(1)
		m.replicasActual.WithLabelValues("s").Set(1)
		m.peersCurrent.WithLabelValues("s").Set(1)
		m.peersOnline.WithLabelValues("s").Set(1)
		m.consumerPending.WithLabelValues("s", "d").Set(1)
		m.consumerUnreadRatio.WithLabelValues("s", "d").Set(1)
		m.streamSink.WithLabelValues("s").Set(1)
		m.streamLeaderChanges.WithLabelValues("s").Inc()

		families, err := reg.Gather()
		if err != nil {
			t.Fatalf("gathering metrics for %q: %v", area, err)
		}
		// The prefix filter is what makes a gathered family evidence about THIS area:
		// the claim under test is that the rendered name carries the area, so matching
		// on the suffix alone would accept a name built from the wrong one.
		want := "devicechain_" + strings.ReplaceAll(area, "-", "") + "_"
		seen := map[string]string{}
		for _, f := range families {
			if !strings.HasPrefix(f.GetName(), want) {
				continue
			}
			for suffix := range selectors {
				if strings.HasSuffix(f.GetName(), suffix) {
					seen[suffix] = f.GetName()
				}
			}
		}
		for suffix, re := range selectors {
			name, ok := seen[suffix]
			if !ok {
				t.Errorf("area %q exported no metric ending in %q", area, suffix)
				continue
			}
			if !re.MatchString(name) {
				t.Errorf("area %q exports %q, which the alert selector %q does NOT match: "+
					"every replication alert would select nothing for this area",
					area, name, re)
			}
		}
	}
}
