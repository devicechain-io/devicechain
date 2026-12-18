// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestDelayedOwnershipRecoveryKeepsScopedVisibility(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, fmt.Sprintf("dsrecovery%d", time.Now().UnixNano()), true)
	api := model.NewApi(mgr)
	assertRecoveredTransfer(t, api)
	ctx := core.WithTenant(t.Context(), "a")
	for anchor, want := range map[string]int64{"customer:live": 1, "customer:deleted": 0} {
		viewer := asViewer(ctx, anchor)
		for _, table := range []any{&model.DeviceState{}, &model.LatestMeasurement{}, &model.LatestLocation{}, &model.DroppedMeasurement{}} {
			var n int64
			require.NoError(t, api.RDB.DB(viewer).Model(table).Where("device_token = ?", "d").Count(&n).Error)
			require.Equal(t, want, n, "%s %T", anchor, table)
		}
	}
}

func TestOrphanRunExcludesPreviousReleaseReplica(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, fmt.Sprintf("dsorphanlock%d", time.Now().UnixNano()), true)
	api := model.NewApi(mgr)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	tenant := core.WithTenant(ctx, "a")
	require.NoError(t, api.MergeProjectionEvent(tenant, raceUpdate("d", 17, time.Now().UTC(), 17)))
	db, err := mgr.Database.DB()
	require.NoError(t, err)
	previous, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer previous.Rollback()
	// Frozen v1.16 key, held on a different connection until rollback.
	_, err = previous.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", int64(-6820006127993149567))
	require.NoError(t, err)
	source := &countingOrphanSource{}
	sweep := OrphanSweep{Api: api, Source: source}
	require.ErrorIs(t, sweep.Run(ctx), core.ErrPassSkipped)
	require.Zero(t, *source)
	requireProjection(t, api, tenant, "d", 1)
	require.NoError(t, previous.Rollback())
	require.NoError(t, sweep.Run(ctx))
	require.Equal(t, countingOrphanSource{lists: 1, lookups: 1}, *source)
	requireProjection(t, api, tenant, "d", 0)
}

// sequenceOrphanSource queries the authority afresh after the sweep scans the
// projection. The scratch table has no created_at; stamped rows only compare IDs.
type sequenceOrphanSource struct {
	db      *sql.DB
	lookups int
}

func (s *sequenceOrphanSource) Tenants(context.Context) ([]string, error) {
	return []string{"a"}, nil
}

