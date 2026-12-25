// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// funcAdapter delivers by calling fn, so a test can act in the middle of a send.
type funcAdapter struct {
	calls int
	fn    func(call int) error
}

func (f *funcAdapter) Deliver(_ context.Context, _ *model.NotificationChannel, _ string, _ []string, _ *RenderedNotification) error {
	f.calls++
	return f.fn(f.calls)
}

// holdOne dispatches one MAJOR raise inside quiet hours and checks it was held.
func holdOne(t *testing.T, n *PolicyNotifier, api *model.Api, ctx context.Context, at time.Time) {
	t.Helper()
	if err := n.dispatch(ctx, eventAt(dmcontract.AlarmEventRaised, "MAJOR", at)); err != nil {
		t.Fatal(err)
	}
	if held := heldRows(t, api, ctx); len(held) != 1 {
		t.Fatalf("held %d notification(s), want 1", len(held))
	}
}

// 🔴 A held notification is the ONLY page about its alarm. A sender that dies between
// taking it and sending it (a rolling deploy as the night's backlog releases) must leave it
// to be sent again, not take it with it.
func TestAReleaseWhoseSenderDiesIsSentLater(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)

	dies := &funcAdapter{fn: func(int) error { panic("the pod is gone") }}
	n.adapters[model.ChannelTypeSMTP] = dies
	clock = quietEnds
	func() {
		defer func() { _ = recover() }()
		_ = n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), quietEnds)
	}()
	if dies.calls != 1 {
		t.Fatalf("the dying sender was called %d time(s), want 1", dies.calls)
	}

	// Another replica, after the dead one's lease has run out.
	works := &fakeAdapter{}
	n.adapters[model.ChannelTypeSMTP] = works
	later := quietEnds.Add(n.releaseLease() + time.Second)
	clock = later
	if err := n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), later); err != nil {
		t.Fatal(err)
	}
	if works.calls != 1 {
		t.Fatalf("the page whose sender died was sent %d time(s) afterwards, want 1", works.calls)
	}
	if held := heldRows(t, api, ctx); len(held) != 0 {
		t.Fatalf("%d row(s) left after the release", len(held))
	}
}

// While one replica is sending a release, another replica's pass must not send it too.
func TestAReleaseInFlightIsNotSentByAnotherReplica(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	clock = quietEnds

	other := &funcAdapter{fn: func(int) error { return nil }}
	replica2 := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: other})
	replica2.api, replica2.store, replica2.now = api, &fakeSecretStore{}, n.now

	first := &funcAdapter{fn: func(call int) error {
		// Mid-send: the other replica's pass runs, a little later.
		if err := replica2.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), quietEnds.Add(30*time.Second)); err != nil {
			t.Errorf("replica 2: %v", err)
		}
		return nil
	}}
	n.adapters[model.ChannelTypeSMTP] = first
	if err := n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), quietEnds); err != nil {
		t.Fatal(err)
	}
	if first.calls != 1 || other.calls != 0 {
		t.Fatalf("pages: replica 1 = %d, replica 2 = %d; want 1 and 0", first.calls, other.calls)
	}
}

