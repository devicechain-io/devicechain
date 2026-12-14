// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func permitFixture(t *testing.T) (*Api, context.Context, permitRequest) {
	t.Helper()
	api, ctx, dev := attributeLockFixture(t)
	tenant, _ := core.TenantFromContext(ctx)
	return api, ctx, permitRequest{
		Scope:  permitScope{Tenant: tenant, Incarnation: rdb.TenantIncarnation{Known: true}, Placement: api.RDB.EvidencePlacementOf(ctx)},
		Device: permitDevice{ID: dev.ID, Token: dev.Token}, EffectID: "effect-first",
		RequestHash: sha256.Sum256([]byte("set k to cold")), Writer: "attribute", Point: "commit",
	}
}

func TestEffectPermitPostgresContention(t *testing.T) {
	api, ctx, first := permitFixture(t)
	other, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "other", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	otherTenant := core.WithTenant(ctx, first.Scope.Tenant+"b")
	dev := seedConfiguredDevice(t, api, otherTenant, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	store := permitStore{api.RDB}
	var winner permitResult
	var winnerPID int
	ready := make(chan int, 1)
	type attempt struct {
		result permitResult
		err    error
	}
	done := make(chan attempt, 1)
	competing := first
	competing.EffectID, competing.Writer, competing.Point = "effect-competitor", "command", "handoff"
	require.NoError(t, store.transaction(ctx, first.Scope, func(tx *gorm.DB) error {
		if err := tx.Raw("SELECT pg_backend_pid()").Scan(&winnerPID).Error; err != nil {
			return err
		}
		var err error
		winner, err = acquirePermitOn(tx, first, "worker-a")
		if err != nil {
			return err
		}
		require.Equal(t, permitGranted, winner.Decision)
		require.NotNil(t, winner.Lease)
		go func() {
			var result permitResult
			err := store.transaction(ctx, competing.Scope, func(otherTx *gorm.DB) error {
				var pid int
				if err := otherTx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
					return err
				}
				ready <- pid
				var err error
				result, err = acquirePermitOn(otherTx, competing, "worker-b")
				return err
			})
			done <- attempt{result, err}
		}()
		loserPID := attributeAwait(t, ready)
		require.NotEqual(t, winnerPID, loserPID, "race requires independent PostgreSQL sessions")
		// Observe the loser waiting on the winner's unique-key insert, or a premature
		// decision while the winner still holds its transaction. Either reaches the assertion.
		attributePoll(t, func() (bool, error) {
			var blocked bool
			err := api.RDB.DB(ctx).Raw("SELECT ? = ANY(pg_blocking_pids(?))", winnerPID, loserPID).Scan(&blocked).Error
			if err != nil || blocked {
				return blocked, err
			}
			select {
			case premature := <-done:
				if premature.err != nil || premature.result.Lease == nil {
					t.Fatalf("contender failed before PostgreSQL lock observation: %+v", premature)
				}
				t.Fatal("same-device contender received a second grant before the winner committed")
			default:
				return false, nil
			}
			return false, nil
		})
		independent := first
		independent.Device, independent.EffectID = permitDevice{ID: other.ID, Token: other.Token}, "effect-other-device"
		got, err := store.acquire(ctx, independent, "worker-c")
		require.NoError(t, err, "another device must progress while the winner is uncommitted")
		require.NotNil(t, got.Lease)
		independent = first // the same effect ID is independent in the other tenant
		independent.Scope.Tenant, independent.Device = first.Scope.Tenant+"b", permitDevice{ID: dev.ID, Token: dev.Token}
		got, err = store.acquire(otherTenant, independent, "worker-d")
		require.NoError(t, err, "another tenant must progress while the winner is uncommitted")
		require.NotNil(t, got.Lease)
		return nil
	}))
	loser := attributeAwait(t, done)
	require.NoError(t, loser.err, "the contention receipt must commit")
	require.ErrorAs(t, loser.result.refusal(), new(*permitContention))
	require.Nil(t, loser.result.Lease)
	var rows []effectPermit
	require.NoError(t, api.RDB.DB(ctx).Where("device_id = ?", first.Device.ID).Order("effect_id DESC").Find(&rows).Error)
	require.Len(t, rows, 2, "the winner and the contention decision each have one receipt")
	require.Equal(t, first.EffectID, rows[0].EffectID)
	require.Equal(t, winner.Lease.Generation, rows[0].Generation)
	require.Equal(t, "worker-a", rows[0].Owner)
	require.Equal(t, permitReserved, rows[0].State)
	require.Equal(t, competing.EffectID, rows[1].EffectID)
	require.Equal(t, permitContended, rows[1].State)
	require.NoError(t, store.release(ctx, *winner.Lease, permitEvidence{Kind: permitUnexposed, Lease: *winner.Lease, Reference: "abandoned before consume"}))
	replay, err := store.acquire(ctx, competing, "worker-e")
	require.ErrorAs(t, err, new(*permitContention), "contention replays after the device becomes free")
	require.True(t, replay.Replay)
	require.Nil(t, replay.Lease)
}

