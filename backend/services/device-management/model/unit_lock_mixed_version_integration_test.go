// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests here replay a v1.18 pod's statement order on a raw transaction, beside this
// release's unit writers, on the SAME device. During a rolling upgrade both run against one
// database. A v1.18 writer holds only the credential row and then lets the foreign-key check
// take KEY SHARE on the device; a unit lock that excludes KEY SHARE (FOR UPDATE) closes a
// cycle with it. unitLockStrength (NO KEY UPDATE) must not.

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

	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	// A blocked insert answers 55P03 instead of hanging the test.
	require.NoError(t, old.Exec(`SET LOCAL lock_timeout = '3s'`).Error)
	require.NoError(t, old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'dup',?,'ACCESS_TOKEN','dup-id-'||?,true)`,
		f.tenant, id, f.tenant).Error, "the v1.18 insert waited on the unit admission lock")

	// The new writer's insert of the same token now waits on the old one, which can finish.
	inserted := make(chan error, 1)
	go func() {
		inserted <- admitted.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'dup',?,'ACCESS_TOKEN','dup-id-2-'||?,true)`,
			f.tenant, id, f.tenant).Error
	}()
	waitForBlockedBackend(t, f.mgr.Database)
	require.NoError(t, old.Commit().Error)
	err := <-inserted
	require.Error(t, err)
	assert.True(t, conflict.Is(err), "the new insert should lose on the unique token, not deadlock: %v", err)
}

// A v1.18 move of a non-certificate credential locks the credential, then UPDATEs device_id,
// whose foreign-key check needs KEY SHARE on the destination. This release's move of the same
// credential to the same destination admits (locks) both devices first and then waits on the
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

	moved := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(f.ctx, "moving", &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("dst")})
		moved <- err
	}()
	waitForBlockedBackend(t, f.mgr.Database)

	require.NoError(t, old.Exec(`UPDATE "device-management".device_credentials SET device_id = ? WHERE id = ?`, dst, cred.ID).Error,
		"the v1.18 move's foreign-key check waited on the unit lock (a deadlock under FOR UPDATE)")
	require.NoError(t, old.Commit().Error)

	err = <-moved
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
// waits on it, and finds the credential moved: its first attempt rolls back and the second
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
	waitForBlockedBackend(t, f.mgr.Database)
	release()

	if err := <-moved; err != nil {
		require.ErrorIs(t, err, ErrSessionsNotEnded)
	}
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
