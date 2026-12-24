// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/storehold/holdtest"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const movedSMTP = `{"host":"new.example","from":"alerts@example"}`

type pairRecorder struct {
	t    *testing.T
	key  string
	sent []string
}

func (r *pairRecorder) Deliver(_ context.Context, ch *model.NotificationChannel, key string, _ []string, msg *RenderedNotification) error {
	if ch.Token == "smtp-1" {
		require.NotNil(r.t, ch.Config)
		require.JSONEq(r.t, movedSMTP, string(*ch.Config))
		require.True(r.t, key == r.key, "wrong credential at new address")
	} else {
		require.True(r.t, key == "")
	}
	r.sent = append(r.sent, ch.Token+"/"+msg.Alarm.EventType)
	return nil
}

func recordPairs(t *testing.T, n *PolicyNotifier) *pairRecorder {
	t.Helper()
	db := stateDB(n.api)
	require.NoError(t, secrets.NewSecretStoreSchema().Migrate(db))
	kek, err := secrets.NewInstanceKeyProvider(make([]byte, 32))
	require.NoError(t, err)
	n.api.Secrets = secrets.NewStore(db, kek)
	n.store = n.api
	r := &pairRecorder{t: t, key: rand.Text()}
	n.adapters[model.ChannelTypeSMTP] = r
	return r
}

// Edit after the policy preload has selected its channels. The notifier must
// still claim and settle the original work, using the real store at send time.
func moveSelected(t *testing.T, n *PolicyNotifier, ctx context.Context) *pairRecorder {
	t.Helper()
	r := recordPairs(t, n)
	_, err := n.api.UpdateNotificationChannel(ctx, "smtp-1", &model.NotificationChannelUpdateRequest{
		Config: dcgraphql.OptionalStringOf(`{"host":"old.example","from":"alerts@example"}`),
		Secret: dcgraphql.OptionalStringOf(rand.Text()),
	})
	require.NoError(t, err)
	db := stateDB(n.api)
	moved := false
	require.NoError(t, db.Callback().Query().After("gorm:preload").Register("test:move", func(q *gorm.DB) {
		if _, ok := q.Statement.Dest.(*[]*model.NotificationPolicy); !ok || moved {
			return
		}
		moved = true
		_, err := n.api.UpdateNotificationChannel(ctx, "smtp-1", &model.NotificationChannelUpdateRequest{
			Config: dcgraphql.OptionalStringOf(movedSMTP), Secret: dcgraphql.OptionalStringOf(r.key),
		})
		require.NoError(t, err)
	}))
	return r
}

func TestChannelMoveClaimedTier(t *testing.T) {
	n, _, api, ctx := pagedThenDue(t, namedAlarm())
	r := moveSelected(t, n, ctx)
	policies := enabledPolicies(t, api, ctx)
	state := mustOpen(t, api, ctx)
	for range 2 { // second replica sees the same due tier
		require.NoError(t, n.Escalate(ctx, state, policies, n.clock(), 1))
	}
	require.Equal(t, 1, mustOpen(t, api, ctx).EscalationLevel)
	require.Equal(t, []string{"smtp-1/RENOTIFIED"}, r.sent)
}

func TestChannelMoveBothTargets(t *testing.T) {
	n, _, ctx := clearHarness(t, true)
	seedRoute(t, n.api, ctx, "other", true, model.SeverityAny, "smtp-2", model.ChannelTypeSMTP)
	r := moveSelected(t, n, ctx)
	ack := &recordingAck{}
	newTestProcessor(n).dispatchOne(ctx, msgWith("instance1.acme.alarm-events", validEventBytes(t), 1, ack))
	require.Equal(t, 1, ack.acked)
	require.ElementsMatch(t, []string{"smtp-1/RAISED", "smtp-2/RAISED"}, r.sent)
	require.Len(t, mustOpen(t, n.api, ctx).PagedTargetSet(), 2)
}

