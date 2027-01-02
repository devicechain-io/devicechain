// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

const paused = "UPDATE audit_stream_state SET stopped_at = CURRENT_TIMESTAMP, generation = generation + 1, lease_until = NULL"

func TestPauseDuringRequest(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	w.send = func(context.Context, Destination, []string, string, []byte) error {
		require.NoError(t, db.Exec(paused).Error)
		return nil
	}
	require.ErrorIs(t, w.deliver(ctx, take(t, ctx, w)), ErrStale)
	pending(t, db, 0, 2)
	next, err := w.claim(db)
	require.NoError(t, err)
	require.Nil(t, next)
}

func TestRestartKeepsPause(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	before := take(t, ctx, w)
	require.NoError(t, db.Exec(paused).Error)
	require.NoError(t, schema.PrepareAuditDelivery(db))
	restarted := Worker{Manager: w.Manager, clock: w.clock}
	next, err := restarted.claim(db)
	require.NoError(t, err)
	require.Nil(t, next)
	require.ErrorIs(t, w.finish(db, before, nil), ErrStale)
	pending(t, db, 0, 2)
}

func TestResumeKeepsIncarnation(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	old := take(t, ctx, w)
	require.NoError(t, db.Exec(paused).Error)
	require.ErrorIs(t, beginInterval(db, 1, true), ErrStale)
	require.ErrorIs(t, beginInterval(db, 2, false), ErrStale)
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET tested_revision = NULL").Error)
	require.ErrorIs(t, beginInterval(db, 1, false), ErrStale)
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET tested_revision = revision").Error)
	require.NoError(t, beginInterval(db, 1, false))
	next := take(t, ctx, w)
	require.Equal(t, old.Incarnation, next.Incarnation)
	require.Equal(t, old.IDs, next.IDs)
	require.ErrorIs(t, w.finish(db, old, nil), ErrStale)
	require.NoError(t, w.finish(db, next, nil))
	pending(t, db, 1)
}

func TestDiscardFencesReply(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	a := take(t, ctx, w)
	require.Error(t, w.Discard(ctx, a.generation, "DISCARD 1"))
	require.NoError(t, db.Exec(paused).Error)
	generation := a.generation + 1
	require.Error(t, w.Discard(ctx, generation, "DISCARD 2"))
	pending(t, db, 0, 2)
	require.NoError(t, w.Discard(ctx, generation, "DISCARD 1"))
	require.ErrorIs(t, w.finish(db, a, nil), ErrStale)
	require.ErrorIs(t, w.finish(db, a, ErrTimeout), ErrStale)
	pending(t, db, 1)
	var row rdb.AuditEvent
	require.NoError(t, db.Where("operation = ?", "audit_stream_discard").Take(&row).Error)
	require.EqualValues(t, 1, row.RowsAffected)
	var fence int64
	require.NoError(t, db.Raw("SELECT generation FROM audit_stream_state WHERE batch_ids IS NULL AND failures = 0").Row().Scan(&fence))
	require.Greater(t, fence, generation)
}

func TestRestoreReleasesSelection(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	require.NoError(t, db.Exec("UPDATE audit_stream_state SET sequence = 9").Error)
	old := take(t, ctx, w)
	require.Error(t, w.ResetIncarnation(ctx, old.generation, "RESET fixture"))
	require.NoError(t, db.Exec(paused).Error)
	require.Error(t, w.ResetIncarnation(ctx, old.generation+1, "RESET other"))
	require.NoError(t, w.ResetIncarnation(ctx, old.generation+1, "RESET fixture"))
	pending(t, db, 0, 2)
	admit(t, db, 1)
	require.NoError(t, beginInterval(db, 1, false))
	a := take(t, ctx, w)
	require.NotEmpty(t, a.Incarnation)
	require.NotEqual(t, old.Incarnation, a.Incarnation)
	require.Equal(t, []uint{1, 2}, a.IDs)
}

func TestAuditStreamCoverage(t *testing.T) {
	ctx, w, _ := queued(t)
	db := w.DB.WithContext(ctx)
	for i := range 55 {
		start := time.Unix(int64(i), 0).UTC()
		require.NoError(t, db.Exec("INSERT INTO audit_stream_coverage (generation, started_at, stopped_at, reason) VALUES (?, ?, ?, 'pause')", i, start, start).Error)
	}
	s, err := w.Status(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, s.Pending)
	require.NotNil(t, s.OldestSeconds)
	require.Len(t, s.Coverage, 50)
	require.Nil(t, s.Coverage[0].StoppedAt)
	require.Contains(t, s.Coverage[1].StartedAt, "00:00:54")
	require.Contains(t, s.Coverage[49].StartedAt, "00:00:06")
}

func TestDeliveryHealth(t *testing.T) {
	ctx, w, now := queued(t)
	db := w.DB.WithContext(ctx)
	require.NoError(t, w.finish(db, take(t, ctx, w), errors.New("fixture private reply")))
	var class string
	require.NoError(t, db.Raw("SELECT last_failure FROM audit_stream_state WHERE failures = 1").Row().Scan(&class))
	require.Equal(t, ErrUnconfirmed.Error(), class)
	*now = now.Add(time.Minute)
	require.NoError(t, w.finish(db, take(t, ctx, w), nil))
	var accepted time.Time
	require.NoError(t, db.Raw("SELECT accepted_at FROM audit_stream_state WHERE last_failure IS NULL AND retry_at IS NULL").Row().Scan(&accepted))
	require.Equal(t, *now, accepted)
}
