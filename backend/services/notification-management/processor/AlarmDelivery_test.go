// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestLateDeescalationCannotRegressSameCycleSeverity(t *testing.T) {
	clock := outsideQuiet
	n, api, adapter, ctx := quietFixture(t, "", "", "", &clock)
	raised := clock
	notify := func(kind dmcontract.AlarmEventType, severity string, offset time.Duration) {
		t.Helper()
		event := eventAt(kind, severity, raised.Add(offset))
		event.RaisedTime = raised
		require.NoError(t, n.Notify(ctx, event))
	}
	notify(dmcontract.AlarmEventRaised, "MAJOR", 0)
	notify(dmcontract.AlarmEventEscalated, "CRITICAL", 2*time.Second)
	notify(dmcontract.AlarmEventDeescalated, "MINOR", time.Second)
	states, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, "CRITICAL", states[0].Severity)
	require.Equal(t, 2, adapter.calls)

	clock = raised.Add(time.Minute)
	p := enabledPolicies(t, api, ctx)[0]
	p.Rules[0].Severity = "CRITICAL"
	p.EscalateAfterSeconds.Valid, p.EscalateAfterSeconds.Int64 = true, 10
	require.NoError(t, n.Escalate(ctx, states[0], []*model.NotificationPolicy{p}, clock, 5))
	require.Equal(t, 3, adapter.calls)

	// The scheduler's wall clock must not block a genuinely later transition.
	notify(dmcontract.AlarmEventDeescalated, "MINOR", 4*time.Second)
	notify(dmcontract.AlarmEventDeescalated, "MAJOR", 3*time.Second)
	states, err = api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.Equal(t, "MINOR", states[0].Severity)
}

func TestLegacyReleaseLeaseSurvivesCurrentPolicyEdit(t *testing.T) {
	clock := insideQuiet
	n, api, other, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	clock = time.Now().UTC().Add(time.Second)
	if clock.Before(quietEnds) {
		clock = quietEnds
	}
	due, err := v17DueDeferrals(api.RDB.DB(ctx), clock, releaseBatch)
	require.NoError(t, err)
	require.Len(t, due, 1)
	until := clock.Add(time.Minute)
	won, err := v17LeaseDeferral(api.RDB.DB(ctx), due[0], until)
	require.NoError(t, err)
	require.True(t, won)

	req := &model.NotificationPolicyUpdateRequest{}
	req.QuietHoursTimezone.Set, req.QuietHoursSlots.Set = true, true
	_, err = api.UpdateNotificationPolicy(ctx, "p1", req, nil)
	require.NoError(t, err)
	policies := enabledPolicies(t, api, ctx)
	clock = until.Add(-time.Second)
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Zero(t, other.calls, "a second sender broke the legacy lease")
	require.Len(t, heldRows(t, api, ctx), 1)

	// The legacy sender crashed before finishing.
	clock = until
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Equal(t, 1, other.calls)
	require.Empty(t, heldRows(t, api, ctx))
}

func TestMemoizedTimeoutDoesNotExhaustUnattemptedHeldPage(t *testing.T) {
	clock := insideQuiet
	n, api, recovered, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	n.attempts = 1
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	dead := &deadRecorder{}
	n.UseDeadLetters(deadletter.NewProducer(ms).NewSink(dead))

	probe := eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)
	probe.AlarmToken = "probe"
	require.NoError(t, n.Notify(ctx, probe))
	holdOne(t, n, api, ctx, clock)
	held := heldRows(t, api, ctx)[0]
	require.NoError(t, api.RDB.DB(ctx).Model(held).Update("attempts", maxReleaseAttempts-1).Error)

	timeout := &funcAdapter{fn: func(int) error { return context.DeadlineExceeded }}
	n.adapters[model.ChannelTypeSMTP] = timeout
	policies := enabledPolicies(t, api, ctx)
	clock = quietEnds
	pass := &tenantPass{deadline: time.Now().Add(time.Minute), timedOut: make(map[uint]bool)}
	require.Error(t, n.ReleaseHeld(context.WithValue(ctx, tenantPassKey{}, pass), policies, clock))
	require.Equal(t, 1, timeout.calls)
	require.Empty(t, dead.msgs)
	rows := heldRows(t, api, ctx)
	require.Len(t, rows, 1)
	require.Equal(t, maxReleaseAttempts-1, rows[0].Attempts)

	// The failed probe is in backoff. Only the skipped alarm should send.
	n.adapters[model.ChannelTypeSMTP] = recovered
	clock = clock.Add(time.Second)
	require.NoError(t, n.ReleaseHeld(ctx, policies, clock))
	require.Equal(t, 1, recovered.calls)
	require.Empty(t, heldRows(t, api, ctx))
	require.Empty(t, dead.msgs)
}
