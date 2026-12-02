// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"slices"
	"strings"
	"sync"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

// Label values of the lease series. They are a closed vocabulary: a new value is a new
// series a dashboard and the metrics reference have to learn about.
const (
	// leaseHandoverClean: the partition's last state before this acquisition was an
	// explicit release, so the previous owner stopped before letting go.
	leaseHandoverClean = "clean"
	// leaseHandoverUnclean: no release was on record. The previous owner's entry
	// expired underneath it (a crash, a stall, a partition from the broker), or the
	// partition was never held, or its release is older than one lease TTL, or the key
	// moved between the release Acquire read and its write. It is the acquisition's own
	// verdict (Lease.HandoverClean), so this series and the handover wait never disagree.
	leaseHandoverUnclean = "unclean"

	// leaseLostExpired: the validity window closed with no renewal landing.
	leaseLostExpired = "expired"
	// leaseLostDisplaced: the holder watch saw the entry overwritten by another owner,
	// deleted or purged while this replica still held it.
	leaseLostDisplaced = "displaced"

	// leaseReleaseReleased: the release landed, leaving the marker a successor reads
	// as a clean handover.
	leaseReleaseReleased = "released"
	// leaseReleaseNotHeld: nothing of this owner's was left to delete.
	leaseReleaseNotHeld = "not_held"
	// leaseReleaseUnconfirmed: the broker did not confirm the release; the entry ages
	// out on its TTL and the successor sees an unclean handover.
	leaseReleaseUnconfirmed = "unconfirmed"
	// leaseReleaseWithheld: the owner gave the lease up without releasing it, on purpose
	// (Lease.Withhold), so its entry ages out and the successor sees an unclean handover.
	leaseReleaseWithheld = "withheld"
)

// leaseLabel is the bounded `lease` label for a partition: the partition up to its
// second ':'. A partition named <family>:<kind>:<object> — one lease per external MQTT
// source, event-sources:mqtt:<source> — is labelled by its <family>:<kind>, so a
// per-object identifier never becomes a series of its own. Every other partition the
// platform takes is already one of a small fixed set (sparkplug, lwm2m, the DETECT
// group partitions) and is its own label.
//
// 🔴 NEVER LABEL BY THE HOLDER OR THE EPOCH. The holder is a uuid minted per
// acquisition and the epoch a KV revision that grows with every handover: either would
// make each term a new series, which is unbounded by construction.
func leaseLabel(partition string) string {
	first := strings.IndexByte(partition, ':')
	if first < 0 {
		return partition
	}
	second := strings.IndexByte(partition[first+1:], ':')
	if second < 0 {
		return partition
	}
	return partition[:first+1+second]
}

// leaseMetrics is the ownership and handover instrumentation of every lease one
// service takes. It is built once per NatsManager (initialize phase, beside the stream
// metrics) and shared by every DistributedLease that manager mints, so two leases of
// one family count into the same series.
//
// It separates the two things a standby fleet looks like from outside, which no single
// "acquire failed" counter can: a standby asking for a partition another replica holds
// (standbyRefusals — the intended HA posture, it rises steadily on every healthy
// standby) and a request the broker failed (acquireErrors). Ownership is counted only
// when an acquisition succeeded.
//
// nil-safe: a nil *leaseMetrics no-ops, so a NatsManager or Lease built as a struct
// literal (tests) runs unchanged.
type leaseMetrics struct {
	acquisitions    *prometheus.CounterVec // lease, handover
	standbyRefusals *prometheus.CounterVec // lease
	acquireErrors   *prometheus.CounterVec // lease
	renewFailures   *prometheus.CounterVec // lease
	lost            *prometheus.CounterVec // lease, cause
	releases        *prometheus.CounterVec // lease, result

	mu sync.Mutex
	// known is every lease label this service has asked for, so the held gauge reports
	// 0 for a family it stands by for rather than going absent.
	known map[string]struct{}
	// live is every lease whose term has not ended (not released, no loss recorded).
	live map[*Lease]struct{}
}

