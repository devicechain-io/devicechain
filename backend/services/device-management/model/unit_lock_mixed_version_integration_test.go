// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The tests here replay a v1.18 pod's statement order on a raw transaction, beside this
// release's unit writers, on the SAME device. During a rolling upgrade both run against one
// database. A v1.18 writer holds only the credential row and then lets the foreign-key check
// take KEY SHARE on the device; a unit lock that excludes KEY SHARE (FOR UPDATE) closes a
// cycle with it. unitLockStrength (NO KEY UPDATE) must not.

// backendPID is the server process id of a transaction's connection.
func unitBackend(t *testing.T, tx *gorm.DB) int {
	t.Helper()
	return int(backendPID(t, tx))
}

// requireNotBlockedBy runs write, which is expected to complete, and fails the moment
// pg_stat_activity shows it waiting on the backend blocker, naming the wait it found. It is the
// negative control's evidence: with the unit lock at FOR UPDATE the foreign-key check of a v1.18
// insert waits on exactly that backend.
func requireNotBlockedBy(t *testing.T, db *gorm.DB, blocker int, query string, write func() error, what string) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- write() }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case err := <-done:
			require.NoError(t, err, what)
			return
		default:
		}
		if waiter := deleteRaceWaiter(db, blocker, query); waiter != 0 {
			var event string
			_ = db.Raw(`SELECT wait_event FROM pg_stat_activity WHERE pid = ?`, waiter).Scan(&event).Error
			t.Fatalf("%s: backend %d waits (%s) on backend %d", what, waiter, event, blocker)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: neither completed nor blocked by %d in 30s", what, blocker)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitBlockedBy polls until some backend waits on blocker.
func waitBlockedBy(t *testing.T, db *gorm.DB, blocker int, query string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for deleteRaceWaiter(db, blocker, query) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("nothing ever waited on backend %d", blocker)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func pgDeviceID(t *testing.T, f *pgFixture, token string) uint {
	t.Helper()
	var d Device
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("token = ?", token).Take(&d).Error)
	return d.ID
}

// A v1.18 create inserts its credential directly; its foreign-key check needs KEY SHARE on the
// device this release's create has already admitted (locked). Under FOR UPDATE the old insert
// waits on the new writer while the new writer's insert of the same token waits on the old
// insert's unique entry: 40P01. Under NO KEY UPDATE the old insert does not wait at all.
func TestUnitAdmissionDoesNotBlockAV118InsertOnTheSameDevicePostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("same")
	id := pgDeviceID(t, f, "same")
	db := f.mgr.DB(f.ctx)

	admitted := db.Begin()
	require.NoError(t, admitted.Error)
	defer admitted.Rollback()
	require.NoError(t, AdmitUnit(admitted, id, 0))
	admittedPID := unitBackend(t, admitted)

	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	requireNotBlockedBy(t, f.mgr.Database, admittedPID, "%INSERT%device_credentials%", func() error {
		return old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'dup',?,'ACCESS_TOKEN','dup-id-'||?,true)`,
			f.tenant, id, f.tenant).Error
	}, "the v1.18 insert's foreign-key check")

	// The new writer's insert of the same token now waits on the old one, which can finish.
	inserted := make(chan error, 1)
	go func() {
		inserted <- admitted.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'dup',?,'ACCESS_TOKEN','dup-id-2-'||?,true)`,
			f.tenant, id, f.tenant).Error
	}()
	waitBlockedBy(t, f.mgr.Database, unitBackend(t, old), "%INSERT%device_credentials%")
	require.NoError(t, old.Commit().Error)
	err := <-inserted
	require.Error(t, err)
	assert.False(t, rdb.IsDeadlock(err), "40P01: %v", err)
	assert.True(t, conflict.Is(err), "the new insert should lose on the unique token, not deadlock: %v", err)
}

