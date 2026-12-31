// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func instruments(w *Worker) *prometheus.Registry {
	reg := prometheus.NewRegistry()
	ms := &core.Microservice{FunctionalArea: "event-management"}
	ms.UseMetricsRegistry(reg)
	w.pod.metrics = NewMetrics(ms, w.api.RDB, 1)
	return reg
}

func scrape(t *testing.T, reg *prometheus.Registry) map[string]float64 {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	values := make(map[string]float64)
	for _, f := range families {
		for _, metric := range f.Metric {
			key := f.GetName()
			for _, label := range metric.Label {
				if strings.HasPrefix(key, prefix+"sampler_") {
					require.Equal(t, "outcome", label.GetName())
				} else {
					require.Contains(t, []string{"state", "reason"}, label.GetName())
				}
				key += "/" + label.GetValue()
			}
			values[key] = metric.GetGauge().GetValue() + metric.GetCounter().GetValue()
		}
	}
	return values
}

const prefix = "devicechain_eventmanagement_parquet_"

func TestParquetSchedule(t *testing.T) {
	w := fixture(t)
	reg := instruments(w)
	db := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	sample := func(overdue, held float64) {
		t.Helper()
		require.NoError(t, w.pod.metrics.sample(t.Context()))
		values := scrape(t, reg)
		require.Equal(t, overdue, values[prefix+"overdue_jobs"])
		require.Equal(t, held, values[prefix+"held_runs/ACTIVE"])
	}
	sample(1, 0)
	require.NoError(t, db.Exec("UPDATE parquet_exports SET delivery='PAUSED'").Error)
	sample(0, 0)
	v := scrape(t, reg)
	require.Equal(t, 1., v[prefix+"jobs/PAUSED"])
	require.Equal(t, 1., v[prefix+"pending_markers"])
	require.Negative(t, v[prefix+"retention_margin_seconds"])
	require.NoError(t, db.Exec("UPDATE parquet_exports SET delivery='ACTIVE'").Error)
	require.NoError(t, db.Exec("UPDATE parquet_jobs SET schedule='DAILY', next_cycle=?", time.Now().UTC().Add(time.Hour)).Error)
	sample(0, 0)
	require.NoError(t, db.Exec("UPDATE parquet_exports SET delivery='DRAINING', enabled=false").Error)
	sample(1, 0)
	require.NoError(t, db.Exec("DELETE FROM parquet_markers").Error)
	sample(0, 0)
}

func TestParquetIdleSchedule(t *testing.T) {
	w := fixture(t)
	reg := instruments(w)
	db := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec("DELETE FROM parquet_markers").Error)
	require.NoError(t, db.Exec("UPDATE parquet_jobs SET schedule='DAILY'").Error)
	require.NoError(t, w.pod.metrics.sample(t.Context()))
	v := scrape(t, reg)
	require.Equal(t, 1., v[prefix+"jobs/ACTIVE"])
	require.Zero(t, v[prefix+"held_runs/ACTIVE"])
	require.Zero(t, v[prefix+"overdue_jobs"])
	require.Zero(t, v[prefix+"oldest_overdue_seconds"])
}

func TestParquetRetryAndHold(t *testing.T) {
	w := fixture(t)
	reg := instruments(w)
	db := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	w.store.(*localStore).fail = parquetstore.ErrUnreachable
	require.Error(t, w.RunOnce(t.Context()))
	m := w.pod.metrics
	require.NoError(t, m.sample(t.Context()))
	v := scrape(t, reg)
	require.Equal(t, 1., v[prefix+"overdue_jobs"])
	require.Greater(t, v[prefix+"oldest_overdue_seconds"], 7200., "a failing store must look late although its retry lies ahead")
	require.Equal(t, 1., v[prefix+"retries_total"])
	require.Equal(t, 1., v[prefix+"turns_total/retry"])
	require.NoError(t, db.Exec("UPDATE parquet_runs SET next_retry=?", day).Error)
	w.store.(*localStore).fail = parquetstore.ErrTooLarge
	require.ErrorIs(t, w.RunOnce(t.Context()), ErrHold)
	require.NoError(t, m.sample(t.Context()))
	require.Equal(t, 1., scrape(t, reg)[prefix+"held_runs/ACTIVE"])
	require.NoError(t, db.Exec("UPDATE parquet_exports SET delivery='PAUSED'").Error)
	require.NoError(t, m.sample(t.Context()))
	require.Zero(t, scrape(t, reg)[prefix+"held_runs/ACTIVE"])
}

func TestParquetPublishedLossSurvivesRestart(t *testing.T) {
	w := fixture(t)
	reg := instruments(w)
	db := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec("DELETE FROM measurement_events WHERE occurred_time = ?", day).Error)
	published(t, w, 1, 1, 1)
	v := scrape(t, reg)
	require.EqualValues(t, len(w.store.(*localStore).files), v[prefix+"files_written_total"])
	require.Positive(t, v[prefix+"source_rows_total"])
	require.Positive(t, v[prefix+"bytes_sent_total"])
	reg = instruments(w)
	require.Zero(t, scrape(t, reg)[prefix+"missing_rows"])
	require.NoError(t, w.pod.metrics.sample(t.Context()))
	v = scrape(t, reg)
	require.Equal(t, 1., v[prefix+"missing_rows"])
	require.Equal(t, 1., v[prefix+"published_gaps"])
	require.Positive(t, v[prefix+"last_loss_timestamp_seconds"])
	require.Equal(t, v[prefix+"last_loss_timestamp_seconds"], v[prefix+"last_published_timestamp_seconds"])
	require.Zero(t, v[prefix+"pending_markers"])
	require.NoError(t, db.Exec("UPDATE parquet_runs SET state='HOLD'").Error)
	require.NoError(t, w.pod.metrics.sample(t.Context()))
	require.Zero(t, scrape(t, reg)[prefix+"missing_rows"])
}