func TestHeldReleaseCannotSettleSuccessorLease(t *testing.T) {
	for _, outcome := range []string{"sent", "refused", "retry", "exhausted", "skipped"} {
		t.Run(outcome, func(t *testing.T) {
			clock := insideQuiet
			a, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
			holdOne(t, a, api, ctx, clock)
			clock = quietEnds
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			policies := enabledPolicies(t, api, ctx)
			a.attempts = 1
			sendA := &funcAdapter{fn: func(int) error {
				switch outcome {
				case "retry", "exhausted":
					return context.DeadlineExceeded
				case "refused":
					return egress.ErrBlocked
				}
				return nil
			}}
			a.adapters[model.ChannelTypeSMTP] = sendA
			if outcome == "exhausted" {
				require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationDeferral{}).
					Where("alarm_token = ?", "a1").Update("attempts", maxReleaseAttempts-1).Error)
			}
			later := clock.Add(a.releaseLease() + time.Second)
			paused, resumeA := make(chan struct{}), make(chan struct{})
			doneA := make(chan error, 1)
			wait := func(ch <-chan struct{}) {
				select {
				case <-ch:
				case <-ctx.Done():
				}
			}
			sendB := &funcAdapter{fn: func(call int) error {
				require.Equal(t, 1, call)
				successor := heldRows(t, api, ctx)
				require.Len(t, successor, 1)
				close(resumeA)
				<-doneA
				require.Equal(t, successor, heldRows(t, api, ctx), "A changed B's row")
				return nil
			}}
			b := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: sendB})
			b.api, b.store, b.now = api, a.store, func() time.Time { return later }
			type workerA struct{}
			aCtx := context.WithValue(ctx, workerA{}, true)
			if outcome == "skipped" {
				aCtx = context.WithValue(aCtx, tenantPassKey{}, &tenantPass{deadline: time.Now().Add(time.Minute),
					timedOut: map[uint]bool{policies[0].Rules[0].ChannelId: true}})
			}
			require.NoError(t, stateDB(api).Callback().Update().After("gorm:commit_or_rollback_transaction").
				Register("test:pause-lease-owner", func(tx *gorm.DB) {
					if tx.Statement.Context.Value(workerA{}) == true && tx.Statement.Schema != nil &&
						tx.Statement.Schema.Name == "NotificationDeferral" && tx.RowsAffected == 1 {
						select {
						case <-paused: // settlement itself may also update the row
						default:
							close(paused)
							wait(resumeA)
						}
					}
				}))
			go func() { doneA <- a.ReleaseHeld(aCtx, policies, clock) }()
			wait(paused)
			require.NoError(t, ctx.Err(), "A never acquired its lease")
			require.NoError(t, b.ReleaseHeld(ctx, policies, later))
			require.Equal(t, 1, sendB.calls, "B never took over")
			require.NoError(t, b.ReleaseHeld(ctx, policies, later.Add(time.Hour)))
			require.Equal(t, 1, sendB.calls, "the page can be sent only once more")
		})
	}
}

// The alarm clears while its held page is being sent, which deletes the held row under the sender.
// The page went out, so it is still recorded: the clear that follows it depends on that record.
func TestAPageReleasedDuringAClearIsStillRecorded(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	clock = quietEnds
	page := &funcAdapter{fn: func(call int) error {
		if call == 1 {
			require.NoError(t, n.Notify(ctx, cycleEvent(dmcontract.AlarmEventCleared, insideQuiet, quietEnds)))
			require.Empty(t, heldRows(t, api, ctx), "the clear resolves what is held")
		}
		return nil
	}}
	n.adapters[model.ChannelTypeSMTP] = page
	require.NoError(t, n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), quietEnds))
	require.Equal(t, 1, page.calls)
	rows, err := api.NotificationStatesByAlarmToken(ctx, []string{"a1"})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, 1, rows[0].NotifyCount, "a page went out and nothing recorded it")
	require.Len(t, rows[0].PagedTargetSet(), 1)
}

func TestPolicyEditDoesNotBreakInFlightReleaseLease(t *testing.T) {
	for _, edit := range []string{"remove quiet hours", "enabled true"} {
		t.Run(edit, func(t *testing.T) {
			clock := insideQuiet
			n, api, other, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
			holdOne(t, n, api, ctx, clock)
			// Policy edits use wall time. Run both passes after it, outside quiet hours.
			clock = time.Now().UTC().Add(24 * time.Hour).Truncate(24 * time.Hour).Add(12 * time.Hour)
			if clock.Before(quietEnds) {
				clock = quietEnds
			}
			replica := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: other})
			replica.api, replica.store, replica.now = api, n.store, n.now
			first := &funcAdapter{fn: func(int) error {
				req := &model.NotificationPolicyUpdateRequest{}
				if edit == "remove quiet hours" {
					req.QuietHoursTimezone.Set, req.QuietHoursSlots.Set = true, true
				} else {
					on := true
					req.Enabled.Set, req.Enabled.Value = true, &on
				}
				_, err := api.UpdateNotificationPolicy(ctx, "p1", req, nil)
				require.NoError(t, err)
				require.NoError(t, replica.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), clock.Add(time.Second)))
				return nil
			}}
			n.adapters[model.ChannelTypeSMTP] = first
			require.NoError(t, n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), clock))
			require.Equal(t, 1, first.calls)
			require.Zero(t, other.calls, "another replica sent the leased notification")
			require.Empty(t, heldRows(t, api, ctx))
		})
	}
}