func TestEffectPermitPostgresRecovery(t *testing.T) {
	api, ctx, req := permitFixture(t)
	store := permitStore{api.RDB}
	rolledBack := errors.New("injected rollback before commit")
	err := store.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
		result, err := acquirePermitOn(tx, req, "worker-a")
		require.NoError(t, err)
		require.NotNil(t, result.Lease)
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)
	result, err := store.acquire(ctx, req, "worker-b")
	require.NoError(t, err)
	require.NotNil(t, result.Lease, "rollback must leave neither a permit nor a receipt")
	lease := *result.Lease
	replay, err := store.acquire(ctx, req, "worker-c")
	require.NoError(t, err)
	require.Equal(t, permitGranted, replay.Decision)
	require.True(t, replay.Replay)
	require.Nil(t, replay.Lease, "exact replay carries no right to consume")
	changed := req
	changed.RequestHash = sha256.Sum256([]byte("set k to hot"))
	_, err = store.acquire(ctx, changed, "worker-c")
	require.ErrorIs(t, err, errPermitRequestChanged)
	_, err = store.recover(ctx, lease, "worker-c", permitEvidence{})
	require.ErrorIs(t, err, errPermitEvidence)
	unexposed := permitEvidence{Kind: permitUnexposed, Lease: lease, Reference: "consume never committed"}
	next, err := store.recover(ctx, lease, "worker-c", unexposed)
	require.NoError(t, err)
	require.NotEqual(t, lease.Generation, next.Generation)
	stale := next
	stale.Generation = lease.Generation // right owner, stale generation
	require.ErrorIs(t, store.consume(ctx, stale), errPermitOwner)
	require.ErrorIs(t, store.release(ctx, stale, unexposed), errPermitOwner)
	stale = next
	stale.Owner = lease.Owner // right generation, wrong owner
	require.ErrorIs(t, store.consume(ctx, stale), errPermitOwner)
	require.ErrorIs(t, store.release(ctx, stale, unexposed), errPermitOwner)
	require.NoError(t, store.consume(ctx, next))
	require.ErrorIs(t, store.consume(ctx, next), errPermitState)
	unexposed.Lease = next

	// A newly initialized manager has a different pool and no process-local permit state.
	restarted := permitStore{newPostgresRdbManager(t)}
	require.NoError(t, api.RDB.DB(ctx).Model(&effectPermit{}).Where("effect_id = ?", req.EffectID).
		UpdateColumn("created_at", time.Now().AddDate(-10, 0, 0)).Error)
	_, err = restarted.recover(ctx, next, "worker-d", unexposed)
	require.ErrorIs(t, err, errPermitState, "possible exposure is durable across restart and time")
	require.ErrorIs(t, restarted.release(ctx, next, unexposed), errPermitState)
	require.ErrorIs(t, restarted.release(ctx, next, permitEvidence{Kind: permitDeviceResult, Lease: next}), errPermitEvidence)
	contender := req
	contender.EffectID = "effect-while-exposed"
	_, err = restarted.acquire(ctx, contender, "worker-d")
	require.ErrorAs(t, err, new(*permitContention))
	var nextAttempt string
	require.NoError(t, store.handoff(ctx, next, func(_ context.Context, attempt string) error {
		nextAttempt = attempt
		return nil
	}))
	// A legacy write can rename a live device. It cannot reopen exclusion for
	// the same stable row or let an old incarnation consume anything further.
	require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where("id = ?", req.Device.ID).
		UpdateColumn("token", "renamed").Error)
	require.ErrorIs(t, restarted.consume(ctx, next), errPermitIdentity)
	contender.Device.Token = "renamed"
	contender.EffectID = "effect-renamed-while-exposed"
	_, err = restarted.acquire(ctx, contender, "worker-d")
	require.ErrorAs(t, err, new(*permitContention), "a token change leaves the stable device key occupied")
	// A result that does not echo this attempt's reference (a delayed result from
	// an earlier attempt, attributed to this lease) releases nothing.
	require.ErrorIs(t, restarted.release(ctx, next, permitEvidence{Kind: permitDeviceResult, Lease: next, Reference: "device acknowledged completion"}), errPermitEvidence)
	require.NoError(t, restarted.release(ctx, next, permitEvidence{Kind: permitDeviceResult, Lease: next, Reference: nextAttempt}))
	contender.EffectID = "effect-after-resolution"
	result, err = restarted.acquire(ctx, contender, "worker-d")
	require.NoError(t, err)
	require.NotNil(t, result.Lease)
}

