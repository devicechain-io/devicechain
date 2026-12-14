// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

// cycleEvent builds one transition for alarm "a1" in the cycle that began at raised.
func cycleEvent(et dmcontract.AlarmEventType, raised, occurred time.Time) *dmcontract.AlarmStateChangeEvent {
	return &dmcontract.AlarmStateChangeEvent{
		EventType: et, AlarmToken: "a1", AlarmKey: "k", Severity: "CRITICAL", State: "ACTIVE",
		RaisedTime: raised, OccurredTime: occurred,
	}
}

// seedEscalatingPolicy stores an enabled SMTP channel and an escalating CRITICAL policy
// for the tenant, so Notify's own policy load finds them.
func seedEscalatingPolicy(t *testing.T, api *model.Api, ctx context.Context) {
	t.Helper()
	db := stateDB(api).WithContext(ctx)
	channel := enabledChannel("smtp-1", model.ChannelTypeSMTP)
	if err := db.Create(channel).Error; err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	p := escalatingPolicy("p", 300, 0)
	if err := db.Create(p).Error; err != nil {
		t.Fatalf("seed policy: %v", err)
	}
	r := rule("CRITICAL", nil, "ops@x.com")
	r.PolicyId, r.ChannelId = p.ID, channel.ID
	if err := db.Create(&r).Error; err != nil {
		t.Fatalf("seed rule: %v", err)
	}
}

// TestASecondCycleOfTheSameAlarmEscalates is the end-to-end case, every transition through
// Notify. device-management REUSES an alarm's token when it re-raises (same row, back to
// ACTIVE, acknowledgement reset), so the notification state of cycle two is the row cycle
// one left behind. Cycle one was acknowledged and cleared; cycle two is paged and nobody
// acknowledges it — so the scheduler must escalate it, and cycle one's acknowledgement,
// redelivered late by the unordered consumer, must not silence it.
func TestASecondCycleOfTheSameAlarmEscalates(t *testing.T) {
	api := fencedApi(t)
	ctx := tenantScoped()
	seedEscalatingPolicy(t, api, ctx)
	now := time.Now().UTC()

	fa := &fakeAdapter{}
	n := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: fa})
	n.api = api
	n.store = &fakeSecretStore{}
	clock := now
	n.now = func() time.Time { return clock }
	notify := func(e *dmcontract.AlarmStateChangeEvent) {
		t.Helper()
		if err := n.Notify(ctx, e); err != nil {
			t.Fatalf("%s: %v", e.EventType, err)
		}
	}

	// Cycle one: paged, acknowledged, cleared. Its RAISED carries nanoseconds, as
	// device-management's in-memory row does; the later events carry the microseconds
	// its database hands back.
	c1 := now.Add(-2 * time.Hour).Add(123 * time.Nanosecond)
	c1db := c1.Truncate(time.Microsecond)
	clock = c1
	notify(cycleEvent(dmcontract.AlarmEventRaised, c1, c1))
	notify(cycleEvent(dmcontract.AlarmEventAcknowledged, c1db, c1.Add(time.Minute)))
	notify(cycleEvent(dmcontract.AlarmEventCleared, c1db, c1.Add(10*time.Minute)))
	if fa.calls != 1 {
		t.Fatalf("cycle one paged %d time(s), want 1", fa.calls)
	}

	// Cycle two: re-raised on the same token and paged twenty minutes ago.
	c2 := now.Add(-20 * time.Minute)
	clock = c2
	notify(cycleEvent(dmcontract.AlarmEventRaised, c2, c2))
	if fa.calls != 2 {
		t.Fatalf("cycle two's RAISED paged %d time(s) in all, want 2", fa.calls)
	}
	// Cycle one's acknowledgement and clear, redelivered after cycle two began.
	notify(cycleEvent(dmcontract.AlarmEventAcknowledged, c1db, c1.Add(time.Minute)))
	notify(cycleEvent(dmcontract.AlarmEventCleared, c1db, c1.Add(10*time.Minute)))

	open, err := api.OpenNotificationStates(ctx)
	if err != nil {
		t.Fatalf("open states: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("cycle two is open and unacknowledged, so it is an escalation candidate; "+
			"got %d candidates", len(open))
	}
	policies, err := api.EnabledNotificationPolicies(ctx)
	if err != nil {
		t.Fatalf("policies: %v", err)
	}
	if err := n.Escalate(ctx, open[0], policies, now, 5); err != nil {
		t.Fatalf("escalate: %v", err)
	}
	if fa.calls != 3 {
		t.Fatalf("cycle two's escalation: %d page(s) in all, want 3", fa.calls)
	}

	// And cycle two's own acknowledgement still stops it.
	notify(cycleEvent(dmcontract.AlarmEventAcknowledged, c2, c2.Add(25*time.Minute)))
	if open, err = api.OpenNotificationStates(ctx); err != nil || len(open) != 0 {
		t.Fatalf("cycle two acknowledged must leave no candidate; got %d (err %v)", len(open), err)
	}
}

func TestStaleDeescalationCannotChangeNewCycleSeverity(t *testing.T) {
	api, ctx := fencedApi(t), tenantScoped()
	seedEscalatingPolicy(t, api, ctx)
	n, smtp, _ := twoChannelNotifier(t, api)
	first := time.Now().UTC().Truncate(time.Microsecond)
	second := first.Add(time.Hour)
	clock := first
	n.now = func() time.Time { return clock }

	require.NoError(t, n.Notify(ctx, cycleEvent(dmcontract.AlarmEventRaised, first, first)))
	require.NoError(t, n.Notify(ctx, cycleEvent(dmcontract.AlarmEventCleared, first, first.Add(2*time.Minute))))
	clock = second
	require.NoError(t, n.Notify(ctx, cycleEvent(dmcontract.AlarmEventRaised, second, second)))
	require.Len(t, smtp.sent, 2)

	down := cycleEvent(dmcontract.AlarmEventDeescalated, first, first.Add(time.Minute))
	down.Severity = "MINOR"
	require.NoError(t, n.Notify(ctx, down))
	open, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, open, 1)
	require.True(t, open[0].CycleRaisedAt.Valid && open[0].CycleRaisedAt.Time.Equal(second))
	if open[0].Severity != "CRITICAL" {
		t.Errorf("late de-escalation changed cycle two's severity to %s", open[0].Severity)
	}

	clock = second.Add(6 * time.Minute)
	require.NoError(t, n.Escalate(ctx, open[0], enabledPolicies(t, api, ctx), clock, 5))
	require.Equal(t, []string{"RAISED", "RAISED", "RENOTIFIED"}, smtp.types())
	require.Equal(t, "CRITICAL", smtp.sent[2].Alarm.Severity)
}
