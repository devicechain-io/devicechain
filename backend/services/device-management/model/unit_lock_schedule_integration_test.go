// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The schedules here run a real v1.18 transaction beside this release's writer, and count
// deadlocks on EVERY statement of the pool: a writer that was the victim retries, so its
// result alone would hide the cycle.

// watchDeadlocks counts the 40P01 any statement of the fixture's pool is answered with.
func watchDeadlocks(t *testing.T, api *Api) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	const name = "test:watch-deadlocks"
	see := func(tx *gorm.DB) {
		if rdb.IsDeadlock(tx.Error) {
			n.Add(1)
		}
	}
	cb := api.RDB.Database.Callback()
	require.NoError(t, cb.Query().After("*").Register(name, see))
	require.NoError(t, cb.Create().After("*").Register(name, see))
	require.NoError(t, cb.Update().After("*").Register(name, see))
	require.NoError(t, cb.Delete().After("*").Register(name, see))
	require.NoError(t, cb.Raw().After("*").Register(name, see))
	t.Cleanup(func() {
		_ = cb.Query().Remove(name)
		_ = cb.Create().Remove(name)
		_ = cb.Update().Remove(name)
		_ = cb.Delete().Remove(name)
		_ = cb.Raw().Remove(name)
	})
	return &n
}

// blockedOrDone waits until the writer returned (blocked=false) or its backend waits on blocker.
func blockedOrDone(t *testing.T, db *gorm.DB, blocker int, done chan error) (blocked bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if len(done) != 0 {
			return false
		}
		if deleteRaceWaiter(db, blocker, "%") != 0 {
			return true
		}
		if time.Now().After(deadline) {
			t.Fatalf("the writer neither returned nor waited on backend %d", blocker)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func awaitResult(t *testing.T, ctx context.Context, done <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		t.Fatalf("%s did not finish: %v", what, ctx.Err())
		return nil
	}
}

// A v1.18 re-point holds the profile a type or device is bound to NOW and is about to write that
// row. A writer that read an older binding locked the row first and met the current profile in
// the database trigger, which closed the cycle. It must be refused as stale, before the trigger,
// and the same call must succeed once the caller has reread.
func TestStaleBindingBesideAV118RepointPostgres(t *testing.T) {
	for _, kind := range []string{"repoint", "retype"} {
		t.Run(kind, func(t *testing.T) {
			f := newPgFixture(t)
			ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
			defer cancel()
			for _, p := range []string{"current", "target"} {
				_, err := f.api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: p})
				require.NoError(t, err)
			}
			bound, err := f.api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "bound", ProfileToken: strp("current")})
			require.NoError(t, err)
			d, err := f.api.CreateDevice(ctx, &DeviceCreateRequest{Token: "moving", DeviceTypeToken: "dt-a"})
			require.NoError(t, err)
			current := bound.ProfileId
			require.NotNil(t, current)
			deadlocks := watchDeadlocks(t, f.api)

			reached, resume := parkDeleteRace(t, f.api, ctx, "query", "stale", func(tx *gorm.DB) bool {
				_, typeRead := tx.Statement.Dest.(*DeviceType)
				_, many := tx.Statement.Dest.(*[]*DeviceType)
				_, locking := tx.Statement.Clauses["FOR"]
				return (typeRead || many) && !locking
			})
			defer resume()
			write := func(ctx context.Context) error {
				var err error
				if kind == "repoint" {
					_, err = f.api.UpdateDeviceType(ctx, "dt-a", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("target")})
				} else {
					_, err = f.api.UpdateDevice(ctx, "moving", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("dt-b")})
				}
				return err
			}
			done := make(chan error, 1)
			go func() { done <- write(context.WithValue(ctx, deleteRaceRole{}, "stale")) }()
			deleteRacePID(t, ctx, reached)

			// The binding changes after the writer read it.
			db := f.mgr.DB(ctx)
			if kind == "repoint" {
				require.NoError(t, db.Model(&DeviceType{}).Where("id = ?", d.DeviceTypeId).UpdateColumn("profile_id", *current).Error)
			} else {
				require.NoError(t, db.Model(&Device{}).Where("id = ?", d.ID).UpdateColumn("device_type_id", bound.ID).Error)
			}
			old := db.Begin()
			require.NoError(t, old.Error)
			defer old.Rollback()
			oldPID := unitBackend(t, old)
			require.NoError(t, old.Exec(`SELECT id FROM "device-management".device_profiles WHERE id = ? FOR NO KEY UPDATE`, *current).Error)
			resume()
			// Without the check on the binding it waits here, in the trigger, holding the row.
			blockedOrDone(t, f.mgr.Database, oldPID, done)
			if kind == "repoint" {
				err = old.Exec(`UPDATE "device-management".device_types SET updated_at = now() WHERE id = ?`, d.DeviceTypeId).Error
			} else {
				err = old.Exec(`UPDATE "device-management".devices SET expected_since = now() WHERE device_type_id = ?`, bound.ID).Error
			}
			require.False(t, rdb.IsDeadlock(err), "the v1.18 re-point was the deadlock victim: %v", err)
			require.NoError(t, err)
			require.NoError(t, old.Commit().Error)
			stale := ErrDeviceTypeMoved
			if kind == "repoint" {
				stale = ErrDeviceTypeProfileMoved
			}
			require.ErrorIs(t, awaitResult(t, ctx, done, kind), stale)
			require.NoError(t, write(ctx), "the same call after a reread")
			require.Zero(t, deadlocks.Load(), "a writer that locked the row before its current profile was a deadlock victim")

			var after Device
			require.NoError(t, db.Preload("DeviceType").First(&after, d.ID).Error)
			if kind == "repoint" {
				require.NotNil(t, after.DeviceType.ProfileId)
				require.NotEqual(t, *current, *after.DeviceType.ProfileId)
			} else {
				require.Equal(t, "dt-b", after.DeviceType.Token)
			}
		})
	}
}

