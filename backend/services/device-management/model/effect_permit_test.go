// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestEffectPermitReplayDecision(t *testing.T) {
	req := permitRequest{EffectID: "effect", Device: permitDevice{ID: 1, Token: "device"},
		Writer: "command", Point: "handoff", RequestHash: sha256.Sum256([]byte("start"))}
	receipt := effectPermit{EffectID: req.EffectID, DeviceID: req.Device.ID, DeviceToken: req.Device.Token,
		RequestHash: req.RequestHash[:], Writer: req.Writer, Point: req.Point, Owner: "first", Generation: 1}
	for _, state := range []permitDecision{permitReserved, permitExposed, permitReleased, permitContended} {
		t.Run(string(state), func(t *testing.T) {
			receipt.State = state
			result, err := replayPermit(req, receipt)
			require.NoError(t, err)
			require.Equal(t, req.EffectID, result.EffectID)
			require.True(t, result.Replay)
			require.Nil(t, result.Lease, "recorded decisions confer no new right to act")
			if state == permitContended {
				require.ErrorAs(t, result.refusal(), new(*permitContention), "a contention receipt stays contended on replay")
			} else {
				require.Equal(t, permitGranted, result.Decision)
			}
		})
	}
	receipt.State = permitReserved
	modified := req
	modified.RequestHash = sha256.Sum256([]byte("stop"))
	_, err := replayPermit(modified, receipt)
	require.ErrorIs(t, err, errPermitRequestChanged, "a changed hash cannot reuse an effect ID")
	modified = req
	modified.Device.Generation++
	_, err = replayPermit(modified, receipt)
	require.ErrorIs(t, err, errPermitRequestChanged, "an effect is bound to a device incarnation")
	modified = req
	modified.Writer, modified.Point = "attribute", "commit"
	result, err := replayPermit(modified, receipt)
	require.NoError(t, err, "writer and point are metadata")
	require.True(t, result.Replay)
	require.Nil(t, result.Lease)
}

func TestEffectPermitOwnershipRequiresBothCredentials(t *testing.T) {
	row := effectPermit{DeviceID: 1, DeviceToken: "device", DeviceGeneration: 2, Owner: "current", Generation: 3}
	lease := permitLease{Device: permitDevice{ID: 1, Token: "device", Generation: 2}, Owner: "current", Generation: 3}
	require.True(t, row.ownedBy(lease))
	stale := lease
	stale.Generation--
	require.False(t, row.ownedBy(stale), "the current owner cannot use a stale generation")
	stale = lease
	stale.Owner = "previous"
	require.False(t, row.ownedBy(stale), "the current generation cannot be used by another owner")
}

func TestEffectPermitReleaseEvidence(t *testing.T) {
	for _, tc := range []struct {
		state   permitDecision
		handoff permitHandoffState
		allowed permitEvidenceKind
	}{
		{permitReserved, "", permitUnexposed},
		{permitExposed, permitHandoffPending, permitFencedDelivery},
		{permitExposed, permitHandoffStarted, ""},
		{permitExposed, permitHandoffFinished, permitDeviceResult},
		{permitExposed, "", ""}, // legacy exposure
		{permitReleased, permitHandoffFinished, ""},
	} {
		row := effectPermit{State: tc.state, HandoffState: tc.handoff}
		for _, kind := range []permitEvidenceKind{permitUnexposed, permitFencedDelivery, permitDeviceResult, "timeout", ""} {
			require.Equal(t, kind != "" && kind == tc.allowed, permitCanRelease(row, kind), "%s/%s with %s", tc.state, tc.handoff, kind)
		}
	}
}

func TestEffectPermitEvidenceIdentity(t *testing.T) {
	lease := permitLease{
		Scope:  permitScope{Tenant: "tenant", Incarnation: rdb.TenantIncarnation{Known: true}, Placement: rdb.EvidencePlacement{Known: true}},
		Device: permitDevice{ID: 1, Token: "device"}, EffectID: "effect", Owner: "worker", Generation: 2,
	}
	evidence := permitEvidence{Kind: permitDeviceResult, Lease: lease, Reference: "result"}
	require.True(t, evidence.matches(lease))
	for _, change := range []func(*permitEvidence){
		func(e *permitEvidence) { e.Reference = " " },
		func(e *permitEvidence) { e.Lease.EffectID = "different-effect" },
		func(e *permitEvidence) { e.Lease.Generation-- },
		func(e *permitEvidence) { e.Lease.Owner = "different-worker" },
		func(e *permitEvidence) { e.Lease.Device.Generation++ },
		func(e *permitEvidence) { e.Lease.Scope.Tenant = "different-tenant" },
		func(e *permitEvidence) { e.Lease.Scope.Incarnation.Known = false },
		func(e *permitEvidence) { e.Lease.Scope.Incarnation.Epoch = e.Lease.Scope.Incarnation.Epoch.Add(1) },
		func(e *permitEvidence) { e.Lease.Scope.Placement.Group++ },
	} {
		foreign := evidence
		change(&foreign)
		require.False(t, foreign.matches(lease), "%+v", foreign)
	}
}

