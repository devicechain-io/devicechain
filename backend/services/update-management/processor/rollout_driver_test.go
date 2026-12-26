// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestRolloutMetricsRecordWhatAStepDid(t *testing.T) {
	reg := prometheus.NewRegistry()
	ms := &core.Microservice{InstanceId: "inst", FunctionalArea: "update-management"}
	ms.UseMetricsRegistry(reg)
	m := NewRolloutMetrics(ms)

	m.Observe(model.RolloutStepResult{Dispatched: 3, Skipped: 1}, nil)
	m.Observe(model.RolloutStepResult{Transition: model.RolloutPaused, Reason: model.PauseFailureThreshold}, nil)
	m.Observe(model.RolloutStepResult{Transition: model.RolloutPaused, Reason: model.PauseArtifactNotAssignable}, nil)
	m.Observe(model.RolloutStepResult{Transition: model.RolloutPaused, Reason: model.PauseFailureRate}, nil)
	m.Observe(model.RolloutStepResult{Transition: model.RolloutPaused, Reason: model.PauseCohortReady}, nil)
	m.Observe(model.RolloutStepResult{Transition: model.RolloutCompleted}, nil)
	m.Observe(model.RolloutStepResult{Dispatched: 9}, errors.New("database down"))

	require.EqualValues(t, 3, testutil.ToFloat64(m.dispatches.WithLabelValues("dispatched")), "a failed step dispatched nothing")
	require.EqualValues(t, 1, testutil.ToFloat64(m.dispatches.WithLabelValues("skipped")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.transitions.WithLabelValues("paused_failure_threshold")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.transitions.WithLabelValues("paused_failure_rate")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.transitions.WithLabelValues("paused_cohort_ready")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.transitions.WithLabelValues("paused_artifact_not_assignable")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.transitions.WithLabelValues("completed")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.failures.WithLabelValues("step")))
	require.EqualValues(t, 0, testutil.ToFloat64(m.failures.WithLabelValues("list")))

	// A failed list query is its own, bounded stage: no step ran, and without it the outage that
	// stops every rollout would not move the counter.
	m.ObserveListFailure(errors.New("database down"))
	require.EqualValues(t, 1, testutil.ToFloat64(m.failures.WithLabelValues("list")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.failures.WithLabelValues("step")))

	var nilMetrics *RolloutMetrics
	nilMetrics.Observe(model.RolloutStepResult{}, nil) // an unwired observer is a no-op, not a panic
	nilMetrics.ObserveListFailure(nil)
}

func TestCommittedRateHaltIsVisibleEvenWhenDeviceLookupFailed(t *testing.T) {
	ms := &core.Microservice{InstanceId: "inst", FunctionalArea: "update-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	m := NewRolloutMetrics(ms)
	// StepRollout returns its committed transition alongside a failed pre-lock lookup.
	m.Observe(model.RolloutStepResult{Transition: model.RolloutPaused, Reason: model.PauseFailureRate}, errors.New("device lookup unavailable"))
	require.EqualValues(t, 1, testutil.ToFloat64(m.transitions.WithLabelValues("paused_failure_rate")))
	require.EqualValues(t, 1, testutil.ToFloat64(m.failures.WithLabelValues("step")))
	require.EqualValues(t, 0, testutil.ToFloat64(m.transitions.WithLabelValues("paused_artifact_not_assignable")))
}

func TestTheRolloutDriverRefusesANonPositiveInterval(t *testing.T) {
	require.Panics(t, func() { NewRolloutDriver(nil, 0, nil) })
}

func TestTheRolloutDriverRefusesMissingPassMetrics(t *testing.T) {
	require.PanicsWithValue(t, "processor.NewRolloutDriver: pass metrics are required", func() {
		NewRolloutDriver(nil, time.Minute, nil)
	})
}

// The rollout loop is stuck in a pass; the offers of open windows go on.
func TestOffersDoNotWaitForTheRolloutLoop(t *testing.T) {
	reg := prometheus.NewRegistry()
	ms := &core.Microservice{InstanceId: "inst", FunctionalArea: "update-management"}
	ms.UseMetricsRegistry(reg)
	api := reportsAPI(t, time.Now())
	require.NoError(t, api.RDB.Database.Migrator().RenameColumn("update_rollouts", "start_at", "gone"))
	stuck, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	api.OnRolloutListFailed = func(error) { once.Do(func() { close(stuck) }); <-release }
	rollouts := NewRolloutDriver(api, time.Millisecond, ms.NewPeriodicTaskMetrics("rollout_driver"))
	offers := NewOfferDriver(api, time.Millisecond, ms.NewPeriodicTaskMetrics("window_offers"))
	require.NoError(t, rollouts.Start(t.Context()))
	<-stuck
	require.NoError(t, offers.Start(t.Context()))
	require.Eventually(t, func() bool {
		families, err := reg.Gather()
		require.NoError(t, err)
		for _, f := range families {
			for _, m := range f.GetMetric() {
				if f.GetName() == "devicechain_updatemanagement_window_offers_passes_total" && m.GetLabel()[0].GetValue() == core.PassComplete && m.GetCounter().GetValue() >= 2 {
					return true
				}
			}
		}
		return false
	}, 20*time.Second, 5*time.Millisecond)
	close(release)
	require.NoError(t, offers.Stop(t.Context()))
	require.NoError(t, rollouts.Stop(t.Context()))
}
