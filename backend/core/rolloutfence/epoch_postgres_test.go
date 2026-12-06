// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func postgresFixtureGuard(t *testing.T, owner *gorm.DB, area, name string) string {
	t.Helper()
	table := pgx.Identifier{"fence_fixtures", area + "-" + name}.Sanitize()
	require.NoError(t, owner.Exec("CREATE TABLE IF NOT EXISTS "+table+" (id bigint)").Error)
	require.NoError(t, owner.Exec("SELECT dc_rollout_fence.register_guard(?, ?, ?::text::regclass)", area, name, table).Error)
	return table
}

func raiseWithPostgresGuard(t *testing.T, ops *Ledger, owner *gorm.DB, pod Process, level int64, inventory Observe) {
	t.Helper()
	postgresFixtureGuard(t, owner, pod.Area, "fixture")
	ctx := t.Context()
	target := map[string]int64{pod.Area: level}
	epoch, blockers, err := ops.preparePostgres(ctx, target, []string{pod.Area}, inventory)
	require.NoError(t, err)
	require.Empty(t, blockers)
	require.Positive(t, epoch)
	require.NoError(t, owner.Exec("SELECT dc_rollout_fence.acknowledge_guard(?, ?, 'fixture')", epoch, pod.Area).Error)
	require.NoError(t, ops.Raise(ctx, target, inventory))
}

