// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationEscalationReservation(t *testing.T) {
	api, replica, ctx := escalationPostgres(t)
	for _, scenario := range []string{"two_replicas", "severity_during_send", "severity_failed_first", "page_clock_during_send", "ownership_read_once", "ownership_read_persistent", "expiry_during_send", "acknowledge_during_send", "failed_dead_letter_then_later_tiers", "obsolete_policy"} {
		t.Run(scenario, func(t *testing.T) {
			tenant := fmt.Sprintf("esc-%d", time.Now().UnixNano())
			ctx := core.WithTenant(ctx, tenant)
			seedEscalatingPolicy(t, api, ctx)
			if scenario == "severity_during_send" || scenario == "severity_failed_first" {
				seedRoute(t, api, ctx, "p", false, model.SeverityAny, "smtp-1", model.ChannelTypeSMTP)
				seedRoute(t, api, ctx, "p", false, model.SeverityAny, "webhook-1", model.ChannelTypeWebhook)
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			raised := now.Add(-time.Hour)
			require.NoError(t, api.RecordNotification(ctx, "a", "key", "CRITICAL", raised, raised))
			state := func() *model.NotificationState {
				t.Helper()
				rows, err := api.NotificationStatesByAlarmToken(ctx, []string{"a"})
				require.NoError(t, err)
				require.Len(t, rows, 1)
				return rows[0]
			}
			expire := func() {
				t.Helper()
				c, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				require.NoError(t, api.RDB.DB(c).Model(&model.NotificationState{}).
					Where("alarm_token = ?", "a").UpdateColumn("pending_escalation_lease", raised).Error,
					"the send must release the connection and state row")
			}
			scheduler := func(api *model.Api, adapter ChannelAdapter) *EscalationScheduler {
				n := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: adapter})
				n.api, n.store, n.attempts = api, &fakeSecretStore{}, 1
				n.now = func() time.Time { return now }
				return &EscalationScheduler{Api: api, Notifier: n, defaultMax: 3}
			}
			run := func(s *EscalationScheduler) error { return s.serveTenant(ctx, tenant, nil).lastErr }
			sent := &fakeAdapter{}
			other := scheduler(replica, sent)
			if scenario == "ownership_read_once" || scenario == "ownership_read_persistent" {
				seedRoute(t, api, ctx, "p", false, "CRITICAL", "webhook-1", model.ChannelTypeWebhook)
				webhook := &fakeAdapter{}
				other.Notifier.adapters[model.ChannelTypeWebhook] = webhook
				checks := 0
				callback := stateDB(replica).Callback().Query()
				require.NoError(t, callback.Before("gorm:query").Register("test:ownership", func(tx *gorm.DB) {
					if sent.calls+webhook.calls > 0 && tx.Statement.Table == "notification_states" && len(tx.Statement.Selects) == 1 && tx.Statement.Selects[0] == "id" {
						checks++
						if checks == 1 || scenario == "ownership_read_persistent" {
							_ = tx.AddError(errors.New("ownership store unavailable"))
						}
					}
				}))
				t.Cleanup(func() { require.NoError(t, callback.Remove("test:ownership")) })
				err := other.Notifier.Escalate(ctx, state(), enabledPolicies(t, replica, ctx), now, 3)
				if scenario == "ownership_read_once" {
					require.Equal(t, []int{1, 1}, []int{sent.calls, webhook.calls}, "each sibling should get one adapter call")
					require.NoError(t, err)
					require.Equal(t, 1, state().EscalationLevel)
				} else {
					require.Zero(t, state().EscalationLevel, "an unattempted sibling must remain recoverable")
					require.True(t, state().HasPendingEscalation())
					require.Equal(t, 1, sent.calls+webhook.calls)
					require.ErrorContains(t, err, "ownership store unavailable")
				}
				require.GreaterOrEqual(t, checks, 2)
				return
			}
			if scenario == "severity_failed_first" {
				before := state()
				failing := &funcAdapter{}
				failing.fn = func(int) error {
					if failing.calls == 1 {
						require.NoError(t, replica.TouchSeverity(ctx, "a", "key", "MAJOR", raised, now))
						return errors.New("endpoint down")
					}
					return nil
				}
				first := scheduler(api, failing)
				first.Notifier.adapters[model.ChannelTypeWebhook] = failing
				require.NoError(t, run(first))
				row := state()
				require.Equal(t, 1, failing.calls, "the severity change must stop the sibling")
				require.Zero(t, row.EscalationLevel, "a tier that reached nobody must stay recoverable")
				require.True(t, row.HasPendingEscalation())
				require.EqualValues(t, 1, row.EscalationPending.Attempts.Int64)
				require.Equal(t, 1, row.NotifyCount)
				require.Equal(t, []any{before.LastNotifiedAt, before.LastEscalatedAt, before.EscalationBaseAt},
					[]any{row.LastNotifiedAt, row.LastEscalatedAt, row.EscalationBaseAt})

				expire()
				smtp, webhook := &msgRecorder{}, &msgRecorder{}
				other.Notifier.adapters = map[string]ChannelAdapter{model.ChannelTypeSMTP: smtp, model.ChannelTypeWebhook: webhook}
				require.NoError(t, run(other))
				for _, got := range []*msgRecorder{smtp, webhook} {
					require.Len(t, got.sent, 1)
					require.Equal(t, "MAJOR", got.sent[0].Alarm.Severity)
				}
				row = state()
				require.Equal(t, 1, row.EscalationLevel)
				require.Equal(t, 2, row.NotifyCount)
				require.False(t, row.HasPendingEscalation())
				return
			}
			if scenario == "failed_dead_letter_then_later_tiers" || scenario == "obsolete_policy" {
				first := scheduler(api, &funcAdapter{fn: func(int) error { panic("worker stopped") }})
				crash := func() {
					t.Helper()
					require.PanicsWithValue(t, "worker stopped", func() { _ = run(first) })
					expire()
				}
				if scenario == "obsolete_policy" {
					crash()
					require.NoError(t, api.RDB.DB(ctx).Model(&model.NotificationPolicy{}).
						Where("token = ?", "p").UpdateColumn("enabled", false).Error)
					require.NoError(t, run(other))
					require.False(t, state().HasPendingEscalation())
					require.Zero(t, sent.calls)
					return
				}
				for range 5 {
					crash()
				}
				dead := &deadRecorder{err: errors.New("broker unavailable")}
				other.Notifier.UseDeadLetters(deadletter.NewProducer(&core.Microservice{FunctionalArea: "notification-management"}).NewSink(dead))
				require.ErrorContains(t, run(other), "broker unavailable")
				require.Zero(t, state().EscalationLevel, "a failed letter cannot pass the tier")
				require.True(t, state().HasPendingEscalation())
				dead.err = nil
				expire()
				require.NoError(t, run(other))
				require.Len(t, dead.msgs, 1)
				require.Contains(t, string(dead.msgs[0].Value), "tier 1")
				require.Equal(t, 1, state().EscalationLevel, "a successful letter passes the tier")
				require.Equal(t, 1, state().NotifyCount)
				for tier := 2; tier <= 3; tier++ {
					now = now.Add(10 * time.Minute)
					require.NoError(t, run(other))
					require.Equal(t, tier, state().EscalationLevel)
				}
				require.Equal(t, 2, sent.calls)
				return
			}

			entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			release := sync.OnceFunc(func() { close(resume) })
			t.Cleanup(release)
			first := scheduler(api, &funcAdapter{fn: func(int) error { close(entered); <-resume; return nil }})
			first.Notifier.adapters[model.ChannelTypeWebhook] = sent
			go func() { done <- run(first) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("first replica never entered its adapter")
			}
			switch scenario {
			case "two_replicas":
				require.NoError(t, run(other))
				require.Zero(t, sent.calls)
				require.Zero(t, state().EscalationLevel, "the live owner has reserved the tier without passing it")
			case "severity_during_send":
				require.NoError(t, replica.TouchSeverity(ctx, "a", "key", "MAJOR", raised, now))
				require.NoError(t, run(other))
				require.Zero(t, sent.calls, "a severity change must not let a second replica send the live tier")
			case "page_clock_during_send":
				at := now.Add(time.Second)
				require.NoError(t, replica.RecordNotification(ctx, "a", "key", "CRITICAL", raised, at))
				require.EqualValues(t, 1, state().EscalationPending.Attempts.Int64)
			case "expiry_during_send":
				expire()
				other.Notifier.SuppressionLookup = suppressionFunc(func(context.Context, []string) (map[string]SuppressionStatus, error) {
					return nil, errors.New("suppression owner unavailable")
				})
				other.Notifier.adapters[model.ChannelTypeSMTP] = &funcAdapter{fn: func(int) error {
					release()
					require.NoError(t, <-done)
					require.Zero(t, state().EscalationLevel, "the expired sender must not settle the new owner's lease")
					sent.calls++
					return nil
				}}
				require.NoError(t, run(other))
				require.Equal(t, 1, sent.calls)
			case "acknowledge_during_send":
				c, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				require.NoError(t, api.MarkAcknowledged(c, "a", "key", "CRITICAL", raised, now),
					"acknowledgement must complete before the send returns")
			}
			release()
			if scenario != "expiry_during_send" {
				require.NoError(t, <-done)
			}
			row := state()
			require.False(t, row.HasPendingEscalation())
			if scenario == "acknowledge_during_send" {
				require.True(t, row.AcknowledgedAt.Valid)
				require.Zero(t, row.EscalationLevel)
				require.Equal(t, 1, row.NotifyCount)
			} else {
				require.Equal(t, 1, row.EscalationLevel)
				switch scenario {
				case "severity_during_send":
					require.Equal(t, "MAJOR", row.Severity)
					require.Zero(t, sent.calls, "the first owner must stop sending from a stale snapshot")
					require.Equal(t, 2, row.NotifyCount)
				case "page_clock_during_send":
					require.Equal(t, 3, row.NotifyCount)
					require.True(t, row.LastNotifiedAt.Time.Equal(now.Add(time.Second)))
					require.True(t, row.EscalationBaseAt.Time.Equal(now.Add(time.Second)))
				default:
					require.Equal(t, 2, row.NotifyCount)
				}
			}
		})
	}
}