// The bound applies to the wait, and it ends with the transaction: the pooled connection keeps
// its own setting after a commit AND after a refusal rolled the attempt back.
func TestUnitTimeoutIsTransactionLocalPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("owner")
	id := pgDeviceID(t, f, "owner")
	held, _ := holdDeviceRow(t, f.api, f.ctx, id)
	defer held.Rollback()
	require.NoError(t, f.mgr.DB(f.ctx).Connection(func(conn *gorm.DB) error {
		pid := unitBackend(t, conn)
		show := func() string {
			var v string
			require.NoError(t, conn.Raw("SHOW lock_timeout").Scan(&v).Error)
			require.Equal(t, pid, unitBackend(t, conn), "same pooled connection")
			return v
		}
		require.Equal(t, "0", show())
		require.NoError(t, conn.Transaction(func(tx *gorm.DB) error {
			return boundedUnitWrite(tx, func() error { return tx.Exec("SELECT 1").Error })
		}))
		require.Equal(t, "0", show())
		start := time.Now()
		err := conn.Transaction(func(tx *gorm.DB) error {
			return boundedUnitWrite(tx, func() error {
				return tx.Exec(`UPDATE "device-management".devices SET name = 'x' WHERE id = ?`, id).Error
			})
		})
		waited := time.Since(start)
		require.True(t, rdb.IsLockNotAvailable(err), "got %v", err)
		require.GreaterOrEqual(t, waited, 100*time.Millisecond)
		require.Less(t, waited, 900*time.Millisecond, "the refusal must come before the one-second deadlock check")
		require.Equal(t, "0", show())
		return nil
	}))
}

// Cancelling the caller ends the write in a lock wait and between two attempts.
func TestUnitRetryHonoursCancellationPostgres(t *testing.T) {
	for _, at := range []string{"wait", "backoff"} {
		t.Run(at, func(t *testing.T) {
			f := newPgFixture(t)
			f.device("owner")
			cred := seedCredential(t, f.api, f.ctx, "owner", "pin", "pin-0123456789abcdefghij-"+f.tenant, true, nil)
			id := pgDeviceID(t, f, "owner")
			held := f.mgr.DB(f.ctx).Begin()
			require.NoError(t, held.Error)
			defer held.Rollback()
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			var attempts atomic.Int32
			require.NoError(t, f.api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:count-attempts", func(tx *gorm.DB) {
				if lockedDeviceQuery(tx) {
					attempts.Add(1)
				}
			}))
			t.Cleanup(func() { _ = f.api.RDB.Database.Callback().Query().Remove("test:count-attempts") })
			refused, resume := parkUnitRefusal(t, f.api, "device_credentials")
			defer resume()
			table, row := "devices", id
			if at == "backoff" {
				table, row = "device_credentials", cred.ID
			}
			require.NoError(t, held.Exec(`SELECT id FROM "device-management".`+table+` WHERE id = ? FOR UPDATE`, row).Error)
			done := make(chan error, 1)
			go func() {
				var req DeviceCredentialUpdateRequest
				req.Metadata.Set, req.Metadata.Value = true, strp(`{"site":"new"}`)
				_, err := f.api.UpdateDeviceCredential(ctx, "pin", &req)
				done <- err
			}()
			if at == "wait" {
				waitBlockedBy(t, f.mgr.Database, unitBackend(t, held), "%devices%")
			} else {
				awaitSignal(t, refused, "the credential refusal")
			}
			cancel()
			resume()
			bound, stop := context.WithTimeout(f.ctx, 5*time.Second)
			defer stop()
			require.ErrorIs(t, awaitResult(t, bound, done, "the cancelled edit"), context.Canceled)
			require.EqualValues(t, 1, attempts.Load(), "no attempt after the cancellation")
			require.NoError(t, held.Rollback().Error)
			var after DeviceCredential
			require.NoError(t, f.mgr.DB(f.ctx).First(&after, cred.ID).Error)
			require.Equal(t, cred.Metadata, after.Metadata)
		})
	}
}