func TestChannelMoveHeld(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "Europe/Berlin", quietSlots, "", &clock)
	holdOne(t, n, api, ctx, clock)
	r := moveSelected(t, n, ctx)
	clock = quietEnds
	require.NoError(t, n.ReleaseHeld(ctx, enabledPolicies(t, api, ctx), clock))
	require.Equal(t, []string{"smtp-1/RAISED"}, r.sent)
	require.Empty(t, heldRows(t, api, ctx))
	require.Len(t, mustOpen(t, api, ctx).PagedTargetSet(), 1)
}

func TestChannelMoveClear(t *testing.T) {
	n, _, ctx := clearHarness(t, true)
	ev := namedAlarm()
	require.NoError(t, n.Notify(ctx, ev))
	r := moveSelected(t, n, ctx)
	clear := cycleEvent(dmcontract.AlarmEventCleared, ev.RaisedTime, ev.RaisedTime.Add(time.Minute))
	for range 2 {
		require.NoError(t, n.Notify(ctx, clear))
	}
	require.Equal(t, []string{"smtp-1/CLEARED"}, r.sent)
}

func TestChannelPairReadFailure(t *testing.T) {
	for name, fault := range map[string]error{"timeout": context.DeadlineExceeded, "serialization": &pgconn.PgError{Code: "40001"}} {
		for _, table := range []string{"notification_channels", "secrets"} {
			t.Run(name+"/"+table, func(t *testing.T) {
				n, _, ctx := clearHarness(t, true)
				r := recordPairs(t, n)
				reads := 0
				require.NoError(t, stateDB(n.api).Callback().Query().Before("gorm:query").Register("test:fault", func(q *gorm.DB) {
					if _, ok := q.Statement.ConnPool.(gorm.TxCommitter); ok && q.Statement.Table == table {
						reads++
						q.AddError(fault)
					}
				}))
				dead, ledger := &deadRecorder{}, &memoryLedgerStore{}
				np := processorWithDeadLetters(n, dead)
				np.Hold = holdFor(&holdtest.Store{})
				n.Ledger = NewAttemptLedger(ledger, nil)
				ack := &recordingAck{}
				for i := 1; i <= messaging.MaxDeliver; i++ {
					np.dispatchOne(ctx, msgWith("instance1.acme.alarm-events", validEventBytes(t), i, ack))
					if i < messaging.MaxDeliver {
						require.Zero(t, ack.acked)
						require.Empty(t, dead.msgs)
					}
				}
				n.Ledger.Wait(ctx)
				require.Equal(t, messaging.MaxDeliver, reads)
				require.Empty(t, r.sent)
				require.Equal(t, 1, ack.acked)
				require.Len(t, dead.msgs, 1)
				rows := ledger.snapshot()
				require.Len(t, rows, reads)
				for _, row := range rows {
					require.Equal(t, model.AttemptStatusNotAttempted, row.Status)
					require.Equal(t, model.AttemptErrorSecretUnavailable, row.ErrorCode.String)
				}
			})
		}
	}
}

// A stale selection must never revive a disabled or deleted channel.
func TestChannelPairUnavailable(t *testing.T) {
	for _, change := range []string{"disabled", "deleted"} {
		t.Run(change, func(t *testing.T) {
			n, _, ctx := clearHarness(t, true)
			r := recordPairs(t, n)
			planned := enabledPolicies(t, n.api, ctx)[0].Rules[0].Channel
			db := stateDB(n.api).WithContext(ctx)
			if change == "disabled" {
				_, err := n.api.UpdateNotificationChannel(ctx, planned.Token, &model.NotificationChannelUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(false)})
				require.NoError(t, err)
			} else {
				require.NoError(t, db.Unscoped().Delete(&model.NotificationChannel{}, planned.ID).Error)
			}
			tally := n.deliverAll(ctx, []delivery{{channel: planned}}, &RenderedNotification{}, "a1", model.AttemptTriggerAlarm)
			require.Zero(t, tally.retryable())
			require.Empty(t, r.sent)
		})
	}
}