// A v1.18 move of a non-certificate credential locks the credential, then UPDATEs device_id,
// whose foreign-key check needs KEY SHARE on the destination. This release's move of the same
// credential to the same destination admits both devices first and then yields on the
// credential. The old move must complete, and the new one must be refused as a retryable
// stale write naming nothing it did.
func TestCredentialMoveBesideAV118MoveToTheSameDestinationPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("src")
	f.device("dst")
	src, dst := pgDeviceID(t, f, "src"), pgDeviceID(t, f, "dst")
	cred, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
		Token: "moving", DeviceToken: "src", CredentialType: string(CredentialAccessToken),
		CredentialId: "moving-id-" + f.tenant, Enabled: true,
	})
	require.NoError(t, err)
	db := f.mgr.DB(f.ctx)

	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	require.NoError(t, old.Exec(`SELECT id FROM "device-management".device_credentials WHERE id = ? FOR UPDATE`, cred.ID).Error)
	refused, resume := parkUnitRefusal(t, f.api, "device_credentials")
	defer resume()

	moved := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(f.ctx, "moving", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("dst")})
		moved <- err
	}()
	awaitSignal(t, refused, "the credential lock refusal")
	err = old.Exec(`UPDATE "device-management".device_credentials SET device_id = ? WHERE id = ?`, dst, cred.ID).Error
	if rdb.IsDeadlock(err) {
		t.Fatalf("the v1.18 move was the deadlock victim (40P01): its foreign-key check waited on the unit lock: %v", err)
	}
	require.NoError(t, err, "the v1.18 move")
	require.NoError(t, old.Commit().Error)
	resume()
	err = <-moved
	require.False(t, rdb.IsDeadlock(err), "the new move was the deadlock victim (40P01): %v", err)
	require.ErrorIs(t, err, errOwnersMoved)
	require.ErrorIs(t, err, unitswap.ErrBlocked, "a caller that does not retry still fails closed")
	var stale *rdb.StaleWriteError
	require.ErrorAs(t, err, &stale, "served as the retryable stale-write refusal")
	assert.Equal(t, "STALE_WRITE", stale.Extensions()["code"])

	var after DeviceCredential
	require.NoError(t, db.Take(&after, cred.ID).Error)
	assert.Equal(t, dst, after.DeviceId)
	assert.NotEqual(t, src, after.DeviceId)
}

// countWithdrawalAttempts installs onWithdrawalAttempt for one test. act, when set, runs before
// the attempt with that index (and is the only thing the hook does besides counting).
func countWithdrawalAttempts(t *testing.T, act func(attempt int) error) (attempts *atomic.Int32, actErr func() error) {
	t.Helper()
	var n atomic.Int32
	var mu sync.Mutex
	var first error
	onWithdrawalAttempt = func(attempt int) {
		n.Add(1)
		if act == nil {
			return
		}
		if err := act(attempt); err != nil {
			mu.Lock()
			if first == nil {
				first = err
			}
			mu.Unlock()
		}
	}
	t.Cleanup(func() { onWithdrawalAttempt = nil })
	return &n, func() error { mu.Lock(); defer mu.Unlock(); return first }
}

