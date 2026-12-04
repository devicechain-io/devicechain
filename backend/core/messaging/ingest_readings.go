// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sync"
	"time"

	nats "github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

// Live ingest and failed-event replay share one per-tenant reading ceiling, but live ingest
// NEVER asks anyone before admitting a reading. Each ingest area admits locally, exactly as it
// does with replay switched off, and afterwards tells event-management what it admitted, on an
// interval, by a fire-and-forget publish. event-management subtracts that observed live rate
// from the tenant's ceiling and lets replay spend only what is left. A slow, absent or
// restarting event-management therefore costs replay its headroom, never live ingest a reading.

// IngestUsageInterval is how often an ingest area reports what it admitted.
const IngestUsageInterval = time.Second

// IngestUsageWindow is how far back event-management sums reports into a live rate, and how long
// it keeps believing a reporter that has gone quiet. A window with no report at all is unknown
// usage, and replay waits on unknown usage rather than assume the tenant is idle.
const IngestUsageWindow = 5 * time.Second

const (
	maxIngestUsageTenantsPerReport = 256
	maxIngestUsageReportBytes      = 64 << 10
	maxIngestUsageReporterBytes    = 256
	maxIngestUsageTenantBytes      = 128
	maxIngestUsageReadings         = 1 << 40
)

// IngestReadingUsageSubject carries the ingest areas' admitted-reading reports.
func IngestReadingUsageSubject(instance string) string {
	return instance + ".internal.ingest.usage"
}

// ReportsIngestReadingUsage names the areas that admit device readings and report them.
func ReportsIngestReadingUsage(area string) bool {
	return slices.Contains([]string{"event-sources", "lwm2m-ingest", "sparkplug-ingest"}, area)
}

// IngestUsageReport is one interval of one reporter's admitted readings, per tenant. A report
// with no tenants is a heartbeat: it says the reporter is alive and admitted nothing.
type IngestUsageReport struct {
	Reporter string           `json:"reporter"`
	Tenants  map[string]int64 `json:"tenants,omitempty"`
}

// IngestUsageRecorder accumulates what an ingest area admitted between two reports. Add is the
// hot path: one map increment under a mutex, nothing on the network.
type IngestUsageRecorder struct {
	mu      sync.Mutex
	pending map[string]int64
}

func NewIngestUsageRecorder() *IngestUsageRecorder {
	return &IngestUsageRecorder{pending: make(map[string]int64)}
}

// Add records readings a gate has already admitted. It never refuses and never blocks on I/O.
func (r *IngestUsageRecorder) Add(tenant string, readings int) {
	if r == nil || tenant == "" || readings <= 0 {
		return
	}
	r.mu.Lock()
	r.pending[tenant] += int64(readings)
	r.mu.Unlock()
}

// Reports drains what was admitted since the last call into reports of a bounded size. It always
// returns at least one report, so a reporter that admitted nothing still says it is alive.
func (r *IngestUsageRecorder) Reports(reporter string) []IngestUsageReport {
	r.mu.Lock()
	pending := r.pending
	r.pending = make(map[string]int64, len(pending))
	r.mu.Unlock()
	tenants := make([]string, 0, len(pending))
	for tenant := range pending {
		tenants = append(tenants, tenant)
	}
	slices.Sort(tenants)
	reports := []IngestUsageReport{{Reporter: reporter}}
	for _, tenant := range tenants {
		last := &reports[len(reports)-1]
		if len(last.Tenants) == maxIngestUsageTenantsPerReport {
			reports = append(reports, IngestUsageReport{Reporter: reporter})
			last = &reports[len(reports)-1]
		}
		if last.Tenants == nil {
			last.Tenants = make(map[string]int64)
		}
		last.Tenants[tenant] = pending[tenant]
	}
	return reports
}

// Run reports every interval until ctx ends. A publish that fails is logged and dropped: the
// report is advisory, and a lost one only makes replay more cautious for a window.
func (r *IngestUsageRecorder) Run(ctx context.Context, reporter string, interval time.Duration,
	publish func([]byte) error) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, report := range r.Reports(reporter) {
			data, err := json.Marshal(report)
			if err != nil {
				continue
			}
			if err := publish(data); err != nil {
				log.Debug().Err(err).Msg("Reporting admitted ingest readings")
			}
		}
	}
}

