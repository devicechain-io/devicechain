// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
)

// Metrics owns one sampler per process. Across pods take max of shared
// observations and sum rates only for the worker counters.
type Metrics struct {
	*core.PeriodicTask
	db            *rdb.RdbManager
	retentionDays int
	jobs, held    *prometheus.GaugeVec
	overdue, age  prometheus.Gauge
	last, loss    prometheus.Gauge
	missing, gaps prometheus.Gauge
	pending       prometheus.Gauge
	margin, size  prometheus.Gauge

	turns                      *prometheus.CounterVec
	rows, files, sent, retries prometheus.Counter
}

func NewMetrics(ms *core.Microservice, db *rdb.RdbManager, retentionDays int) *Metrics {
	m := &Metrics{
		db:            db,
		retentionDays: retentionDays,
		jobs:          ms.NewGaugeVec("parquet_jobs", "Export jobs by delivery state.", []string{"state"}),
		held:          ms.NewGaugeVec("parquet_held_runs", "Held runs by delivery state.", []string{"state"}),
		overdue:       ms.NewGauge("parquet_overdue_jobs", "Active or draining jobs with work past its cycle."),
		age:           ms.NewGauge("parquet_oldest_overdue_seconds", "Seconds past the oldest unfinished cycle."),
		last:          ms.NewGauge("parquet_last_published_timestamp_seconds", "Latest publication in Unix seconds, zero before publication."),
		loss:          ms.NewGauge("parquet_last_loss_timestamp_seconds", "Latest publication with missing readings in Unix seconds, zero before loss."),
		missing:       ms.NewGauge("parquet_missing_rows", "Missing readings across retained published runs."),
		gaps:          ms.NewGauge("parquet_published_gaps", "Gaps across retained published runs."),
		pending:       ms.NewGauge("parquet_pending_markers", "Unassigned markers, capped at 100000."),
		margin:        ms.NewGauge("parquet_retention_margin_seconds", "Seconds until the earliest outstanding reading reaches retention, +Inf if none or disabled."),
		size:          ms.NewGauge("parquet_marker_storage_bytes", "Allocated marker table and index bytes with outstanding work and retention off."),
		turns:         ms.NewCounterVec("parquet_turns_total", "Export turns by result.", []string{"reason"}),
		rows:          ms.NewCounter("parquet_source_rows_total", "Measurement rows read, including regeneration."),
		files:         ms.NewCounter("parquet_files_written_total", "Successful conditional object writes including manifests."),
		sent:          ms.NewCounter("parquet_bytes_sent_total", "Payload bytes submitted to storage including retries."),
		retries:       ms.NewCounter("parquet_retries_total", "Transient turns deferred for retry."),
	}
	m.margin.Set(math.Inf(1))
	m.PeriodicTask = core.NewPeriodicTask(ms.FunctionalArea, "parquet_sampler", time.Minute, m.sample,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("parquet_sampler"), core.WithImmediateFirstPass())
	return m
}

func (w *Worker) SetMetrics(m *Metrics) { w.pod.metrics = m }

func (m *Metrics) recordRows(rows int) {
	if m != nil {
		m.rows.Add(float64(rows))
	}
}

func (m *Metrics) recordWrite(length int64, err error) {
	if m != nil {
		m.sent.Add(float64(length))
		if err == nil {
			m.files.Inc()
		}
	}
}

func (m *Metrics) recordTurn(err error, claimed bool) {
	if m == nil {
		return
	}
	result := "success"
	switch {
	case err == nil && !claimed:
		result = "idle"
	case errors.Is(err, ErrYield):
		result = "yield"
	case errors.Is(err, model.ErrParquetLeaseLost):
		result = "lost"
	case errors.Is(err, ErrHold), errors.Is(err, model.ErrParquetBalanceConflict):
		result = "hold"
	case err != nil:
		result = "retry"
		m.retries.Inc()
	}
	m.turns.WithLabelValues(result).Inc()
}

type deliveryCounts struct {
	State                    string
	Jobs, Held, Overdue, Age float64
}

type snapshot struct {
	Last, Loss, Missing, Gaps float64
	Pending, Size             float64
	Earliest                  *float64
}