// An alarm token outlives a clear. A SECOND cycle cleared (or acknowledged) while held must
// be dropped like the first, though the cycle's only page so far is the held one and the
// state never recorded it.
func TestASecondCycleResolvedWhileHeldIsNotPaged(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind dmcontract.AlarmEventType
	}{
		{"cleared", dmcontract.AlarmEventCleared},
		{"acknowledged", dmcontract.AlarmEventAcknowledged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := insideQuiet
			n, api, fa, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
			// Cycle 1 (raised two hours before), resolved an hour before.
			first := eventAt(tc.kind, "MAJOR", clock.Add(-time.Hour))
			first.RaisedTime = clock.Add(-2 * time.Hour)
			if err := n.Notify(ctx, first); err != nil {
				t.Fatal(err)
			}
			// Cycle 2 (raised at clock) is held, then resolved too.
			holdOne(t, n, api, ctx, clock)
			second := eventAt(tc.kind, "MAJOR", clock.Add(10*time.Minute))
			second.RaisedTime = clock
			if err := n.Notify(ctx, second); err != nil {
				t.Fatal(err)
			}
			if err := n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), quietEnds); err != nil {
				t.Fatal(err)
			}
			if fa.calls != 0 {
				t.Fatalf("paged about a second cycle %s while held: calls = %d", tc.name, fa.calls)
			}
			if got := testutil.ToFloat64(n.quiet.WithLabelValues(quietDroppedResolved)); got != 1 {
				t.Fatalf("dropped_resolved = %v, want 1", got)
			}
		})
	}
}

// A resolution only answers what was held BEFORE it: a later cycle's held page stays.
func TestAResolutionDoesNotDropALaterCyclesHeldPage(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	// A clear that occurred BEFORE the held raise, delivered late (the pool is unordered).
	if err := n.Notify(ctx, eventAt(dmcontract.AlarmEventCleared, "MAJOR", clock.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	if held := heldRows(t, api, ctx); len(held) != 1 {
		t.Fatalf("an earlier clear dropped a later held raise: held = %d", len(held))
	}
}

// When quiet hours end and the alarm pages afresh before the scheduler's next pass, the
// held page is answered: no second page about the older event, and the escalation state
// keeps the newer severity.
func TestAFreshPageSupersedesWhatWasHeld(t *testing.T) {
	clock := insideQuiet
	n, api, fa, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)

	clock = quietEnds.Add(5 * time.Second)
	if err := n.dispatch(ctx, eventAt(dmcontract.AlarmEventEscalated, "CRITICAL", clock)); err != nil {
		t.Fatal(err)
	}
	if fa.calls != 1 {
		t.Fatalf("the fresh escalation paged %d time(s), want 1", fa.calls)
	}
	clock = quietEnds.Add(time.Minute)
	if err := n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), clock); err != nil {
		t.Fatal(err)
	}
	if fa.calls != 1 {
		t.Fatalf("the older held page went out after the fresh one: calls = %d", fa.calls)
	}
	states, _ := api.NotificationStatesByAlarmToken(ctx, []string{"a1"})
	if len(states) != 1 || states[0].Severity != "CRITICAL" {
		t.Fatalf("state = %+v, want severity CRITICAL", states)
	}
	if got := testutil.ToFloat64(n.quiet.WithLabelValues(quietSuperseded)); got != 1 {
		t.Fatalf("superseded = %v, want 1", got)
	}
}