func TestEffectPermitRequiresStorageAndIdentity(t *testing.T) {
	s := permitStore{}
	ctx := core.WithTenant(context.Background(), "tenant")
	req := permitRequest{Scope: permitScope{Tenant: "tenant", Incarnation: rdb.TenantIncarnation{Known: true}},
		EffectID: "effect", Device: permitDevice{ID: 1, Token: "device"}, Writer: "attribute", Point: "commit",
		RequestHash: sha256.Sum256([]byte("set"))}
	_, err := s.acquire(ctx, req, "worker")
	require.ErrorIs(t, err, errPermitStorage)
	req.Scope.Incarnation.Known = false
	_, err = s.acquire(ctx, req, "worker")
	require.ErrorIs(t, err, errPermitIdentity)
}

// The unit gate exercises the permit logic with SQLite statements. The tagged
// PostgreSQL suite exercises real row locks, concurrent visibility and the DDL.
type permitTestDialect struct{ gorm.Dialector }

func (permitTestDialect) Name() string { return "postgres" }

func permitTestStore(t *testing.T) (permitStore, context.Context, permitRequest) {
	t.Helper()
	db, err := gorm.Open(permitTestDialect{sqlite.Open(":memory:")}, &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&effectPermit{}, &rdb.PurgedTenant{}, &DeviceTokenIncarnation{}))
	require.NoError(t, db.Exec("CREATE TABLE devices (id INTEGER PRIMARY KEY, tenant_id TEXT, token TEXT, deleted_at DATETIME)").Error)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	store := permitStore{&rdb.RdbManager{Database: db}}
	ctx := core.WithTenant(context.Background(), "tenant")
	return store, ctx, permitRequest{
		Scope:  permitScope{Tenant: "tenant", Incarnation: rdb.TenantIncarnation{Known: true}, Placement: store.rdb.EvidencePlacementOf(ctx)},
		Device: permitDevice{ID: 1, Token: "device"}, EffectID: "effect", RequestHash: sha256.Sum256([]byte("set")),
		Writer: "attribute", Point: "commit",
	}
}

func testPermitReceipt(req permitRequest, state permitDecision) effectPermit {
	return effectPermit{TenantId: req.Scope.Tenant, TenantEpoch: req.Scope.Incarnation.Epoch, EffectID: req.EffectID,
		DeviceID: req.Device.ID, DeviceToken: req.Device.Token, DeviceGeneration: req.Device.Generation,
		RequestHash: req.RequestHash[:], State: state, Owner: "worker", Generation: 1}
}

func TestEffectPermitRechecksReceiptAfterDeviceLookup(t *testing.T) {
	for _, rename := range []bool{false, true} {
		store, ctx, req := permitTestStore(t)
		if rename {
			require.NoError(t, store.rdb.DB(ctx).Exec("INSERT INTO devices (id, tenant_id, token) VALUES (?, ?, ?)",
				req.Device.ID, req.Scope.Tenant, "renamed").Error)
		}
		// Make the original receipt visible between the first read and the device
		// lookup. The PostgreSQL test uses an independent committing transaction.
		require.NoError(t, store.rdb.Database.Callback().Query().Before("gorm:query").Register("test:commit_permit", func(query *gorm.DB) {
			if query.Statement.Schema != nil && query.Statement.Schema.Name == "Device" {
				row := testPermitReceipt(req, permitReserved)
				err := query.Session(&gorm.Session{NewDB: true}).Create(&row).Error
				if err != nil {
					_ = query.AddError(err)
				}
			}
		}))
		result, err := store.acquire(ctx, req, "retry")
		require.NoError(t, err)
		require.Equal(t, permitResult{EffectID: req.EffectID, Decision: permitGranted, Replay: true}, result)
	}
}