// A profile revoke races a move of one of its credentials. The revoke read the old owner,
// yields on it, and finds the credential moved: its first attempt rolls back and the second
// disables the credential under its new owner. Exactly one withdrawal commits, and exactly one
// set of kick rows (the new owner's) is recorded under the profile.
func TestRevokeProvisionedDevicesRacingAMoveRetriesOncePostgres(t *testing.T) {
	f := newPgFixture(t)
	f.profile("pp-1", ProvisionAllowNew)
	res, err := f.register("pp-1", "SN-1", material(1))
	require.NoError(t, err)
	f.device("target")
	credToken := core.DeriveDeviceToken("SN-1", provisionedCredentialTokenPrefix)
	var profileID uint
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&ProvisioningProfile{}).Where("token = ?", "pp-1").Pluck("id", &profileID).Error)
	// Kicks are never confirmed, so the rows each committed attempt recorded stay readable.
	f.kicker.mu.Lock()
	f.kicker.up = false
	f.kicker.mu.Unlock()

	refused, resume := parkUnitRefusal(t, f.api, "devices")
	defer resume()
	attempts, _ := countWithdrawalAttempts(t, nil)
	reached, release := f.holdAfterCredentialSave(credToken)
	moved := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(f.ctx, credToken, &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("target")})
		moved <- err
	}()
	awaitSignal(t, reached, "the move to save the credential")

	type revokeResult struct {
		n   int
		err error
	}
	revoked := make(chan revokeResult, 1)
	go func() { n, err := f.api.RevokeProvisionedDevices(f.ctx, "pp-1"); revoked <- revokeResult{n, err} }()
	awaitSignal(t, refused, "profile revoke to yield on the device")
	release()

	if err := <-moved; err != nil {
		require.ErrorIs(t, err, ErrSessionsNotEnded)
	}
	resume()
	r := <-revoked
	if r.err != nil {
		require.ErrorIs(t, r.err, ErrSessionsNotEnded)
	}
	assert.Equal(t, 1, r.n, "the revoke disabled the moved credential once")
	assert.EqualValues(t, 2, attempts.Load(), "one rolled-back attempt, then one committed withdrawal")

	var after DeviceCredential
	require.NoError(t, f.api.RDB.DB(f.ctx).Where("token = ?", credToken).Take(&after).Error)
	assert.False(t, after.Enabled)
	assert.Equal(t, pgDeviceID(t, f, "target"), after.DeviceId)

	var kicked []string
	for _, k := range f.pendingKicks() {
		if k.Origin == profileID {
			kicked = append(kicked, k.DeviceToken)
		}
	}
	assert.Equal(t, []string{"target"}, kicked, "exactly the new owner's kick, once (source device %s)", res.DeviceToken)
}

// A delete races a move, so its first attempt rolls back. Before the retry the credential is
// deleted and a NEW credential is created under the same token. The retry acts on the rows the
// first attempt resolved, which are gone, so it deletes nothing; a retry that resolved the token
// again would delete the new credential, which nobody asked to delete.
func TestDeleteDeviceCredentialRetryKeepsItsIdentityPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("src")
	f.device("dst")
	first, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
		Token: "reused", DeviceToken: "src", CredentialType: string(CredentialAccessToken),
		CredentialId: "reused-1-" + f.tenant, Enabled: true,
	})
	require.NoError(t, err)

	var recreated *DeviceCredential
	attempts, actErr := countWithdrawalAttempts(t, func(attempt int) error {
		if attempt != 1 {
			return nil
		}
		if err := f.api.RDB.DB(f.ctx).Unscoped().Where("id = ?", first.ID).Delete(&DeviceCredential{}).Error; err != nil {
			return err
		}
		var err error
		recreated, err = f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
			Token: "reused", DeviceToken: "src", CredentialType: string(CredentialAccessToken),
			CredentialId: "reused-2-" + f.tenant, Enabled: true,
		})
		return err
	})

	reached, release := f.holdAfterCredentialSave("reused")
	moved := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(f.ctx, "reused", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("dst")})
		moved <- err
	}()
	awaitSignal(t, reached, "the move to save the credential")
	type deleteResult struct {
		ok  bool
		err error
	}
	deleted := make(chan deleteResult, 1)
	go func() { ok, err := f.api.DeleteDeviceCredential(f.ctx, "reused"); deleted <- deleteResult{ok, err} }()
	waitForBlockedBackend(t, f.mgr.Database)
	release()

	if err := <-moved; err != nil {
		require.ErrorIs(t, err, ErrSessionsNotEnded)
	}
	d := <-deleted
	require.NoError(t, actErr())
	require.NotNil(t, recreated, "the retry never ran")
	if d.err != nil && !errors.Is(d.err, ErrSessionsNotEnded) {
		t.Fatalf("delete: %v", d.err)
	}
	assert.False(t, d.ok, "the retry deleted something; only the original credential was asked for")
	assert.EqualValues(t, 2, attempts.Load())

	var survivors []DeviceCredential
	require.NoError(t, f.api.RDB.DB(f.ctx).Unscoped().Where("token = ?", "reused").Find(&survivors).Error)
	require.Len(t, survivors, 1, "the credential created under the reused token was deleted by a retry")
	assert.Equal(t, recreated.ID, survivors[0].ID)
}

