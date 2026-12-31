// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-event-processing/internal/rulehealth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
)

// AverageReporting is shared by the partition workers. Register once per process.
type AverageReporting struct {
	DB       *rdb.RdbManager
	held     *prometheus.GaugeVec
	limit    *prometheus.GaugeVec
	missed   *prometheus.GaugeVec
	failures prometheus.Counter
}

func NewAverageReporting(ms *core.Microservice, db *rdb.RdbManager) *AverageReporting {
	labels := []string{"partition", "resource"}
	return &AverageReporting{
		DB:       db,
		held:     ms.NewGaugeVec("detect_average_held", "Readings and windows held by this partition.", labels),
		limit:    ms.NewGaugeVec("detect_average_limit", "Partition capacity for readings and windows.", labels),
		missed:   ms.NewGaugeVec("detect_average_missed", "Readings without an average by reason. Counts can fall as idle windows are dropped.", []string{"partition", "reason"}),
		failures: ms.NewCounter("detect_average_write_failures_total", "Failed background passes writing live average usage."),
	}
}

func (m *AverageReporting) observe(partition string, rows []averages.TenantUsage) {
	var sum averages.Usage
	for _, row := range rows {
		sum.Readings += row.Readings
		sum.Windows += row.Windows
		sum.Late += row.Late
		sum.TooOld += row.TooOld
		sum.OverLimit += row.OverLimit
		sum.NoRoom += row.NoRoom
	}
	m.held.WithLabelValues(partition, "readings").Set(float64(sum.Readings))
	m.held.WithLabelValues(partition, "windows").Set(float64(sum.Windows))
	m.limit.WithLabelValues(partition, "readings").Set(float64(averages.DefaultLimits.PartitionReadings))
	m.limit.WithLabelValues(partition, "windows").Set(float64(averages.DefaultLimits.PartitionWindows))
	m.missed.WithLabelValues(partition, "late").Set(float64(sum.Late))
	m.missed.WithLabelValues(partition, "too_old").Set(float64(sum.TooOld))
	m.missed.WithLabelValues(partition, "over_limit").Set(float64(sum.OverLimit))
	m.missed.WithLabelValues(partition, "no_room").Set(float64(sum.NoRoom))
}

type averageReporter struct {
	metrics *AverageReporting
	save    func(context.Context, time.Time, []averages.TenantUsage) error
	next    time.Time
	cancel  context.CancelFunc
	done    chan struct{}
}

// Only the leading loop touches the set. Admit one copy with no backlog, even on a hung write.
func (rp *ResolvedEventsProcessor) sampleAverageUsage(now time.Time) {
	w := rp.usage
	if w == nil || now.Before(w.next) || rp.stale || (rp.leadershipEnabled() && !rp.heldNow()) {
		return
	}
	if w.done != nil {
		select {
		case <-w.done:
		default:
			return
		}
	}
	w.next = now.Add(time.Minute)
	rows := rp.averages.AllUsage()
	w.metrics.observe(rp.partitionID(), rows)
	ctx, cancel := context.WithTimeout(rp.pctx(), rulehealth.DefaultWriteTimeout)
	w.cancel = cancel
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		defer cancel()
		if err := w.save(ctx, now.UTC(), rows); err != nil {
			w.metrics.failures.Inc()
		}
	}()
}

// Join the term's writer before handing the partition to the next owner.
func (w *averageReporter) stop() {
	if w.cancel != nil {
		w.cancel()
		<-w.done
	}
}