func TestEffectPermitTenantObservationIsTransactionLocal(t *testing.T) {
	store, ctx, req := permitTestStore(t)
	ctx, outer := rdb.ObserveTenantIncarnation(ctx)
	*outer = rdb.TenantIncarnation{Known: true, Epoch: time.Unix(1, 0)}
	want := *outer
	var previous *rdb.TenantIncarnation
	for range 2 {
		require.NoError(t, store.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
			_, current := rdb.ObserveTenantIncarnation(tx.Statement.Context)
			require.NotSame(t, outer, current)
			require.NotSame(t, previous, current)
			require.Equal(t, req.Scope.Incarnation, *current)
			previous = current
			return nil
		}))
		require.Equal(t, want, *outer)
	}
}

func pendingPermitTestLease(t *testing.T) (permitStore, context.Context, permitLease) {
	t.Helper()
	store, ctx, req := permitTestStore(t)
	db := store.rdb.DB(ctx)
	require.NoError(t, db.Exec("INSERT INTO devices (id, tenant_id, token) VALUES (?, ?, ?)",
		req.Device.ID, req.Scope.Tenant, req.Device.Token).Error)
	row := testPermitReceipt(req, permitExposed)
	row.HandoffState = permitHandoffPending
	require.NoError(t, db.Create(&row).Error)
	return store, ctx, permitLease{Scope: req.Scope, Device: req.Device, EffectID: req.EffectID, Owner: row.Owner, Generation: row.Generation}
}

func TestEffectPermitReleasedHandoffCannotDeliver(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	fenced := permitEvidence{Kind: permitFencedDelivery, Lease: lease, Reference: "canceled"}
	foreign := fenced
	foreign.Lease.EffectID = "other-effect"
	require.ErrorIs(t, store.release(ctx, lease, foreign), errPermitEvidence)
	foreign = fenced
	foreign.Lease.Generation++
	require.ErrorIs(t, store.release(ctx, lease, foreign), errPermitEvidence)
	require.NoError(t, store.release(ctx, lease, fenced))
	called := false
	err := store.handoff(ctx, lease, func(context.Context, string) error {
		called = true
		return nil
	})
	require.ErrorIs(t, err, errPermitState)
	require.False(t, called)
}

func TestEffectPermitHandoffClaimBlocksRelease(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	fenced := permitEvidence{Kind: permitFencedDelivery, Lease: lease, Reference: "canceled"}
	result := permitEvidence{Kind: permitDeviceResult, Lease: lease, Reference: "device completed"}
	require.NoError(t, store.handoff(ctx, lease, func(ctx context.Context, attempt string) error {
		require.ErrorIs(t, store.release(ctx, lease, fenced), errPermitState)
		require.ErrorIs(t, store.release(ctx, lease, result), errPermitState)
		result.Reference = attempt
		return nil
	}))
	stale := result
	stale.Reference = "device completed"
	require.ErrorIs(t, store.release(ctx, lease, stale), errPermitEvidence, "a result must echo this attempt")
	require.NoError(t, store.release(ctx, lease, result))
}

func TestEffectPermitRejectsPriorHandoffReference(t *testing.T) {
	store, ctx, first := pendingPermitTestLease(t)
	finish := func(lease permitLease) permitEvidence {
		result := permitEvidence{Kind: permitDeviceResult, Lease: lease}
		require.NoError(t, store.handoff(ctx, lease, func(_ context.Context, attempt string) error {
			result.Reference = attempt
			return nil
		}))
		require.NotEmpty(t, result.Reference)
		return result
	}
	prior := finish(first)
	require.NoError(t, store.release(ctx, first, prior))

	second := first
	second.EffectID = "next-effect"
	row := testPermitReceipt(permitRequest{Scope: second.Scope, Device: second.Device, EffectID: second.EffectID}, permitExposed)
	row.HandoffState = permitHandoffPending
	require.NoError(t, store.rdb.DB(ctx).Create(&row).Error)
	current := finish(second)
	stale := current
	stale.Reference = prior.Reference
	require.ErrorIs(t, store.release(ctx, second, stale), errPermitEvidence)
	require.NotEqual(t, prior.Reference, current.Reference)
	var stored effectPermit
	require.NoError(t, permitReceipt(store.rdb.DB(ctx), second.Scope, second.EffectID).Take(&stored).Error)
	require.Equal(t, permitExposed, stored.State)
	require.NoError(t, store.release(ctx, second, current))
}