// A failed release waits longer each time, rather than spending its attempts on five
// consecutive scheduler ticks.
func TestAFailedReleaseBacksOff(t *testing.T) {
	clock := insideQuiet
	n, api, fa, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	fa.failTimes = 1 << 30
	n.attempts = 1
	holdOne(t, n, api, ctx, clock)
	clock = quietEnds
	if err := n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), quietEnds); err == nil {
		t.Fatal("a release that reached nobody reported success")
	}
	held := heldRows(t, api, ctx)
	if len(held) != 1 || !held[0].ReleaseAt.Equal(quietEnds.Add(time.Minute)) || held[0].Attempts != 1 {
		t.Fatalf("held = %+v, want one row due a minute later with attempts 1", held)
	}
	clock = quietEnds.Add(time.Minute)
	_ = n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), clock)
	held = heldRows(t, api, ctx)
	if len(held) != 1 || !held[0].ReleaseAt.Equal(clock.Add(2*time.Minute)) {
		t.Fatalf("held = %+v, want the second retry two minutes later", held)
	}
}

// The last failed release is DEAD-LETTERED, like an ordinary alarm that reached nobody: a
// counter alone is not a record of a page that was never sent.
func TestAnExhaustedReleaseIsDeadLettered(t *testing.T) {
	clock := insideQuiet
	n, api, fa, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	fa.failTimes = 1 << 30
	n.attempts = 1
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "notification-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	dead := &deadRecorder{}
	n.UseDeadLetters(deadletter.NewProducer(ms).NewSink(dead))
	holdOne(t, n, api, ctx, clock)

	at := quietEnds
	for pass := 1; pass <= maxReleaseAttempts; pass++ {
		clock = at
		_ = n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), at)
		if pass < maxReleaseAttempts && len(dead.msgs) != 0 {
			t.Fatalf("pass %d dead-lettered before the attempts ran out", pass)
		}
		at = at.Add(releaseRetryDelay(pass))
	}
	if len(dead.msgs) != 1 {
		t.Fatalf("dead letters = %d, want 1", len(dead.msgs))
	}
	if dead.tenants[0] == "" {
		t.Fatal("the dead letter was written without the tenant")
	}
	var env deadletter.Envelope
	if err := json.Unmarshal(dead.msgs[0].Value, &env); err != nil {
		t.Fatal(err)
	}
	if env.Reference != "a1" || env.Reason != deadletter.ReasonExhausted || env.Kind != deadletter.KindNotification {
		t.Fatalf("dead letter = %+v", env)
	}
	if len(heldRows(t, api, ctx)) != 0 {
		t.Fatal("the exhausted row is still held")
	}
}

// A newer rename can finish while an older held page is being delivered.
func TestAHeldReleaseDoesNotRegressANewerSource(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	event := eventAt(dmcontract.AlarmEventRaised, "MAJOR", clock)
	event.DeviceName = "Old"
	if err := n.dispatch(ctx, event); err != nil {
		t.Fatal(err)
	}
	newer := event.OccurredTime.Add(time.Minute)
	n.adapters[model.ChannelTypeSMTP] = &funcAdapter{fn: func(int) error {
		_, err := api.RecordPagedFrom(ctx, event.AlarmToken, event.AlarmKey, event.Severity,
			event.RaisedTime, newer, nil, model.AlarmSource{DeviceName: "New"}, newer, clock)
		return err
	}}
	clock = quietEnds
	if err := n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), clock); err != nil {
		t.Fatal(err)
	}
	states, err := api.NotificationStatesByAlarmToken(ctx, []string{event.AlarmToken})
	if err != nil || len(states) != 1 {
		t.Fatalf("states = %v, %v", states, err)
	}
	row := states[0]
	if row.Source().DeviceName != "New" || !row.SourceAt.Valid || !row.SourceAt.Time.Equal(newer) || !row.LastNotifiedAt.Time.Equal(clock) {
		t.Fatalf("released source state = %+v", row)
	}
	if len(heldRows(t, api, ctx)) != 0 {
		t.Fatal("released page is still held")
	}
}