func TestEffectPermitPostgresConcurrentConsumeSucceedsOnce(t *testing.T) {
	api, ctx, req := permitFixture(t)
	store := permitStore{api.RDB}
	grant, err := store.acquire(ctx, req, "worker-a")
	require.NoError(t, err)
	require.NotNil(t, grant.Lease)
	lease := *grant.Lease

	type firstConsumeKey struct{}
	firstCtx := context.WithValue(ctx, firstConsumeKey{}, true)
	resume, commit := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer commit()
	updated := make(chan int, 1)
	callbacks := api.RDB.DB(ctx).Callback().Update()
	const pause = "test:effect_permit_before_consume_commit"
	require.NoError(t, callbacks.After("gorm:update").Register(pause, func(tx *gorm.DB) {
		if tx.Error != nil || tx.Statement.Context.Value(firstConsumeKey{}) != true {
			return
		}
		if _, ok := tx.Statement.Model.(*effectPermit); !ok {
			return
		}
		var pid int
		if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			_ = tx.AddError(err)
			return
		}
		updated <- pid
		<-resume.Done()
	}))
	t.Cleanup(func() { require.NoError(t, callbacks.Remove(pause)) })

	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	workers.Go(func() { firstDone <- store.consume(firstCtx, lease) })
	firstPID := attributeAwait(t, updated)
	workers.Go(func() { secondDone <- store.consume(ctx, lease) })
	// With FOR UPDATE the second consume waits at the receipt read. Without it the
	// second reads the old reservation and waits at UPDATE. Release the first
	// transaction only after PostgreSQL has confirmed that the second is waiting.
	attributePoll(t, func() (bool, error) {
		var blocked bool
		err := api.RDB.DB(ctx).Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))
		)`, firstPID).Scan(&blocked).Error
		return blocked, err
	})
	commit()
	require.NoError(t, attributeAwait(t, firstDone))
	require.ErrorIs(t, attributeAwait(t, secondDone), errPermitState, "only the first consume may authorize handoff")
}

func TestEffectPermitPostgresHandoffClaimWaitsForRelease(t *testing.T) {
	api, ctx, req := permitFixture(t)
	store := permitStore{api.RDB}
	claimant := permitStore{newPostgresRdbManager(t)}
	grant, err := store.acquire(ctx, req, "worker")
	require.NoError(t, err)
	require.NotNil(t, grant.Lease)
	lease := *grant.Lease
	require.NoError(t, store.consume(ctx, lease))

	resume, commit := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer commit()
	updated := make(chan int, 1)
	callbacks := api.RDB.DB(ctx).Callback().Update()
	const pause = "test:effect_permit_before_release_commit"
	require.NoError(t, callbacks.After("gorm:update").Register(pause, func(tx *gorm.DB) {
		if tx.Error != nil {
			return
		}
		if _, ok := tx.Statement.Model.(*effectPermit); !ok {
			return
		}
		var pid int
		if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			_ = tx.AddError(err)
			return
		}
		updated <- pid
		<-resume.Done()
	}))
	t.Cleanup(func() { require.NoError(t, callbacks.Remove(pause)) })

	released, claimed := make(chan error, 1), make(chan error, 1)
	workers.Go(func() {
		released <- store.release(ctx, lease, permitEvidence{Kind: permitFencedDelivery, Lease: lease, Reference: "fenced before handoff"})
	})
	releasePID := attributeAwait(t, updated)
	delivered := make(chan struct{}, 1)
	workers.Go(func() {
		claimed <- claimant.handoff(ctx, lease, func(context.Context, string) error {
			delivered <- struct{}{}
			return nil
		})
	})
	// A locking read waits for the release and sees its committed state. An
	// unlocked read sees pending and waits only when trying to overwrite it.
	attributePoll(t, func() (bool, error) {
		var blocked bool
		err := api.RDB.DB(ctx).Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))
		)`, releasePID).Scan(&blocked).Error
		return blocked, err
	})
	commit()
	require.NoError(t, attributeAwait(t, released))
	claimErr := attributeAwait(t, claimed)
	require.Empty(t, delivered, "a released lease entered the adapter")
	require.ErrorIs(t, claimErr, errPermitState)
}