// A delete's retry pins the exact credential IDs it read once, not an id bound: a sequence hands
// out ids in allocation order, not commit order, so a credential committed AFTER the delete's read
// can carry a LOWER id than every row the read found. Here that row is created under the same
// token with an id reserved before the original existed; a bound of "id <= the newest id read"
// would include it and delete it.
func TestDeleteDeviceCredentialRetryIgnoresALowerIdCommittedLaterPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("src")
	f.device("dst")
	src := pgDeviceID(t, f, "src")
	db := f.mgr.DB(f.ctx)
	var reserved uint
	require.NoError(t, db.Raw(`SELECT nextval(pg_get_serial_sequence('"device-management".device_credentials', 'id'))`).Scan(&reserved).Error)
	first, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
		Token: "late", DeviceToken: "src", CredentialType: string(CredentialAccessToken),
		CredentialId: "late-1-" + f.tenant, Enabled: true,
	})
	require.NoError(t, err)
	require.Less(t, reserved, first.ID)

	attempts, actErr := countWithdrawalAttempts(t, func(attempt int) error {
		if attempt != 1 {
			return nil
		}
		if err := db.Unscoped().Where("id = ?", first.ID).Delete(&DeviceCredential{}).Error; err != nil {
			return err
		}
		return db.Exec(`INSERT INTO "device-management".device_credentials
 (id,tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,?,'late',?,'ACCESS_TOKEN','late-2-'||?,true)`,
			reserved, f.tenant, src, f.tenant).Error
	})

	reached, release := f.holdAfterCredentialSave("late")
	moved := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(f.ctx, "late", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("dst")})
		moved <- err
	}()
	awaitSignal(t, reached, "the move to save the credential")
	type deleteResult struct {
		ok  bool
		err error
	}
	deleted := make(chan deleteResult, 1)
	go func() { ok, err := f.api.DeleteDeviceCredential(f.ctx, "late"); deleted <- deleteResult{ok, err} }()
	waitForBlockedBackend(t, f.mgr.Database)
	release()

	if err := <-moved; err != nil {
		require.ErrorIs(t, err, ErrSessionsNotEnded)
	}
	d := <-deleted
	require.NoError(t, actErr())
	if d.err != nil && !errors.Is(d.err, ErrSessionsNotEnded) {
		t.Fatalf("delete: %v", d.err)
	}
	assert.EqualValues(t, 2, attempts.Load(), "the retry never ran")
	assert.False(t, d.ok, "the retry deleted a credential its first read never saw")
	var survivors []DeviceCredential
	require.NoError(t, db.Unscoped().Where("token = ?", "late").Find(&survivors).Error)
	require.Len(t, survivors, 1, "the lower-id credential committed after the read was deleted")
	assert.Equal(t, reserved, survivors[0].ID)
}

