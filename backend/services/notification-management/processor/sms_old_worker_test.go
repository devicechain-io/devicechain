// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// The worker of the release before this one runs beside the new one during a rolling upgrade, over
// the same rows. It knows no "sms" channel type and has no adapter for one. This file uses nothing
// that release does not have, so that it also compiles and passes there unchanged.

// smsWatchingStore tells whether the worker asked for the sms channel's credential.
type smsWatchingStore struct {
	fakeSecretStore
	t *testing.T
}

func (s *smsWatchingStore) ResolveDeliveryChannel(ctx context.Context, ch *model.NotificationChannel) (*model.NotificationChannel, []byte, error) {
	if ch.ChannelType == "sms" {
		s.t.Error("an old worker read an sms channel's credential")
	}
	return s.fakeSecretStore.ResolveDeliveryChannel(ctx, ch)
}

func oldWorker(t *testing.T, sibling bool) (*PolicyNotifier, *model.Api, context.Context, *fakeAdapter, *time.Time) {
	t.Helper()
	api, ctx, clock := fencedApi(t), tenantScoped(), insideQuiet
	mail := &fakeAdapter{}
	n := testNotifier(newAdapterRegistry(nil, nil))
	delete(n.adapters, "sms")
	n.adapters[model.ChannelTypeSMTP] = mail
	n.api, n.store = api, &smsWatchingStore{t: t}
	n.now = func() time.Time { return clock }
	n.refused = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "deliveries_refused_total"}, []string{"reason"})
	n.quiet = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "quiet_hours_total"}, []string{"outcome"})
	p := escalatingPolicy("p", 60, 3)
	p.NotifyOnClear = true
	require.NoError(t, api.RDB.DB(ctx).Create(p).Error)
	add := func(token, kind string, recipients ...string) {
		ch := enabledChannel(token, kind)
		ch.ID, ch.Config = 0, nil
		require.NoError(t, api.RDB.DB(ctx).Create(ch).Error)
		rl := rule(model.SeverityAny, nil, recipients...)
		rl.PolicyId, rl.ChannelId = p.ID, ch.ID
		require.NoError(t, api.RDB.DB(ctx).Create(&rl).Error)
	}
	add("phone", "sms")
	if sibling {
		add("smtp-1", model.ChannelTypeSMTP, "ops@x.com")
	}
	return n, api, ctx, mail, &clock
}

// The text is left out, loudly, and the other channel is paged as always.
func TestOldWorkerSkipsSMSAndPagesTheRest(t *testing.T) {
	n, api, ctx, mail, clock := oldWorker(t, true)
	logs := captureLogs(t)
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", *clock)))
	require.Equal(t, 1, mail.calls)
	require.Equal(t, 1.0, testutil.ToFloat64(n.refused.WithLabelValues("no_adapter")))
	require.Contains(t, logs.String(), `"channel":"phone"`)
	require.Equal(t, 1, int(mustOpen(t, api, ctx).NotifyCount))
}

// An alarm that only goes to a phone reaches nobody, and its event is acknowledged: an old worker
// loses the text. It does not leave it to be sent a second time.
func TestOldWorkerAcknowledgesAnSMSOnlyAlarm(t *testing.T) {
	n, api, ctx, _, clock := oldWorker(t, false)
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", *clock)))
	states, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Empty(t, states)
}

// What a new worker held and an old one releases is dropped, and counted as having no route.
func TestOldWorkerDropsAHeldSMS(t *testing.T) {
	n, api, ctx, _, clock := oldWorker(t, false)
	require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationPolicy{}).Where("1 = 1").UpdateColumns(map[string]any{
		"quiet_hours_timezone": "Europe/Berlin", "quiet_hours_slots": datatypes.JSON(quietSlots)}).Error)
	n.adapters["sms"] = &fakeAdapter{} // the new worker, which holds it
	require.NoError(t, n.Notify(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", *clock)))
	delete(n.adapters, "sms")
	require.Len(t, heldRows(t, api, ctx), 1)
	*clock = quietEnds
	require.NoError(t, n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), *clock))
	require.Empty(t, heldRows(t, api, ctx))
	require.Equal(t, 1.0, testutil.ToFloat64(n.quiet.WithLabelValues(quietDroppedPolicy)))
}

// An alarm a new worker texted about: an old worker sends no reminder and leaves the tier to the new
// one. It does take the clear, whose text is then lost.
func TestOldWorkerRemindsNobodyAndSpendsTheClear(t *testing.T) {
	n, api, ctx, _, clock := oldWorker(t, false)
	raised := eventAt(dmcontract.AlarmEventRaised, "MAJOR", *clock)
	n.adapters["sms"] = &fakeAdapter{}
	n.store = &fakeSecretStore{}
	deliveries := n.appendRuleDeliveries("p", "MAJOR", enabledPolicies(t, api, ctx)[0].Rules, map[string]int{}, nil, nil)
	require.Len(t, deliveries, 1)
	_, err := api.RecordPagedFrom(ctx, "a1", "k", "MAJOR", raised.RaisedTime, *clock, pagedTargets(deliveries), eventSource(raised),
		raised.OccurredTime, *clock)
	require.NoError(t, err)
	delete(n.adapters, "sms")
	n.store = &smsWatchingStore{t: t}

	*clock = clock.Add(2 * time.Minute)
	require.NoError(t, n.Escalate(ctx, mustOpen(t, api, ctx), enabledPolicies(t, api, ctx), *clock, 5))
	state := mustOpen(t, api, ctx)
	require.Zero(t, state.EscalationLevel)
	require.False(t, state.HasPendingEscalation())

	cleared := eventAt(dmcontract.AlarmEventCleared, "MAJOR", *clock)
	cleared.RaisedTime = raised.RaisedTime
	require.NoError(t, n.Notify(ctx, cleared))
	states, err := api.NotificationStatesByAlarmToken(ctx, []string{"a1"})
	require.NoError(t, err)
	require.True(t, states[0].ClearAnnounced())
}