func newLeaseMetrics(ms *core.Microservice) *leaseMetrics {
	m := &leaseMetrics{
		acquisitions: ms.NewCounterVec("lease_acquisitions_total",
			"Partition leases this service acquired, i.e. terms of single ownership it began. "+
				"handover=clean when the previous owner had released the partition; handover=unclean "+
				"when no release was on record (the previous owner's entry expired under it after a "+
				"crash, stall or broker partition, or the partition had not been held within one lease TTL). "+
				"A standby refused because another replica holds the partition is not counted here.",
			[]string{"lease", "handover"}),
		standbyRefusals: ms.NewCounterVec("lease_standby_refusals_total",
			"Requests for a partition lease that another replica already holds: a warm standby asking "+
				"again. A steady rate on a standby is the intended posture, not a failure.",
			[]string{"lease"}),
		acquireErrors: ms.NewCounterVec("lease_acquire_errors_total",
			"Requests for a partition lease that failed because the broker did not answer or refused "+
				"the request, as distinct from a standby being told another replica holds it.",
			[]string{"lease"}),
		renewFailures: ms.NewCounterVec("lease_renew_failures_total",
			"Renewals of a held lease that did not land. One is not a loss of ownership: the owner "+
				"keeps the partition until its validity window (one lease TTL after the last renewal "+
				"that landed) closes.",
			[]string{"lease"}),
		lost: ms.NewCounterVec("lease_ownership_lost_total",
			"Terms of ownership that ended without this service releasing the lease. cause=expired: "+
				"the validity window closed with no renewal landing; cause=displaced: the entry was "+
				"overwritten by another owner, deleted or purged while this service held it.",
			[]string{"lease", "cause"}),
		releases: ms.NewCounterVec("lease_releases_total",
			"Releases of a lease this service held. result=released: the release landed and the "+
				"successor can take over at once; result=not_held: nothing of this service's was left "+
				"to delete; result=unconfirmed: the broker did not confirm it, so the entry ages out "+
				"and the successor sees an unclean handover; result=withheld: the owner stopped before "+
				"its own wait for an unclean predecessor ran out, so it deliberately left the entry to "+
				"age out and the successor waits too.",
			[]string{"lease", "result"}),
		known: make(map[string]struct{}),
		live:  make(map[*Lease]struct{}),
	}
	if reg := ms.MetricsRegisterer(); reg != nil {
		reg.MustRegister(&leaseHeldCollector{m: m, desc: prometheus.NewDesc(
			prometheus.BuildFQName(core.METRICS_NAMESPACE, ms.MetricsSubsystem(), "lease_held"),
			"Partition leases of this family this pod holds right now: acquired, not released, no "+
				"loss recorded, and inside the validity window. Evaluated at scrape time. Sum the pods: "+
				"for a single-owner lease, 1 is healthy and 0 means nobody holds it.",
			[]string{"lease"}, nil)})
	}
	return m
}

// see records a lease label the first time this service asks for it and creates every
// series it can carry at zero, so a dashboard reads 0 rather than nothing for a family
// whose events have not happened yet, and a rate over it is defined from the start.
func (m *leaseMetrics) see(label string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	_, seen := m.known[label]
	m.known[label] = struct{}{}
	m.mu.Unlock()
	if seen {
		return
	}
	for _, h := range []string{leaseHandoverClean, leaseHandoverUnclean} {
		m.acquisitions.WithLabelValues(label, h)
	}
	m.standbyRefusals.WithLabelValues(label)
	m.acquireErrors.WithLabelValues(label)
	m.renewFailures.WithLabelValues(label)
	for _, c := range []string{leaseLostExpired, leaseLostDisplaced} {
		m.lost.WithLabelValues(label, c)
	}
	for _, r := range []string{leaseReleaseReleased, leaseReleaseNotHeld, leaseReleaseUnconfirmed, leaseReleaseWithheld} {
		m.releases.WithLabelValues(label, r)
	}
}

// acquired counts a term that began and starts reporting it in the held gauge.
func (m *leaseMetrics) acquired(lease *Lease, clean bool) {
	if m == nil {
		return
	}
	handover := leaseHandoverUnclean
	if clean {
		handover = leaseHandoverClean
	}
	m.acquisitions.WithLabelValues(lease.label, handover).Inc()
	m.mu.Lock()
	m.live[lease] = struct{}{}
	m.mu.Unlock()
}

func (m *leaseMetrics) standby(label string) {
	if m != nil {
		m.standbyRefusals.WithLabelValues(label).Inc()
	}
}

func (m *leaseMetrics) acquireError(label string) {
	if m != nil {
		m.acquireErrors.WithLabelValues(label).Inc()
	}
}

func (m *leaseMetrics) renewFailed(label string) {
	if m != nil {
		m.renewFailures.WithLabelValues(label).Inc()
	}
}

// ended takes a lease out of the held gauge, and counts the loss when cause is set.
// Lease.endTerm calls it at most once per lease.
func (m *leaseMetrics) ended(lease *Lease, cause string) {
	if m == nil {
		return
	}
	if cause != "" {
		m.lost.WithLabelValues(lease.label, cause).Inc()
	}
	m.mu.Lock()
	delete(m.live, lease)
	m.mu.Unlock()
}

func (m *leaseMetrics) released(label, result string) {
	if m != nil {
		m.releases.WithLabelValues(label, result).Inc()
	}
}

// held counts, per known label, the live leases still held. The lease's own lock is
// taken only after m.mu is let go, so the two never nest.
func (m *leaseMetrics) held() map[string]int {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	out := make(map[string]int, len(m.known))
	for label := range m.known {
		out[label] = 0
	}
	live := make([]*Lease, 0, len(m.live))
	for l := range m.live {
		live = append(live, l)
	}
	m.mu.Unlock()
	for _, l := range live {
		if l.termOpen() {
			out[l.label]++
		}
	}
	return out
}

// leaseHeldCollector exports leaseMetrics.held as the lease_held gauge at scrape time.
// It is scrape-time rather than an incremented gauge because a lease's validity window
// closes on its own: a renewer stalled past it holds nothing, and no event marks that
// moment for an incremented gauge to follow.
type leaseHeldCollector struct {
	m    *leaseMetrics
	desc *prometheus.Desc
}

func (c *leaseHeldCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *leaseHeldCollector) Collect(ch chan<- prometheus.Metric) {
	held := c.m.held()
	labels := make([]string, 0, len(held))
	for label := range held {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(held[label]), label)
	}
}