// A certificate registration of a device that exists locks it before deciding. A v1.18 pod's
// credential insert on that device, in the v1.18 order (the credential row and its unique entry
// first, then the foreign-key check's KEY SHARE on the device), must not wait on the
// registration: under FOR UPDATE it does, and with the registration's own insert of the same
// token waiting on the old insert's unique entry the two close a cycle (40P01).
func TestCertificateRegistrationDoesNotBlockAV118InsertOnTheSameDevicePostgres(t *testing.T) {
	f := newPgCertFixture(t)
	leaf := f.ca.leaf(t, "SN-REG")
	res, err := f.registerLeaf(leaf)
	require.NoError(t, err)
	require.Equal(t, ProvisionCreated, res.Outcome)
	id := pgDeviceID(t, f.pgFixture, res.DeviceToken)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	held, release := parkDeleteRace(t, f.api, ctx, "query", "register", func(tx *gorm.DB) bool {
		_, locking := tx.Statement.Clauses["FOR"]
		return tx.Statement.Table == "devices" && locking
	})
	defer release()
	again := *f.pgFixture
	again.ctx = context.WithValue(f.ctx, deleteRaceRole{}, "register")
	registering := &pgCertFixture{pgFixture: &again, ca: f.ca, anchor: f.anchor}
	type regResult struct {
		res *ProvisionResult
		err error
	}
	registered := make(chan regResult, 1)
	go func() { r, err := registering.registerLeaf(leaf); registered <- regResult{r, err} }()
	regPID := deleteRacePID(t, ctx, held)

	old := f.mgr.DB(f.ctx).Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	requireNotBlockedBy(t, f.mgr.Database, regPID, "%INSERT%device_credentials%", func() error {
		return old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'v118-reg',?,'ACCESS_TOKEN','v118-reg-'||?,true)`,
			f.tenant, id, f.tenant).Error
	}, "the v1.18 insert's foreign-key check")
	require.NoError(t, old.Rollback().Error)

	release()
	r := <-registered
	require.NoError(t, r.err)
	assert.Equal(t, ProvisionReplayed, r.res.Outcome)
}

// A parent-held writer must yield even on the first device (purge can hold it).
func TestProvisioningProfileDeleteYieldsOnFirstEarmarkPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.profile("pp-del", ProvisionAllowNew)
	for _, tok := range []string{"ear-a", "ear-b"} {
		_, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: tok, DeviceTypeToken: "dt-a", ProvisioningProfileToken: strPtr("pp-del")})
		require.NoError(t, err)
	}
	a, b := pgDeviceID(t, f, "ear-a"), pgDeviceID(t, f, "ear-b")
	require.Less(t, a, b)
	db := f.mgr.DB(f.ctx)
	unit := db.Begin()
	require.NoError(t, unit.Error)
	defer unit.Rollback()
	require.NoError(t, unit.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE`, a).Error)
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	deleted, err := f.api.DeleteProvisioningProfile(ctx, "pp-del")
	require.ErrorIs(t, err, errDevicesBusy)
	require.False(t, deleted)
	require.NoError(t, unit.Commit().Error)
	deleted, err = f.api.DeleteProvisioningProfile(f.ctx, "pp-del")
	require.NoError(t, err)
	require.True(t, deleted)
	var left int64
	require.NoError(t, db.Model(&Device{}).Where("id IN ? AND expected_provisioning_profile_id IS NOT NULL", []uint{a, b}).Count(&left).Error)
	assert.Zero(t, left, "the earmarks fall back to none")
}

// A NOWAIT loser is never visible in pg_stat_activity as a waiter.
// Hold the failed attempt until the test commits its competing transaction.
// PostgreSQL releases every lock of a transaction when a statement in it fails, so
// the parked attempt holds none: this proves the yield, not what a held lock blocks.
func parkUnitRefusal(t *testing.T, api *Api, table string) (<-chan struct{}, func()) {
	t.Helper()
	reached, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	var once sync.Once
	const name = "test:park-unit-refusal"
	callbacks := api.RDB.Database.Callback().Query()
	require.NoError(t, callbacks.After("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == table && rdb.IsLockNotAvailable(tx.Error) {
			once.Do(func() {
				close(reached)
				select {
				case <-release:
				case <-time.After(15 * time.Second):
					tx.AddError(context.DeadlineExceeded)
				}
			})
		}
	}))
	t.Cleanup(func() { resume(); _ = callbacks.Remove(name) })
	return reached, resume
}

