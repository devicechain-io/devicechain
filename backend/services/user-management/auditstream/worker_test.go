// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func delivery(t *testing.T, ctx context.Context, m Manager, d Destination) Worker {
	t.Helper()
	d.IncludeActors = true
	_, err := m.Bind(ctx, 0, d)
	require.NoError(t, err)
	db := m.DB.WithContext(ctx)
	require.NoError(t, db.Migrator().CreateTable(&rdb.AuditEvent{}))
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET tested_revision = revision, started_at = CURRENT_TIMESTAMP").Error)
	return Worker{Manager: m, Incarnation: "fixture"}
}

func queued(t *testing.T) (context.Context, Worker, *time.Time) {
	t.Helper()
	ctx, m, d := streamManager(t)
	w := delivery(t, ctx, m, d)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w.clock = func() time.Time { return now }
	admit(t, w.DB.WithContext(ctx), 2)
	return ctx, w, &now
}

func admit(t *testing.T, db *gorm.DB, id uint) {
	t.Helper()
	require.NoError(t, db.Create(&rdb.AuditEvent{ID: id, TenantId: "green", Category: rdb.AuditCategoryMutation,
		Operation: "update", Actor: "before@example.invalid", OccurredTime: time.Now()}).Error)
	require.NoError(t, db.Exec("INSERT INTO audit_stream_pending (event_id, admitted_at) VALUES (?, CURRENT_TIMESTAMP)", id).Error)
}

func take(t *testing.T, ctx context.Context, w Worker) *attempt {
	t.Helper()
	a, err := w.claim(w.DB.WithContext(ctx))
	require.NoError(t, err)
	require.NotNil(t, a)
	return a
}

func pending(t *testing.T, db *gorm.DB, sequence int64, ids ...uint) {
	t.Helper()
	var got []uint
	require.NoError(t, db.Raw("SELECT event_id FROM audit_stream_pending ORDER BY event_id").Scan(&got).Error)
	require.ElementsMatch(t, ids, got)
	var seq int64
	require.NoError(t, db.Raw("SELECT sequence FROM audit_stream_state").Row().Scan(&seq))
	require.Equal(t, sequence, seq)
}

func TestLateLowID(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	a := take(t, ctx, w)
	require.NoError(t, w.finish(db, a, nil))
	admit(t, db, 1)
	late := take(t, ctx, w)
	require.Equal(t, []uint{1}, late.IDs)
	require.NoError(t, w.finish(db, late, nil))
	pending(t, db, 2)
}

func TestExpiredOwnerCannotSettle(t *testing.T) {
	ctx, w, now := queued(t)
	db := w.DB.WithContext(ctx)
	old := take(t, ctx, w)
	replica := w
	other, err := replica.claim(db)
	require.NoError(t, err)
	require.Nil(t, other)
	*now = now.Add(time.Minute)
	require.ErrorIs(t, w.finish(db, old, nil), ErrStale)
	next := take(t, ctx, replica)
	require.Equal(t, old.IDs, next.IDs)
	require.NotEqual(t, old.fence, next.fence)
	require.ErrorIs(t, w.finish(db, old, nil), ErrStale)
	pending(t, db, 0, 2)
	require.NoError(t, replica.finish(db, next, nil))
	pending(t, db, 1)
}

func TestObsoleteReply(t *testing.T) {
	for name, edit := range map[string]string{
		"pause":    "stopped_at = CURRENT_TIMESTAMP, generation = generation + 1",
		"rotation": "revision = revision + 1, tested_revision = NULL, generation = generation + 1",
		"receiver": "destination = NULL, revision = revision + 1, tested_revision = revision + 1",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, w, _ := queued(t)
			db := w.DB.WithContext(ctx)
			a := take(t, ctx, w)
			require.NoError(t, db.Exec("UPDATE audit_stream_state SET "+edit).Error)
			require.ErrorIs(t, w.transmit(ctx, a), ErrStale)
			require.ErrorIs(t, w.finish(db, a, nil), ErrStale)
			pending(t, db, 0, 2)
		})
	}
}

func TestLostReplyThenPurge(t *testing.T) {
	ctx, w, now := queued(t)
	db := w.DB.WithContext(ctx)
	var ids []string
	w.send = func(_ context.Context, _ Destination, keys []string, id string, body []byte) error {
		require.Len(t, keys, 1)
		ids = append(ids, id)
		if len(ids) == 1 {
			require.Contains(t, string(body), "before@example.invalid")
			return ErrUnconfirmed
		}
		require.NotContains(t, string(body), "green")
		require.NotContains(t, string(body), "before@example.invalid")
		require.Contains(t, string(body), `"tenant":null`)
		return nil
	}
	require.ErrorIs(t, w.deliver(ctx, take(t, ctx, w)), ErrUnconfirmed)
	var retry time.Time
	require.NoError(t, db.Raw("SELECT retry_at FROM audit_stream_state").Row().Scan(&retry))
	require.True(t, retry.After(*now) && retry.Sub(*now) <= 5*time.Minute)
	blocked, err := w.claim(db)
	require.NoError(t, err)
	require.Nil(t, blocked)
	plan := &tenantpurge.Plan{Entries: []tenantpurge.Entry{{
		Table: tenantpurge.Table{Schema: "main", Name: "audit_events"}, Class: tenantpurge.ClassRedacted,
		Column: "tenant_id", Redact: []string{"actor", "entity_label", "on_behalf_of"},
	}}}
	_, err = tenantpurge.Sweep(ctx, w.DB, plan, "green", *now, nil)
	require.NoError(t, err)
	admit(t, db, 1)
	*now = retry
	require.NoError(t, w.deliver(ctx, take(t, ctx, w)))
	require.Equal(t, []string{"fixture-0", "fixture-0"}, ids)
	pending(t, db, 1, 1)
}

func TestCrashBeforeSettlement(t *testing.T) {
	ctx, w, now := queued(t)
	var sent []string
	w.send = func(_ context.Context, _ Destination, _ []string, id string, _ []byte) error {
		sent = append(sent, id)
		return nil
	}
	require.NoError(t, w.transmit(ctx, take(t, ctx, w)))
	*now = now.Add(time.Minute)
	require.NoError(t, w.deliver(ctx, take(t, ctx, w)))
	require.Equal(t, []string{"fixture-0", "fixture-0"}, sent)
	pending(t, w.DB.WithContext(ctx), 1)
}

func TestWireLimits(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	require.NoError(t, db.Exec("UPDATE audit_events SET actor = ?", strings.Repeat("x", maxBytes-512)).Error)
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET stopped_at = CURRENT_TIMESTAMP").Error)
	admit(t, db, 3)
	admit(t, db, 4)
	a := take(t, ctx, w)
	require.Equal(t, []uint{2, 3}, a.IDs)
	require.NoError(t, w.finish(db, a, nil))
	pending(t, db, 1, 4)
	require.NoError(t, db.Exec("UPDATE audit_events SET actor = ?", strings.Repeat("x", maxBytes)).Error)
	_, err := w.claim(db)
	require.ErrorIs(t, err, ErrBatch)
	pending(t, db, 1, 4)
	require.True(t, retryAt(w.now(), 60).Sub(w.now()) <= 5*time.Minute)
}