func TestEffectPermitPostgresHandoffFence(t *testing.T) {
	api, ctx, req := permitFixture(t)
	store := permitStore{api.RDB}
	other := permitStore{newPostgresRdbManager(t)}
	grant, err := store.acquire(ctx, req, "worker")
	require.NoError(t, err)
	require.NotNil(t, grant.Lease)
	lease := *grant.Lease
	require.NoError(t, store.consume(ctx, lease))
	fenced := permitEvidence{Kind: permitFencedDelivery, Lease: lease, Reference: "canceled before handoff"}
	result := permitEvidence{Kind: permitDeviceResult, Lease: lease, Reference: "device result"}
	require.ErrorIs(t, other.release(ctx, lease, result), errPermitState)
	foreign := fenced
	foreign.Lease.EffectID = "other-effect"
	require.ErrorIs(t, other.release(ctx, lease, foreign), errPermitEvidence)
	foreign = fenced
	foreign.Lease.Generation++
	require.ErrorIs(t, other.release(ctx, lease, foreign), errPermitEvidence)
	require.NoError(t, other.release(ctx, lease, fenced))
	second := req
	second.EffectID = "second-effect"
	grant, err = other.acquire(ctx, second, "second-worker")
	require.NoError(t, err)
	require.NotNil(t, grant.Lease)
	unexpected := func(context.Context, string) error {
		t.Error("a fenced or duplicate worker entered handoff")
		return nil
	}
	require.ErrorIs(t, store.handoff(ctx, lease, unexpected), errPermitState)

	lease = *grant.Lease
	require.NoError(t, other.consume(ctx, lease))
	fenced.Lease, result.Lease = lease, lease
	started, resume := make(chan struct{}), make(chan struct{})
	handoffCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- other.handoff(handoffCtx, lease, func(ctx context.Context, attempt string) error {
			result.Reference = attempt
			close(started)
			select {
			case <-resume:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	attributeAwait(t, started)
	require.ErrorIs(t, store.release(ctx, lease, fenced), errPermitState)
	require.ErrorIs(t, store.release(ctx, lease, result), errPermitState)
	require.ErrorIs(t, store.handoff(ctx, lease, unexpected), errPermitState)
	third := req
	third.EffectID = "effect-during-handoff"
	_, err = store.acquire(ctx, third, "third-worker")
	require.ErrorAs(t, err, new(*permitContention))
	close(resume)
	require.NoError(t, attributeAwait(t, done))
	require.ErrorIs(t, store.release(ctx, lease, fenced), errPermitState)
	require.NoError(t, store.release(ctx, lease, result))
	third.EffectID = "effect-after-handoff"
	grant, err = store.acquire(ctx, third, "third-worker")
	require.NoError(t, err)
	require.NotNil(t, grant.Lease)
}

func TestEffectPermitPostgresReplayAfterDeviceChange(t *testing.T) {
	for _, operation := range []string{"delete", "rename"} {
		t.Run(operation, func(t *testing.T) {
			api, ctx, req := permitFixture(t)
			store := permitStore{api.RDB}
			retry := permitStore{newPostgresRdbManager(t)}
			retryCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			beforeDeviceLock, proceed := make(chan struct{}), make(chan struct{})
			// The retry reaches this callback only after its first receipt query
			// missed the uncommitted insert in the other PostgreSQL session.
			require.NoError(t, retry.rdb.Database.Callback().Query().Before("gorm:query").Register("test:before_permit_device_lock", func(tx *gorm.DB) {
				if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "Device" {
					return
				}
				close(beforeDeviceLock)
				select {
				case <-proceed:
				case <-retryCtx.Done():
					_ = tx.AddError(retryCtx.Err())
				}
			}))
			type attempt struct {
				result permitResult
				err    error
			}
			done := make(chan attempt, 1)
			require.NoError(t, store.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
				grant, err := acquirePermitOn(tx, req, "original-worker")
				require.NoError(t, err)
				require.NotNil(t, grant.Lease)
				go func() {
					result, err := retry.acquire(retryCtx, req, "retry-worker")
					done <- attempt{result, err}
				}()
				attributeAwait(t, beforeDeviceLock)
				return nil
			}))
			if operation == "delete" {
				deleted, err := api.DeleteDevice(ctx, req.Device.Token)
				require.NoError(t, err)
				require.True(t, deleted)
			} else {
				require.NoError(t, api.RDB.DB(ctx).Model(&Device{}).Where("id = ?", req.Device.ID).
					UpdateColumn("token", "renamed").Error)
			}
			close(proceed)
			got := attributeAwait(t, done)
			require.NoError(t, got.err)
			require.Equal(t, permitResult{EffectID: req.EffectID, Decision: permitGranted, Replay: true}, got.result)
		})
	}
}

func TestEffectPermitPostgresEffectIdentityRace(t *testing.T) {
	api, ctx, req := permitFixture(t)
	other, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "other", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	store := permitStore{api.RDB}
	changed := req
	changed.Device = permitDevice{ID: other.ID, Token: other.Token}
	ready, done := make(chan int, 1), make(chan error, 1)
	require.NoError(t, store.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
		winner, err := acquirePermitOn(tx, req, "worker-a")
		require.NoError(t, err)
		require.NotNil(t, winner.Lease)
		go func() {
			done <- store.transaction(ctx, changed.Scope, func(otherTx *gorm.DB) error {
				var pid int
				if err := otherTx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
					return err
				}
				ready <- pid
				_, err := acquirePermitOn(otherTx, changed, "worker-b")
				return err
			})
		}()
		attributeWaitPID(t, api.RDB.DB(ctx), attributeAwait(t, ready), "transactionid")
		return nil
	}))
	require.ErrorIs(t, attributeAwait(t, done), errPermitRequestChanged,
		"a concurrent changed request must observe the committed receipt after the savepoint rolls back")
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&effectPermit{}).Where("device_id = ?", other.ID).Count(&count).Error)
	require.Zero(t, count)
}