func TestEffectPermitHandoffRejectsRetokenedDevice(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	require.NoError(t, store.rdb.DB(ctx).Exec("UPDATE devices SET token = ? WHERE tenant_id = ? AND id = ?",
		"renamed", lease.Scope.Tenant, lease.Device.ID).Error)
	deliveries := 0
	err := store.handoff(ctx, lease, func(context.Context, string) error {
		deliveries++
		return nil
	})
	require.ErrorIs(t, err, errPermitIdentity)
	require.Zero(t, deliveries)
	var row effectPermit
	require.NoError(t, permitReceipt(store.rdb.DB(ctx), lease.Scope, lease.EffectID).Take(&row).Error)
	require.Equal(t, permitExposed, row.State)
	require.Equal(t, permitHandoffPending, row.HandoffState)
	require.Empty(t, row.HandoffRef)
}

func TestEffectPermitHandoffClaimLocksReceipt(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	var locks []clause.Expression
	// SQLite ignores row locks. Observe the clause before the dialect builds
	// the SELECT. The PostgreSQL test exercises the actual lock wait.
	require.NoError(t, store.rdb.Database.Callback().Query().Before("gorm:query").Register("test:observe_permit_receipt_lock", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*effectPermit); ok {
			locks = append(locks, tx.Statement.Clauses["FOR"].Expression)
		}
	}))
	require.NoError(t, store.handoff(ctx, lease, func(context.Context, string) error {
		require.Equal(t, []clause.Expression{clause.Locking{Strength: "UPDATE"}}, locks)
		return nil
	}))
}

func TestEffectPermitHandoffFinishesAfterCancellation(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	handoffCtx, cancel := context.WithCancel(ctx)
	var attempt string
	err := store.handoff(handoffCtx, lease, func(ctx context.Context, a string) error {
		attempt = a
		cancel()
		return ctx.Err()
	})
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, store.release(ctx, lease, permitEvidence{Kind: permitDeviceResult, Lease: lease, Reference: attempt}),
		"a canceled worker's handoff is still recorded as finished")
}

func TestEffectPermitCanceledHandoffRecordsNonDelivery(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	handoffCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var attempt string
	err := store.handoff(handoffCtx, lease, func(ctx context.Context, ref string) error {
		attempt = ref
		cancel()
		// The adapter observed cancellation before either sending or queueing.
		return errors.Join(errPermitNotDelivered, ctx.Err())
	})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, err, errPermitNotDelivered)
	var row effectPermit
	require.NoError(t, permitReceipt(store.rdb.DB(ctx), lease.Scope, lease.EffectID).Take(&row).Error)
	require.Equal(t, permitReleased, row.State)
	require.Equal(t, permitHandoffFinished, row.HandoffState)
	require.Equal(t, permitFencedDelivery, row.EvidenceKind)
	require.NotEmpty(t, attempt)
	require.Equal(t, attempt, row.EvidenceRef)
}

func TestEffectPermitTransportDeadlineLeavesDeviceFenced(t *testing.T) {
	store, ctx, lease := pendingPermitTestLease(t)
	db := store.rdb.DB(ctx)
	// The SQLite fixture uses the same partial exclusion as the deployed schema.
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX effect_permits_one_device
		ON effect_permits (tenant_id, tenant_epoch, device_id) WHERE state IN ('reserved', 'exposed')`).Error)
	err := store.handoff(ctx, lease, func(context.Context, string) error {
		return context.DeadlineExceeded
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	var row effectPermit
	require.NoError(t, permitReceipt(db, lease.Scope, lease.EffectID).Take(&row).Error)
	require.Equal(t, permitExposed, row.State)
	require.Equal(t, permitHandoffFinished, row.HandoffState)
	require.Empty(t, row.EvidenceKind)
	require.Empty(t, row.EvidenceRef)

	next := permitRequest{Scope: lease.Scope, Device: lease.Device, EffectID: "next-effect",
		Writer: "command", Point: "handoff", RequestHash: sha256.Sum256([]byte("next"))}
	competing := testPermitReceipt(next, permitReserved)
	require.ErrorContains(t, db.Create(&competing).Error, "UNIQUE constraint failed")
	require.NoError(t, store.release(ctx, lease, permitEvidence{Kind: permitDeviceResult, Lease: lease, Reference: row.HandoffRef}))
	require.NoError(t, db.Create(&competing).Error)
}