func (s *sequenceOrphanSource) Devices(ctx context.Context, tenant string, tokens []string) (map[string]LiveDevice, error) {
	s.lookups++
	live := make(map[string]LiveDevice)
	for _, token := range tokens {
		var id int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM orphan_sequence.devices
			WHERE tenant_id = $1 AND token = $2 AND deleted_at IS NULL`, tenant, token).Scan(&id)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		live[token] = LiveDevice{Token: token, ID: id, CreatedAt: time.Unix(1, 0).UTC()}
	}
	return live, nil
}

// commitOutOfOrder runs a schedule on a scratch authority table: A obtains its sequence ID
// before B but commits after B has been deleted. The partial unique index permits it, so IDs do
// not describe commit order: the live device, A, holds the smaller one.
func commitOutOfOrder(t *testing.T, ctx context.Context, db *sql.DB) (live, deleted int64, deletedAt time.Time) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err := db.ExecContext(ctx, `CREATE SCHEMA orphan_sequence`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE orphan_sequence.devices (
		id bigserial PRIMARY KEY, tenant_id text, token text,
		deleted_at timestamptz, stall boolean DEFAULT false)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE UNIQUE INDEX devices_live_token
		ON orphan_sequence.devices (tenant_id, token) WHERE deleted_at IS NULL`)
	require.NoError(t, err)
	const lockKey = 28620017
	_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION orphan_sequence.stall_insert()
		RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.stall THEN
				PERFORM pg_advisory_xact_lock(%d);
			END IF;
			RETURN NEW;
		END;
		$$`, lockKey))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TRIGGER stall_before_index BEFORE INSERT
		ON orphan_sequence.devices FOR EACH ROW EXECUTE FUNCTION orphan_sequence.stall_insert()`)
	require.NoError(t, err)

	// The trigger runs after nextval but before the partial unique index insert.
	keeper, err := db.Conn(ctx)
	require.NoError(t, err)
	defer keeper.Close()
	hold, err := keeper.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer hold.Rollback()
	_, err = hold.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey)
	require.NoError(t, err)
	var keeperPID int
	require.NoError(t, hold.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&keeperPID))

	aConn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer func() {
		// Also release A on assertion failure before closing its connection.
		_ = hold.Rollback()
		cancel()
		_ = aConn.Close()
	}()
	var aPID int
	require.NoError(t, aConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&aPID))
	type insertResult struct {
		id  int64
		err error
	}
	aDone := make(chan insertResult, 1)
	go func() {
		var result insertResult
		result.err = aConn.QueryRowContext(ctx, `INSERT INTO orphan_sequence.devices
			(tenant_id, token, stall) VALUES ('a', 'd', true) RETURNING id`).Scan(&result.id)
		aDone <- result
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		err := db.QueryRowContext(ctx, `SELECT $1 = ANY(pg_blocking_pids($2))`, keeperPID, aPID).Scan(&blocked)
		require.NoError(t, err)
		return blocked
	}, 10*time.Second, 5*time.Millisecond, "A must obtain its ID and stall before B inserts")

	// These autocommit statements finish while A is still inside its trigger.
	var bID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO orphan_sequence.devices
		(tenant_id, token) VALUES ('a', 'd') RETURNING id`).Scan(&bID))
	require.NoError(t, db.QueryRowContext(ctx, `UPDATE orphan_sequence.devices
		SET deleted_at = now() WHERE id = $1 RETURNING deleted_at`, bID).Scan(&deletedAt))
	require.NoError(t, hold.Commit())
	var a insertResult
	select {
	case a = <-aDone:
	case <-ctx.Done():
		t.Fatal("A did not finish after releasing the advisory lock:", ctx.Err())
	}
	require.NoError(t, a.err)
	require.Less(t, a.id, bID)
	var liveID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT id FROM orphan_sequence.devices
		WHERE tenant_id = 'a' AND token = 'd' AND deleted_at IS NULL`).Scan(&liveID))
	require.Equal(t, a.id, liveID)
	return a.id, bID, deletedAt
}

// Run with -tags integration and DC_IT_PGHOST/DC_IT_PGPORT/DC_IT_PGUSER/DC_IT_PGPASSWORD.
func TestOrphanSweepRepairsOutOfOrderSequenceCommitsOnPostgres(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, fmt.Sprintf("dsorphanseq%d", time.Now().UnixNano()), true)
	api := model.NewApi(mgr)
	db, err := mgr.Database.DB()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	aID, bID, deletedAt := commitOutOfOrder(t, ctx, db)

	tenantCtx := core.WithTenant(ctx, "a")
	at := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	require.NoError(t, api.MergeProjectionBatch(tenantCtx, []model.ProjectionUpdate{raceUpdate("d", uint64(bID), at, float64(bID))}))
	requireProjection(t, api, tenantCtx, "d", 1)
	var before model.DeviceState
	require.NoError(t, api.RDB.DB(tenantCtx).First(&before).Error)
	require.Equal(t, sql.NullInt64{Int64: bID, Valid: true}, before.Incarnation)

	source := &sequenceOrphanSource{db: db}
	require.NoError(t, (&OrphanSweep{Api: api, Source: source}).Sweep(ctx))
	require.Equal(t, 1, source.lookups, "the sweep must query the live authority after scanning")
	requireProjection(t, api, tenantCtx, "d", 0)
	require.NoError(t, api.MergeProjectionBatch(tenantCtx, []model.ProjectionUpdate{raceUpdate("d", uint64(aID), at.Add(time.Minute), float64(aID))}))
	requireProjection(t, api, tenantCtx, "d", 1)
	var rebuilt model.DeviceState
	require.NoError(t, api.RDB.DB(tenantCtx).First(&rebuilt).Error)
	require.Equal(t, sql.NullInt64{Int64: aID, Valid: true}, rebuilt.Incarnation)
	var reading model.LatestMeasurement
	require.NoError(t, api.RDB.DB(tenantCtx).First(&reading).Error)
	require.Equal(t, float64(aID), reading.Value.Float64)

	assertDelayedOwnershipIgnored(t, api, tenantCtx, uint64(bID), deletedAt.Add(-time.Second))

	// B's deletion arrives only after A's projection has been rebuilt.
	applied, err := api.ApplyDeviceDeleted(tenantCtx, "d", uint64(bID), deletedAt)
	require.NoError(t, err)
	require.False(t, applied)
	requireProjection(t, api, tenantCtx, "d", 1)

	applied, err = api.ApplyDeviceDeleted(tenantCtx, "d", uint64(aID), time.Now().UTC())
	require.NoError(t, err)
	require.True(t, applied)
	requireProjection(t, api, tenantCtx, "d", 0)
}

