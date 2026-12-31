// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestAverageWriteFailureDoesNotStopDetection(t *testing.T) {
	rp := averageProcessor(t, newTestStore(t), &recordingWriter{})
	rp.handle(averageMsg(t, 1, "acme", testBase, "10"))
	ms, _ := metricService()
	report := NewAverageReporting(ms, nil)
	rp.procCtx, rp.procCancel = context.WithCancel(context.Background())
	defer rp.pcancel()
	started := make(chan struct{})
	release := make(chan struct{})
	rp.usage = &averageReporter{metrics: report, save: func(ctx context.Context, at time.Time, sample []averages.TenantUsage) error {
		close(started)
		select {
		case <-release:
			if sample[0].Readings != 1 {
				return nil // the failure counter assertion detects a mutable sample
			}
		case <-ctx.Done():
		}
		return errors.New("write failed")
	}}
	rp.sampleAverageUsage(testBase)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("writer never started")
	}
	rp.handle(averageMsg(t, 2, "acme", testBase.Add(time.Second), "20"))
	require.True(t, rp.checkpoint(context.Background()))
	require.EqualValues(t, 2, rp.engine.LastSeq())
	select {
	case <-rp.usage.done:
		t.Fatal("detection waited for the stalled usage write")
	default:
	}
	close(release)
	<-rp.usage.done
	require.NoError(t, rp.pctx().Err(), "a failed usage write cancelled detection")
	require.Equal(t, 1.0, testutil.ToFloat64(report.failures))
	rp.handle(averageMsg(t, 3, "acme", testBase.Add(2*time.Second), "30"))
	require.True(t, rp.checkpoint(context.Background()))
	require.EqualValues(t, 3, rp.engine.LastSeq())
	rp.sampleAverageUsage(testBase.Add(59 * time.Second))
	require.Equal(t, 1.0, testutil.ToFloat64(report.held.WithLabelValues("singleton", "readings")))
}

func TestAverageGaugesFollowThePartition(t *testing.T) {
	ms, reg := metricService()
	report := NewAverageReporting(ms, nil)
	report.observe("singleton", []averages.TenantUsage{
		{Tenant: "acme", Usage: averages.Usage{Readings: 2, Windows: 1, Counts: averages.Counts{Late: 1, TooOld: 2, OverLimit: 3, NoRoom: 4}}},
		{Tenant: "other", Usage: averages.Usage{Readings: 5, Windows: 2, Counts: averages.Counts{Late: 1, NoRoom: 1}}},
	})
	require.NotContains(t, string(metricText(t, reg)), "acme")
	require.Equal(t, 7.0, testutil.ToFloat64(report.held.WithLabelValues("singleton", "readings")))
	require.Equal(t, 3.0, testutil.ToFloat64(report.held.WithLabelValues("singleton", "windows")))
	for reason, want := range map[string]float64{"late": 2, "too_old": 2, "over_limit": 3, "no_room": 5} {
		require.Equal(t, want, testutil.ToFloat64(report.missed.WithLabelValues("singleton", reason)), reason)
	}
	report.observe("singleton", nil)
	require.Zero(t, testutil.ToFloat64(report.missed.WithLabelValues("singleton", "late")))
}
