// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestClaimsV20AbortDecisionRace(t *testing.T) {
	t.Run("abort first", func(t *testing.T) { raceAbort(t, true) })
	t.Run("commit first", func(t *testing.T) { raceAbort(t, false) })
}

func raceAbort(t *testing.T, abortFirst bool) {
	s, db, key := claimsStore(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	commit := testCoordinator(s)
	owners := installAbortOwners(commit, db)
	abort := testCoordinator(s)
	abort.worker = "abort worker"
	abort.abort, abort.scan, abort.discovery = owners, owners.census, owners
	in := requested(key.tenant)
	_, err = commit.Request(ctx, in)
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, commit.Resume(ctx))
	}
	var row journalRequest
	require.NoError(t, db.Take(&row).Error)
	require.Equal(t, quiesceActivation, row.Phase)
	// Force both replicas to overlap at the point where they acquire the lease.
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	_, err = lockControlTenant(holder, key.tenant)
	require.NoError(t, err)
	committed, aborted := make(chan error, 1), make(chan error, 1)
	startCommit := func() { committed <- commit.resume(ctx, row) }
	startAbort := func() {
		_, err := abort.Abort(ctx, ControlAbort{Tenant: key.tenant, RequestID: in.RequestID, ExpectedEpoch: row.Epoch, ExpectedIncarnation: row.Incarnation, Actor: "operator", Reason: "cancel"})
		aborted <- err
	}
	first, second := startCommit, startAbort
	if abortFirst {
		first, second = second, first
	}
	waitFor := func(n int) {
		require.Eventually(t, func() bool {
			var waiting int
			err := holder.Raw(`SELECT count(DISTINCT pid) FROM pg_locks
 WHERE database = (SELECT oid FROM pg_database WHERE datname = current_database())
 AND relation = 'iam_tenants'::regclass AND mode = 'RowShareLock' AND granted
 AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting).Error
			return err == nil && waiting == n
		}, 10*time.Second, 10*time.Millisecond)
	}
	go first()
	waitFor(1)
	go second()
	waitFor(2)
	require.NoError(t, holder.Commit().Error)
	cerr, aerr := <-committed, <-aborted
	var events, decisions int64
	require.NoError(t, db.Model(&activationEvent{}).Where("step = ?", commitActivation).Count(&events).Error)
	require.NoError(t, db.Model(&journalReceipt{}).Where("kind = ?", cj.ReceiptAbort).Count(&decisions).Error)
	require.EqualValues(t, 1, events+decisions, "commit=%v abort=%v", cerr, aerr)
	p, err := s.ControlAdmissionPolicy(ctx, key.tenant)
	require.NoError(t, err)
	require.Equal(t, abortFirst, decisions == 1)
	if events == 1 {
		require.NoError(t, cerr)
		require.Error(t, aerr)
		require.Equal(t, control.ModeEnforce, p.Requested)
	} else {
		require.NoError(t, aerr)
		require.Error(t, cerr)
		require.Equal(t, control.ModeShadow, p.Requested)
		require.NoError(t, abort.Resume(ctx))
		status, err := abort.Status(ctx, key.tenant)
		require.NoError(t, err)
		require.Equal(t, abortedActivation, status.Phase)
	}
}

func TestClaimsV20AbortMigrationReplay(t *testing.T) {
	s, db, key := claimsStore(t, false)
	m := schema.NewControlAbortV20()
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Exec(insertRequestV20, key.tenant, key.incarnation, 1, key.id, fixtureHash).Error)
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery, cj.UpdateManagement} {
		err := db.Exec(insertReceiptV20, key.tenant, key.incarnation, 1, key.id, 1, area, "store", "ABORTED", 0, fixtureHash, fixtureHash, []byte("proof")).Error
		if area == cj.UpdateManagement {
			require.Equal(t, "23514", rdb.SQLState(err))
		} else {
			require.NoError(t, err)
		}
	}
	require.NoError(t, m.Migrate(db))
	require.ErrorContains(t, s.sys(t.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DROP INDEX ux_control_epoch_decision").Error; err != nil {
			return err
		}
		return m.Migrate(tx)
	}), "unexpected")
}

func TestClaimsV20AbortPlacementAndLegacyReturn(t *testing.T) {
	s, db, key := claimsStore(t, false)
	ctx := t.Context()
	table, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	vp := table.VPartition(s.db.Microservice.InstanceId, key.tenant)
	other := (vp + 1) % table.P
	c := testCoordinator(s)
	installAbortOwners(c, db)
	in := requested(key.tenant)
	first, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.ErrorIs(t, s.AssignVPartition(ctx, vp, 1), errActivationFenced)
	back := in
	back.RequestID, back.Target = "back", control.ModeShadow
	queued, err := c.Request(ctx, back)
	require.NoError(t, err)
	require.True(t, queued.RevisionProvisional)
	cancel := ControlAbort{Tenant: in.Tenant, ExpectedIncarnation: first.Incarnation, RequestID: in.RequestID, ExpectedEpoch: first.Epoch, Actor: "operator", Reason: "stop"}
	_, err = c.Abort(ctx, cancel)
	require.NoError(t, err)
	require.NoError(t, s.SetTenantOverride(ctx, "peer", other))
	require.NoError(t, c.Resume(ctx))
	require.ErrorIs(t, s.SetTenantOverride(ctx, key.tenant, other), errActivationFenced)
	require.NoError(t, c.Resume(ctx))
	// The admission-policy guard in the database refuses a v1.18 policy write while the
	// promoted return is open, so the return keeps the revision it was promoted with.
	require.Equal(t, "23514", rdb.SQLState(v118TenantPolicy(db, key.tenant)))
	require.NoError(t, c.Resume(ctx))
	require.NoError(t, s.ClearTenantOverride(ctx, "peer"))
	// With no drift the promoted return finishes on its own; the tenant can move once it has.
	var status *ControlStatus
	for range 6 {
		require.NoError(t, c.Resume(ctx))
		status, err = c.Status(ctx, key.tenant)
		require.NoError(t, err)
		require.Equal(t, back.RequestID, status.RequestID)
		require.NotEqual(t, abortedActivation, status.Phase)
		if status.Phase == completeActivation {
			break
		}
	}
	require.Equal(t, completeActivation, status.Phase)
	require.NoError(t, s.SetTenantOverride(ctx, key.tenant, other))
}

// A vpartition move waits on the placement config row behind an admission holding it FOR SHARE.
// Under a REPEATABLE READ default the mover's snapshot would predate the admission it waited for,
// miss the open request and move the tenant from under it. The move must read after its wait.
func TestClaimsV20PlacementMoveSeesTheAdmissionItWaitedFor(t *testing.T) {
	s, db, key := claimsStore(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	table, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	vp := table.VPartition(s.db.Microservice.InstanceId, key.tenant)
	c := testCoordinator(s)
	_, err = c.Request(ctx, requested(key.tenant))
	require.NoError(t, err)
	// Park the request as finished and lift its interval's protection, so that only the uncommitted
	// admission below reopens the request and protects the route. Nothing committed before the wait
	// can refuse the move.
	park := db.Model(&journalRequest{}).Where("tenant_id = ?", key.tenant)
	require.NoError(t, park.Updates(map[string]any{"phase": abortedActivation, "finished_at": time.Now(), "lease_owner": nil}).Error)
	interval := db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", key.tenant)
	require.NoError(t, interval.UpdateColumn("protected", false).Error)

	admission := db.Begin()
	require.NoError(t, admission.Error)
	defer admission.Rollback()
	var cfg PartitionConfig
	require.NoError(t, admission.Clauses(clause.Locking{Strength: "SHARE"}).First(&cfg, partitionConfigID).Error)
	require.NoError(t, admission.Model(&journalRequest{}).Where("tenant_id = ?", key.tenant).
		Updates(map[string]any{"phase": prepareActivation, "finished_at": nil}).Error)
	require.NoError(t, admission.Model(&controlPlacementInterval{}).Where("tenant_id = ?", key.tenant).UpdateColumn("protected", true).Error)

	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
		var pid int
		require.NoError(t, conn.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		mover := NewStore(&rdb.RdbManager{Database: conn, Microservice: s.db.Microservice})
		done := make(chan error, 1)
		go func() { done <- mover.AssignVPartition(ctx, vp, 1) }()
		require.Eventually(t, func() bool {
			var blocked bool
			return admission.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", pid).Scan(&blocked).Error == nil && blocked
		}, 10*time.Second, 10*time.Millisecond, "the move must wait behind the admission")
		require.NoError(t, admission.Commit().Error)
		require.ErrorIs(t, <-done, errActivationFenced)
		return nil
	}))
	after, err := s.Placement(ctx)
	require.NoError(t, err)
	require.Equal(t, table.Generation, after.Generation, "the tenant's vpartition did not move")
}

func TestClaimsV20DeliveryReturnProtectsRouteUntilBothLifts(t *testing.T) {
	s, db, key := claimsStore(t, false)
	ctx := t.Context()
	table, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	vp := table.VPartition(s.db.Microservice.InstanceId, key.tenant)
	c := testCoordinator(s)
	f := installAbortOwners(c, db)
	in := requested(key.tenant)
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	require.NoError(t, s.SetTenantOverride(ctx, "peer", (vp+1)%table.P))
	in.Target, in.RequestID = control.ModeShadow, "back"
	in.ExpectedRevision, in.ExpectedEffectiveRevision = 2, 2
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	for range 5 {
		require.NoError(t, c.Resume(ctx))
	}
	f.fail = "lost " + cj.CommandDelivery
	require.ErrorContains(t, c.Resume(ctx), errAbortCrash.Error())
	require.ErrorIs(t, s.AssignVPartition(ctx, vp, 1), errActivationFenced)
	ExpireLeaseForTest(t, s)
	next := testCoordinator(s)
	next.worker = "new worker"
	installAbortOwners(next, db)
	require.NoError(t, next.Resume(ctx))
	require.NoError(t, s.AssignVPartition(ctx, vp, 1))
}

// A pass that fails keeps its lease for its full time. An operator's abort waits for that lease
// to end, never takes it over, and decides on the request as it is afterwards.
func TestClaimsV20AbortWaitsForTheLease(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(map[bool]string{false: "still open", true: "committed meanwhile"}[committed], func(t *testing.T) {
			c, db, in := returnFixture(t)
			ctx := t.Context()
			status, err := c.Request(ctx, in)
			require.NoError(t, err)
			for range 2 {
				require.NoError(t, c.Resume(ctx))
			}
			var row journalRequest
			require.NoError(t, db.Where("tenant_id = ?", in.Tenant).Take(&row).Error)
			held, err := claimJournalLease(db, row.key(), "another pod", 0, 3*time.Second)
			require.NoError(t, err)
			require.NoError(t, row.key().request(db).Take(&row).Error)
			ends := *row.LeaseUntil

			abort := ControlAbort{Tenant: in.Tenant, RequestID: in.RequestID, ExpectedEpoch: status.Epoch,
				ExpectedIncarnation: status.Incarnation, Actor: "operator", Reason: "give up"}
			short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			_, err = c.Abort(short, abort)
			cancel()
			require.Error(t, err)
			require.NoError(t, row.key().request(db).Take(&row).Error)
			require.Equal(t, held, row.LeaseGeneration)
			if committed {
				moved := make(chan error, 1)
				time.AfterFunc(time.Second, func() { moved <- row.key().request(db).UpdateColumn("phase", commitActivation).Error })
				defer func() { require.NoError(t, <-moved) }()
			}
			status, err = c.Abort(ctx, abort)
			now, clockErr := rdb.WallNow(db, time.Now)
			require.NoError(t, clockErr)
			require.True(t, now.After(ends), "the live lease was taken away")
			if committed {
				require.ErrorIs(t, err, errActivationFenced)
				return
			}
			require.NoError(t, err)
			require.Equal(t, abortingActivation, status.Phase)
		})
	}
}