// The live device, A, holds the smaller ID. Neither the deleted device's fact nor its delayed
// report may cost A the owners it was given before its first report, whichever arrives first.
func TestPendingOwnershipOutlivesADeletedLargerSequenceOnPostgres(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, fmt.Sprintf("dspendingseq%d", time.Now().UnixNano()), true)
	api := model.NewApi(mgr)
	db, err := mgr.Database.DB()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	live, deleted, deletedAt := commitOutOfOrder(t, ctx, db)
	tenant := core.WithTenant(ctx, "a")
	fact := func(id int64, owner string) func() error {
		return func() error {
			_, err := api.ApplyDeviceOwnership(tenant, "d", []string{owner}, deletedAt, uint64(id))
			return err
		}
	}
	report := func(id int64, owner string) func() error {
		return func() error {
			u := raceUpdate("d", uint64(id), deletedAt.Add(-time.Second), float64(id))
			u.Identity.Owners = model.Owners{Anchors: []string{owner}, At: deletedAt.Add(-time.Second)}
			return api.MergeProjectionBatch(tenant, []model.ProjectionUpdate{u})
		}
	}
	liveFact, deletedFact, deletedReport := fact(live, "customer:live"), fact(deleted, "customer:deleted"), report(deleted, "customer:deleted")
	for name, arrivals := range map[string][]func() error{
		"live fact, deleted fact":                 {liveFact, deletedFact},
		"deleted fact, live fact":                 {deletedFact, liveFact},
		"live fact, deleted report":               {liveFact, deletedReport},
		"deleted report, live fact":               {deletedReport, liveFact},
		"live fact, deleted fact, deleted report": {liveFact, deletedFact, deletedReport},
		"deleted fact, deleted report, live fact": {deletedFact, deletedReport, liveFact},
	} {
		t.Run(name, func(t *testing.T) {
			for _, arrive := range arrivals {
				require.NoError(t, arrive())
			}
			require.NoError(t, (&OrphanSweep{Api: api, Source: &sequenceOrphanSource{db: db}}).Run(ctx))
			var pending []model.PendingOwnership
			require.NoError(t, api.RDB.DB(tenant).Find(&pending).Error)
			require.Len(t, pending, 1, "only the live device's fact outlives the sweep")
			require.Equal(t, live, pending[0].Incarnation)

			require.NoError(t, report(live, "customer:former")())
			var row model.DeviceState
			require.NoError(t, api.RDB.DB(tenant).First(&row).Error)
			require.Equal(t, sql.NullInt64{Int64: live, Valid: true}, row.Incarnation)
			require.Equal(t, rdb.Anchors{"customer:live"}, row.ScopeAnchors)
			require.NoError(t, api.RDB.DB(tenant).Find(&pending).Error)
			require.Empty(t, pending)
			// The next case starts from nothing.
			_, err := api.ApplyDeviceDeleted(tenant, "d", uint64(live), time.Now().UTC())
			require.NoError(t, err)
			requireProjection(t, api, tenant, "d", 0)
		})
	}
}