// StartIngestUsageReporter reports recorder's admissions every IngestUsageInterval, over the
// manager current at each tick, until the returned function is called. Every ingest area runs it
// whether or not failed-event replay is switched on, so no ingest area reads that switch at all.
func StartIngestUsageReporter(area string, recorder *IngestUsageRecorder, manager func() *NatsManager) context.CancelFunc {
	host, _ := os.Hostname()
	ctx, cancel := context.WithCancel(context.Background())
	go recorder.Run(ctx, area+"/"+host, IngestUsageInterval, func(data []byte) error {
		return manager().PublishIngestUsage(data)
	})
	return cancel
}

// PublishIngestUsage sends one report. It is a core publish: no reply, no acknowledgement.
func (nmgr *NatsManager) PublishIngestUsage(data []byte) error {
	if nmgr == nil || nmgr.Conn() == nil {
		return nats.ErrConnectionClosed
	}
	return nmgr.Conn().Publish(IngestReadingUsageSubject(nmgr.Microservice.InstanceId), data)
}

// SubscribeIngestUsage delivers every reporter's reports to this replica. It is a plain
// subscription, not a queue group: each event-management replica gates its own replay workers,
// so each needs the whole picture.
func (nmgr *NatsManager) SubscribeIngestUsage(observe func(IngestUsageReport)) (*nats.Subscription, error) {
	return SubscribeSynced(nmgr.Conn(), IngestReadingUsageSubject(nmgr.Microservice.InstanceId), func(msg *nats.Msg) {
		if report, ok := DecodeIngestUsageReport(msg.Data); ok {
			observe(report)
		}
	})
}

// DecodeIngestUsageReport accepts only a well-formed, bounded report.
func DecodeIngestUsageReport(data []byte) (IngestUsageReport, bool) {
	var report IngestUsageReport
	if len(data) > maxIngestUsageReportBytes || json.Unmarshal(data, &report) != nil ||
		report.Reporter == "" || len(report.Reporter) > maxIngestUsageReporterBytes ||
		len(report.Tenants) > maxIngestUsageTenantsPerReport {
		return IngestUsageReport{}, false
	}
	for tenant, readings := range report.Tenants {
		if tenant == "" || len(tenant) > maxIngestUsageTenantBytes || readings <= 0 || readings > maxIngestUsageReadings {
			return IngestUsageReport{}, false
		}
	}
	return report, true
}

// IngestUsageTracker is event-management's view of live ingest: the readings every reporter
// admitted per tenant over the last window.
type IngestUsageTracker struct {
	mu        sync.Mutex
	window    time.Duration
	reporters map[string]time.Time
	samples   map[string][]ingestUsageSample
	swept     time.Time
}

type ingestUsageSample struct {
	at       time.Time
	readings int64
}

func NewIngestUsageTracker(window time.Duration) *IngestUsageTracker {
	return &IngestUsageTracker{window: window, reporters: map[string]time.Time{},
		samples: map[string][]ingestUsageSample{}}
}

// Observe records one report as received at now.
func (t *IngestUsageTracker) Observe(report IngestUsageReport, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.reporters[report.Reporter] = now
	for tenant, readings := range report.Tenants {
		t.samples[tenant] = append(t.samples[tenant], ingestUsageSample{at: now, readings: readings})
	}
	t.pruneLocked(now)
}

// Rate is the tenant's observed live rate in readings per second. known is false when no
// reporter has been heard from within the window: then nothing is known about live ingest, and
// the caller must not read the zero rate as an idle tenant.
func (t *IngestUsageTracker) Rate(tenant string, now time.Time) (rate float64, known bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(now)
	cutoff := now.Add(-t.window)
	alive := false
	for _, at := range t.reporters {
		alive = alive || at.After(cutoff)
	}
	if !alive {
		return 0, false
	}
	var sum int64
	for _, sample := range t.samples[tenant] {
		if sample.at.After(cutoff) {
			sum += sample.readings
		}
	}
	return float64(sum) / t.window.Seconds(), true
}

// pruneLocked forgets reporters and samples older than the window, at most once a second: a
// full sweep is linear in the tenants seen, and Rate filters by age itself in between.
func (t *IngestUsageTracker) pruneLocked(now time.Time) {
	if now.Sub(t.swept) < time.Second && !now.Before(t.swept) {
		return
	}
	t.swept = now
	cutoff := now.Add(-t.window)
	for reporter, at := range t.reporters {
		if !at.After(cutoff) {
			delete(t.reporters, reporter)
		}
	}
	for tenant, samples := range t.samples {
		keep := samples[:0]
		for _, sample := range samples {
			if sample.at.After(cutoff) {
				keep = append(keep, sample)
			}
		}
		if len(keep) == 0 {
			delete(t.samples, tenant)
		} else {
			t.samples[tenant] = keep
		}
	}
}