func TestEffectPermitPostgresIdentityStorageAndPurge(t *testing.T) {
	api, ctx, req := permitFixture(t)
	store := permitStore{api.RDB}
	for _, edit := range []func(*permitRequest){
		func(r *permitRequest) { r.Scope.Incarnation.Known = false },
		func(r *permitRequest) { r.Scope.Incarnation.Epoch = time.Now().UTC() },
		func(r *permitRequest) { r.Scope.Placement.Known = false },
		func(r *permitRequest) { r.Scope.Tenant += "wrong" },
		func(r *permitRequest) { r.Device.Generation++ },
		func(r *permitRequest) { r.Device.ID++ },
		func(r *permitRequest) { r.Device.Token = "" },
	} {
		bad := req
		edit(&bad)
		got, err := store.acquire(ctx, bad, "worker-a")
		require.Error(t, err)
		require.Nil(t, got.Lease)
	}
	for range 2 {
		require.NoError(t, schema.NewEffectPermitsSchema().Migrate(api.RDB.DB(ctx)))
		require.NoError(t, schema.NewEffectPermitHandoffSchema().Migrate(api.RDB.DB(ctx)))
	}
	missing := errors.New("checked missing storage")
	err := store.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`DROP INDEX "device-management".effect_permits_one_device`).Error)
		got, err := acquirePermitOn(tx, req, "worker-a")
		require.ErrorContains(t, err, "no unique or exclusion constraint")
		require.Nil(t, got.Lease)
		return missing
	})
	require.ErrorIs(t, err, missing)
	err = store.transaction(ctx, req.Scope, func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`DROP TABLE "device-management".effect_permits`).Error)
		_, err := acquirePermitOn(tx, req, "worker-a")
		require.ErrorContains(t, err, "effect_permits")
		return missing
	})
	require.ErrorIs(t, err, missing)
	got, err := store.acquire(ctx, req, "worker-a")
	require.NoError(t, err)
	require.NotNil(t, got.Lease)
	otherTenant := core.WithTenant(ctx, req.Scope.Tenant+"b")
	var count int64
	require.NoError(t, api.RDB.DB(otherTenant).Model(&effectPermit{}).Count(&count).Error)
	require.Zero(t, count, "the scope callback hides another tenant's receipts")
	require.Error(t, store.consume(otherTenant, *got.Lease))
	otherDevice := seedConfiguredDevice(t, api, otherTenant, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	otherReq := req
	otherReq.Scope.Tenant += "b"
	otherReq.Device = permitDevice{ID: otherDevice.ID, Token: otherDevice.Token}
	otherGrant, err := store.acquire(otherTenant, otherReq, "other-worker")
	require.NoError(t, err)
	require.NotNil(t, otherGrant.Lease)
	plan, err := tenantpurge.Classify(ctx, api.RDB.DB(ctx))
	require.NoError(t, err)
	var permits []tenantpurge.Entry
	for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
		if entry.Table == (tenantpurge.Table{Schema: "device-management", Name: "effect_permits"}) {
			permits = append(permits, entry)
		}
	}
	require.Len(t, permits, 1, "purge must discover permit receipts by tenant_id")
	permitPlan := &tenantpurge.Plan{Entries: permits}
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(ctx, api.RDB.DB(ctx), plan, req.Scope.Tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = store.acquire(ctx, req, "worker-b")
	require.ErrorIs(t, err, rdb.ErrTenantPurged, "the active fence refuses even an exact replay")
	_, err = tenantpurge.Sweep(ctx, api.RDB.DB(ctx), permitPlan, req.Scope.Tenant, epoch, nil)
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&effectPermit{}).Count(&count).Error)
	require.Zero(t, count, "purge removes an outstanding reservation and its receipt")
	require.NoError(t, api.RDB.DB(otherTenant).Model(&effectPermit{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "another tenant's reservation survives the purge")
	require.NoError(t, tenantpurge.LiftFence(ctx, api.RDB.DB(ctx), plan, req.Scope.Tenant, epoch.Add(time.Second), nil))
	_, err = store.acquire(ctx, req, "worker-b")
	require.ErrorIs(t, err, errPermitIdentity, "a stale incarnation cannot reserve in its successor")
	req.Scope.Incarnation.Epoch = epoch
	got, err = store.acquire(ctx, req, "worker-b")
	require.NoError(t, err)
	require.NotNil(t, got.Lease, "the completed erasure epoch owns its own receipt namespace")
}