// Between two attempts the child is deleted and re-created under its token. The retry works on
// the device its first attempt resolved, so the new one is left alone.
func TestGatewayRetryKeepsItsDevicePostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("a")
	f.device("b")
	a, b := pgDeviceID(t, f, "a"), pgDeviceID(t, f, "b")
	require.Less(t, a, b)
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	db := f.mgr.DB(ctx)
	var first Device
	require.NoError(t, db.First(&first, a).Error)
	other := db.Begin()
	require.NoError(t, other.Error)
	defer other.Rollback()
	require.NoError(t, other.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR UPDATE`, b).Error)
	refused, resume := parkUnitRefusal(t, f.api, "devices")
	defer resume()
	done := make(chan error, 1)
	go func() { _, err := f.api.AssignDeviceGateway(ctx, "a", "b"); done <- err }()
	awaitSignal(t, refused, "the assignment to yield on the gateway")
	// The refusal aborted the attempt's transaction, so PostgreSQL has already released its first
	// device. The attempt is parked here until the child is another device under the same token.
	require.NoError(t, other.Exec(`DELETE FROM "device-management".devices WHERE id = ?`, a).Error)
	// The deletion quarantines the token. End the quarantine, as its expiry does, so it can be reused.
	require.NoError(t, other.Exec(`DELETE FROM "device-management".device_token_tombstones WHERE tenant_id = ? AND token = 'a'`, f.tenant).Error)
	require.NoError(t, other.Exec(`INSERT INTO "device-management".devices (created_at, updated_at, tenant_id, token, device_type_id)
 VALUES (now(), now(), ?, 'a', ?)`, f.tenant, first.DeviceTypeId).Error)
	require.NoError(t, other.Commit().Error)
	resume()
	require.ErrorIs(t, awaitResult(t, ctx, done, "the assignment"), gorm.ErrRecordNotFound)
	var fresh Device
	require.NoError(t, db.Where("token = ?", "a").Take(&fresh).Error)
	require.NotEqual(t, a, fresh.ID)
	require.Nil(t, fresh.GatewayId, "the retry followed the reused token")
}

// Between two attempts the unit is swapped. A create prepared for the outgoing unit is refused;
// its retry does not read the new generation.
func TestCredentialRetryKeepsItsGenerationPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "unit")
	other := seedReplacementDevice(t, f.api, f.ctx, "other")
	db := f.mgr.DB(f.ctx)
	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	require.NoError(t, old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'busy',?,'ACCESS_TOKEN','busy-'||?,true)`, f.tenant, other.ID, f.tenant).Error)

	held, release := parkDeleteRace(t, f.api, f.ctx, "query", "create", lockedDeviceQuery)
	defer release()
	created := make(chan error, 1)
	go func() {
		_, err := f.api.CreateDeviceCredential(context.WithValue(f.ctx, deleteRaceRole{}, "create"), &DeviceCredentialCreateRequest{
			Token: "busy", DeviceToken: d.Token, CredentialType: string(CredentialAccessToken),
			CredentialId: "prepared-0123456789abcdefghij-" + f.tenant, Enabled: true})
		created <- err
	}()
	pid := deleteRacePID(t, f.ctx, held)
	swapped := make(chan error, 1)
	go func() {
		_, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now())
		swapped <- err
	}()
	waitBlockedBy(t, f.mgr.Database, pid, "%devices%")
	release()
	require.ErrorIs(t, awaitResult(t, f.ctx, created, "the create"), unitswap.ErrBlocked)
	require.NoError(t, awaitResult(t, f.ctx, swapped, "the swap"))
	require.NoError(t, old.Rollback().Error)
	var n int64
	require.NoError(t, db.Model(&DeviceCredential{}).Where("token = ?", "busy").Count(&n).Error)
	require.Zero(t, n)
}

// A create behind a gateway holds the gateway while it claims its aliases. An alias another
// transaction has not committed yet refuses it, instead of holding the gateway for as long.
func TestCreateBehindAGatewayBoundsItsAliasWaitPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("gw")
	f.device("holder")
	db := f.mgr.DB(f.ctx)
	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	require.NoError(t, old.Create(&DeviceAlias{DeviceId: pgDeviceID(t, f, "holder"), Scheme: "lorawan.deveui", Value: "70B3D57ED0000001"}).Error)
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	_, err := f.api.CreateDevice(ctx, &DeviceCreateRequest{Token: "child", DeviceTypeToken: "dt-a", GatewayToken: strp("gw"),
		Aliases: &[]DeviceAliasInput{{Scheme: "lorawan.deveui", Value: "70B3D57ED0000001"}}})
	require.ErrorIs(t, err, errDevicesBusy)
	var n int64
	require.NoError(t, db.Model(&Device{}).Where("token = ?", "child").Count(&n).Error)
	require.Zero(t, n)
}