func (m *Metrics) sample(ctx context.Context) error {
	var s snapshot
	var states []deliveryCounts
	var now time.Time
	opts := rdb.SnapshotOptions{Timeout: 5 * time.Second, StatementTimeout: 4 * time.Second, LockTimeout: time.Second}
	// Instance gauges span tenants. Only aggregates leave this read-only
	// snapshot, and the joins pin tenant and export identity before counting.
	err := m.db.ReadSnapshot(core.WithSystemContext(ctx), opts, func(_ context.Context, tx *gorm.DB) error {
		var err error
		now, err = rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		epoch := "EXTRACT(EPOCH FROM %s)"
		if tx.Dialector.Name() == "sqlite" {
			epoch = "CAST(strftime('%%s', %s) AS INTEGER)"
		}
		// Assignment seals next_cycle ahead of publication. The open run
		// keeps its own cycle. A retry time moves with every failed turn, so
		// lateness is measured from the cycle or a dead store never looks late.
		query := fmt.Sprintf(`WITH jobs AS (
			SELECT e.delivery AS state, r.state = 'HOLD' AS held,
				CASE WHEN (e.delivery='ACTIVE' AND e.enabled) OR (e.delivery='DRAINING' AND NOT e.enabled)
				THEN CASE WHEN r.state='ACTIVE' THEN r.cycle
					WHEN r.run_id IS NULL AND EXISTS (SELECT 1 FROM parquet_markers m
						WHERE m.tenant_id=j.tenant_id AND m.export_id=j.export_id AND m.assigned IS NULL)
					THEN CASE WHEN e.delivery='DRAINING' AND j.next_cycle > ? THEN ? ELSE j.next_cycle END
				END END AS due
			FROM parquet_jobs j JOIN parquet_exports e ON e.tenant_id=j.tenant_id AND e.token=j.export_id
				AND e.incarnation=j.incarnation AND e.generation=j.revision
			LEFT JOIN parquet_runs r ON r.tenant_id=j.tenant_id AND r.state <> 'PUBLISHED'
				AND r.export_id=j.export_id AND r.incarnation=j.incarnation AND r.revision=j.revision
				AND r.destination_id=j.destination_id
			WHERE NOT EXISTS (SELECT 1 FROM `+rdb.FenceTable+` f
				WHERE f.token=j.tenant_id AND f.completed_at IS NULL))
			SELECT state, COUNT(*) AS jobs, COUNT(*) FILTER (WHERE held) AS held,
				COUNT(*) FILTER (WHERE due <= ?) AS overdue, ? - %s AS age
			FROM jobs GROUP BY state`, fmt.Sprintf(epoch, "MIN(due)"))
		if err := tx.Raw(query, now.UTC(), now.UTC(), now.UTC(), now.Unix()).Scan(&states).Error; err != nil {
			return err
		}
		publications := fmt.Sprintf(`SELECT COALESCE(%s,0), COALESCE(%s,0), COALESCE(SUM(missing),0),
			(SELECT COUNT(*) FROM parquet_gaps g JOIN parquet_runs r
				ON g.tenant_id=r.tenant_id AND g.run_id=r.run_id WHERE r.state='PUBLISHED') AS gaps
			FROM parquet_runs WHERE state='PUBLISHED'`, fmt.Sprintf(epoch, "MAX(finished_at)"),
			fmt.Sprintf(epoch, "MAX(CASE WHEN missing > 0 THEN finished_at END)"))
		if err := tx.Raw(publications).Row().Scan(&s.Last, &s.Loss, &s.Missing, &s.Gaps); err != nil {
			return err
		}
		// Assigned markers survive until settlement. Include those and paused exports.
		markers := fmt.Sprintf(`SELECT %s AS earliest, (SELECT COUNT(*) FROM
			(SELECT 1 FROM parquet_markers WHERE assigned IS NULL LIMIT 100000) pending) AS pending
			FROM parquet_markers`, fmt.Sprintf(epoch, "MIN(earliest)"))
		if err := tx.Raw(markers).Row().Scan(&s.Earliest, &s.Pending); err != nil {
			return err
		}
		if m.retentionDays == 0 && s.Earliest != nil && tx.Dialector.Name() == "postgres" {
			return tx.Raw("SELECT pg_total_relation_size('parquet_markers')").Row().Scan(&s.Size)
		}
		return nil
	})
	if err != nil {
		return err
	}
	var overdue, age float64
	for _, state := range []string{model.ParquetActive, model.ParquetDraining, model.ParquetPaused, model.ParquetRestoreHold} {
		var row deliveryCounts
		for _, d := range states {
			if d.State == state {
				row = d
			}
		}
		m.jobs.WithLabelValues(state).Set(row.Jobs)
		m.held.WithLabelValues(state).Set(row.Held)
		overdue += row.Overdue
		age = max(age, row.Age)
	}
	m.overdue.Set(overdue)
	m.age.Set(age)
	m.last.Set(s.Last)
	m.loss.Set(s.Loss)
	m.missing.Set(s.Missing)
	m.gaps.Set(s.Gaps)
	m.pending.Set(s.Pending)
	margin := math.Inf(1)
	if m.retentionDays > 0 && s.Earliest != nil {
		margin = *s.Earliest + float64(m.retentionDays)*86400 - float64(now.Unix())
	}
	m.margin.Set(margin)
	m.size.Set(s.Size)
	return nil
}