// A v1.18-shaped registration, rotation and move while a new writer holds
// the destination. The old pod does not know about replacement_generation.
func TestCredentialUnitRollingPostgres(t *testing.T) {
	f := newPgFixture(t)
	api, ctx := f.api, f.ctx
	src, dst := esimPostgresDevices(t, api, ctx)
	db := api.RDB.DB(ctx)
	const initial = "rolling-initial-0123456789abcdefghij"
	const rotated = "rolling-rotated-0123456789abcdefghij"
	require.NoError(t, db.Exec(`INSERT INTO "device-management".device_credentials
		(tenant_id,token,device_id,credential_type,credential_id,enabled)
		VALUES (?, 'rolling', ?, 'ACCESS_TOKEN', ?, true)`, f.tenant, src.ID, testTokenDigest(f.tenant, initial)).Error)
	before, err := api.AuthenticateDeviceConnect(ctx, accessToken(initial), time.Now())
	require.NoError(t, err)
	require.Equal(t, src.ID, before.ID)

	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, AdmitUnit(writer, dst.ID, 0))
	blocker := unitBackend(t, writer)
	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	waiter := unitBackend(t, old)
	require.NotEqual(t, blocker, waiter)
	require.NoError(t, old.Exec("SET LOCAL lock_timeout = '2s'").Error)
	require.NoError(t, old.Exec(`UPDATE "device-management".device_credentials SET credential_id = ? WHERE id = ?`,
		testTokenDigest(f.tenant, rotated), before.ConnectCredentialID).Error)
	done := make(chan error, 1)
	go func() {
		done <- old.Exec(`UPDATE "device-management".device_credentials SET device_id = ? WHERE id = ?`, dst.ID, before.ConnectCredentialID).Error
	}()
	if blockedOrDone(t, db, blocker, done) {
		require.Equal(t, waiter, deleteRaceWaiter(db, blocker, "%UPDATE%device_credentials%SET device_id%"))
		err := <-done
		require.Equal(t, "55P03", rdb.SQLState(err))
		t.Fatalf("v1.18 move PID %d blocked by owner PID %d: %v", waiter, blocker, err)
	}
	require.NoError(t, <-done)
	require.NoError(t, old.Commit().Error)
	require.NoError(t, writer.Commit().Error)
	_, err = api.AuthenticateDeviceConnect(ctx, accessToken(initial), time.Now())
	require.ErrorIs(t, err, ErrCredentialNotResolved)
	after, err := api.AuthenticateDeviceConnect(ctx, accessToken(rotated), time.Now())
	require.NoError(t, err)
	require.Equal(t, dst.ID, after.ID)
	got, err := api.UpdateDeviceCredential(ctx, "rolling", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(src.Token)})
	require.NoError(t, err)
	require.Nil(t, got.ReplacementGeneration)

	replacementFixture(t, f)
	swapped, err := api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: dst.Token}, "operator", time.Now())
	require.NoError(t, err)
	checkCredentialUnitMoves(t, api, ctx, src, dst, swapped.Replacement.ID)
	require.Zero(t, f.count(&PendingSessionKick{}))
	require.Zero(t, f.count(&PendingRevocationKick{}))

	// Even bypassing the new move path with a legacy UPDATE cannot
	// authenticate the NULL row at the qualified destination.
	require.NoError(t, db.Exec(`UPDATE "device-management".device_credentials SET device_id = ? WHERE id = ?`, dst.ID, got.ID).Error)
	_, err = api.AuthenticateDeviceConnect(ctx, accessToken(rotated), time.Now())
	require.ErrorIs(t, err, ErrCredentialNotResolved)
	access, err := api.AuthenticateCommandChannel(ctx, rotated, time.Now())
	require.NoError(t, err)
	require.Nil(t, access)
}

// The unlocked row is only a capture. A change after capture must not
// acquire a valid stamp from the stale copy, even if the owner is unchanged.
func TestCredentialUnitMoveChecksLockedRowPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	src, dst := esimPostgresDevices(t, f.api, f.ctx)
	_, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: dst.Token}, "operator", time.Now())
	require.NoError(t, err)
	cred := seedCredential(t, f.api, f.ctx, src.Token, "moving", "moving-credential-"+f.tenant, true, nil)
	require.NotNil(t, cred.ReplacementGeneration)
	reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "move", capturedUnit)
	defer resume()
	done := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(context.WithValue(f.ctx, deleteRaceRole{}, "move"), cred.Token,
			&DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(dst.Token)})
		done <- err
	}()
	deleteRacePID(t, f.ctx, reached)
	db := f.mgr.DB(f.ctx)
	require.NoError(t, db.Model(cred).UpdateColumn("replacement_generation", nil).Error)
	resume()
	require.ErrorIs(t, <-done, unitswap.ErrBlocked)
	var stored DeviceCredential
	require.NoError(t, db.Take(&stored, cred.ID).Error)
	require.Equal(t, src.ID, stored.DeviceId)
	require.Nil(t, stored.ReplacementGeneration)
}