func testPostgresFenceEpoch(t *testing.T, instance string, owner, registrar, legacy *gorm.DB, open func(string) *gorm.DB, writer string) {
	t.Helper()
	ctx := t.Context()
	pod := process("epoch-fixture", "current")
	target := map[string]int64{pod.Area: 4}
	inventory := observed(pod)
	require.NoError(t, registrar.Exec("SELECT dc_rollout_fence.advertise(?, ?, ?, ?, ?, ?, ?, true)",
		instance, pod.Area, pod.PodUID, pod.PodName, pod.Incarnation, pod.ImageDigest, 4).Error)
	require.NoError(t, owner.Exec("INSERT INTO dc_rollout_fence.rollout_protocol_floors VALUES (?, ?, 2)", instance, pod.Area).Error)
	require.NoError(t, owner.Exec(`INSERT INTO dc_rollout_fence.writer_generations VALUES
		(?, ?::regrole::oid, ?, 2), (?, ?::regrole::oid, ?, 4)`,
		pod.Area, instance, instance, pod.Area, writer, writer).Error)
	legacyLedger, err := NewLedger(legacy, instance, time.Minute)
	require.NoError(t, err)
	reader := legacyLedger.NewReader()
	require.NoError(t, reader.Refresh(ctx))
	old := map[string]int64{pod.Area: 2}
	require.True(t, reader.Allows(old))

	operator := LoginRoleName(instance, OperatorLoginKey)
	first := open(operator)
	ops, err := NewLedger(first, instance, time.Minute)
	require.NoError(t, err)
	epoch, blockers, err := ops.preparePostgres(ctx, target, []string{pod.Area}, inventory)
	require.NoError(t, err)
	require.Empty(t, blockers)
	require.Positive(t, epoch)
	pool, err := first.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close()) // Lose the initiating client after prepare committed.
	opsDB := open(operator)
	ops, err = NewLedger(opsDB, instance, time.Minute)
	require.NoError(t, err)
	report, err := ops.Inspect(ctx, []string{pod.Area}, inventory)
	require.NoError(t, err)
	require.EqualValues(t, 2, report.Floors[pod.Area])
	require.Equal(t, PendingRaise{Epoch: epoch, Target: 4}, report.Pending[pod.Area])
	require.NoError(t, reader.Refresh(ctx))
	require.False(t, reader.Allows(old))
	require.False(t, reader.Allows(target))
	pending, ok := reader.Pending(pod.Area)
	require.True(t, ok)
	require.Equal(t, report.Pending[pod.Area], pending)

	payload, err := marshalInventory([]Process{pod})
	require.NoError(t, err)
	commit := func() error {
		var result string
		return opsDB.Raw(commitQuery, instance, epoch, payload, DefaultHeartbeatLifetime.Milliseconds()).Row().Scan(&result)
	}
	require.True(t, postgresCode(commit(), "P0F04"), "an area without guards must remain pending")
	require.ErrorIs(t, ops.Raise(ctx, map[string]int64{pod.Area: 3}, inventory), ErrRaiseEpoch)
	firstTable := postgresFixtureGuard(t, owner, pod.Area, "history")
	secondTable := postgresFixtureGuard(t, owner, pod.Area, "settlement")
	newWriter := open(writer)
	for _, role := range []string{instance, writer} {
		ident := pgx.Identifier{role}.Sanitize()
		require.NoError(t, owner.Exec("GRANT USAGE ON SCHEMA fence_fixtures TO "+ident).Error)
		require.NoError(t, owner.Exec("GRANT INSERT, UPDATE, DELETE, TRUNCATE ON "+firstTable+", "+secondTable+" TO "+ident).Error)
	}
	require.ErrorIs(t, legacy.Transaction(func(tx *gorm.DB) error {
		return CheckWriter(ctx, tx, pod.Area)
	}), ErrWriterPending)
	for _, db := range []*gorm.DB{legacy, newWriter} {
		require.True(t, postgresCode(db.Exec("INSERT INTO "+firstTable+" VALUES (1)").Error, "P0F05"))
	}
	require.True(t, postgresCode(opsDB.Exec("SELECT dc_rollout_fence.acknowledge_guard(?, ?, 'history')", epoch, pod.Area).Error, "42501"))
	require.True(t, postgresCode(owner.Exec("SELECT dc_rollout_fence.acknowledge_guard(?, ?, 'history')", epoch+1, pod.Area).Error, "P0F03"))
	require.NoError(t, owner.Exec("SELECT dc_rollout_fence.acknowledge_guard(?, ?, 'history')", epoch, pod.Area).Error)
	require.True(t, postgresCode(commit(), "P0F04"), "a partial acknowledgement must not publish the floor")
	err = ops.Raise(ctx, target, inventory)
	require.ErrorIs(t, err, ErrGuardsNotAcknowledged)
	require.ErrorContains(t, err, pod.Area+"/settlement")
	require.NoError(t, owner.Exec("SELECT dc_rollout_fence.acknowledge_guard(?, ?, 'settlement')", epoch, pod.Area).Error)
	require.NoError(t, owner.Exec("ALTER TABLE "+secondTable+" DISABLE TRIGGER dc_rollout_fence_writer").Error)
	require.True(t, postgresCode(commit(), "P0F04"), "a disabled guard must invalidate its acknowledgement")
	require.NoError(t, owner.Exec("ALTER TABLE "+secondTable+" ENABLE ALWAYS TRIGGER dc_rollout_fence_writer").Error)
	var refused string
	require.NoError(t, opsDB.Raw(commitQuery, instance, epoch, "[]", DefaultHeartbeatLifetime.Milliseconds()).
		Row().Scan(&refused))
	require.Contains(t, refused, string(NoObservedProcess))
	require.NoError(t, ops.Raise(ctx, target, inventory))
	require.NoError(t, reader.Refresh(ctx))
	require.True(t, reader.Allows(target))
	_, ok = reader.Pending(pod.Area)
	require.False(t, ok)
	require.True(t, postgresCode(legacy.Exec("INSERT INTO "+firstTable+" VALUES (1)").Error, "P0F01"))
	require.True(t, postgresCode(open(instance).Exec("TRUNCATE "+secondTable).Error, "P0F01"))
	require.NoError(t, newWriter.Exec("INSERT INTO "+firstTable+" VALUES (1)").Error)
	require.NoError(t, commit())
	require.ErrorIs(t, ops.AbortRaise(ctx, epoch), ErrRaiseEpoch)

	nextPod := process("abort-fixture", "next")
	require.NoError(t, registrar.Exec("SELECT dc_rollout_fence.advertise(?, ?, ?, ?, ?, ?, ?, true)",
		instance, nextPod.Area, nextPod.PodUID, nextPod.PodName, nextPod.Incarnation, nextPod.ImageDigest, 4).Error)
	next := map[string]int64{nextPod.Area: 4}
	aborted, blockers, err := ops.preparePostgres(ctx, next, []string{nextPod.Area}, observed(nextPod))
	require.NoError(t, err)
	require.Empty(t, blockers)
	require.Greater(t, aborted, epoch)
	require.NoError(t, ops.AbortRaise(ctx, aborted))
	require.NoError(t, ops.AbortRaise(ctx, aborted))
	resumed, blockers, err := ops.preparePostgres(ctx, next, []string{nextPod.Area}, observed(nextPod))
	require.NoError(t, err)
	require.Empty(t, blockers)
	require.Greater(t, resumed, aborted)
	var result string
	require.True(t, postgresCode(opsDB.Raw(commitQuery, instance, aborted, "[]", DefaultHeartbeatLifetime.Milliseconds()).
		Row().Scan(&result), "P0F03"))
	require.NoError(t, ops.AbortRaise(ctx, resumed))
}
