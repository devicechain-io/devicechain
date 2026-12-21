// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/x509"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/conflict"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The tests here replay a v1.18 writer that takes SEVERAL devices in no particular order
// beside this release's multi-device unit writers. A v1.18 pod's statements cannot change, so
// the new side must never hold one device while waiting for another (lockOwners).

// placeAfter makes the row of device id physically follow the row of device other, so a scan
// (a cascade, a bulk update) reaches other first. A non-HOT update (token is indexed) writes a
// new version; it is repeated until the new version lands after the other row.
func placeAfter(t *testing.T, db *gorm.DB, id, other uint) {
	t.Helper()
	for i := 0; i < 20; i++ {
		require.NoError(t, db.Exec(`UPDATE "device-management".devices SET token = token || 'x' WHERE id = ?`, id).Error)
		var behind bool
		require.NoError(t, db.Raw(`SELECT (SELECT ctid FROM "device-management".devices WHERE id = ?) >
 (SELECT ctid FROM "device-management".devices WHERE id = ?)`, id, other).Scan(&behind).Error)
		if behind {
			return
		}
	}
	t.Fatal("could not place the lower-id device physically after the higher one")
}

func lockedDeviceQuery(tx *gorm.DB) bool {
	_, locking := tx.Statement.Clauses["FOR"]
	return tx.Statement.Table == "devices" && locking
}

// A credential move from A to B (A < B) holds A and needs B. A v1.18 writer that reaches B
// first (its scan order) and then waits for A closed a cycle with a move that waited for B.
// The move takes B NOWAIT, rolls back, and runs again once A is free.
func TestCredentialMoveBesideAV118UnorderedDeviceWriterPostgres(t *testing.T) {
	for _, legacy := range []struct {
		name string
		sql  func(f *pgFixture, profileID, typeID uint) (string, []any)
	}{
		{"profile delete cascade", func(f *pgFixture, profileID, _ uint) (string, []any) {
			return `DELETE FROM "device-management".provisioning_profiles WHERE id = ?`, []any{profileID}
		}},
		{"device type re-point", func(f *pgFixture, _, typeID uint) (string, []any) {
			return `UPDATE "device-management".devices SET expected_since = now() WHERE device_type_id = ?`, []any{typeID}
		}},
	} {
		t.Run(legacy.name, func(t *testing.T) {
			f := newPgFixture(t)
			f.profile("pp-mv", ProvisionAllowNew)
			for _, tok := range []string{"mv-a", "mv-b"} {
				_, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: tok, DeviceTypeToken: "dt-a", ProvisioningProfileToken: strPtr("pp-mv")})
				require.NoError(t, err)
			}
			a, b := pgDeviceID(t, f, "mv-a"), pgDeviceID(t, f, "mv-b")
			require.Less(t, a, b)
			// A manual credential carries no profile, so the profile delete is not refused.
			_, err := f.api.CreateDeviceCredential(f.ctx, &DeviceCredentialCreateRequest{
				Token: "mv", DeviceToken: "mv-a", CredentialType: string(CredentialAccessToken),
				CredentialId: "mv-id-" + f.tenant, Enabled: true,
			})
			require.NoError(t, err)
			db := f.mgr.DB(f.ctx)
			placeAfter(t, db, a, b)
			var profileID, typeID uint
			require.NoError(t, db.Model(&ProvisioningProfile{}).Where("token = ?", "pp-mv").Pluck("id", &profileID).Error)
			require.NoError(t, db.Model(&DeviceType{}).Where("token = ?", "dt-a").Pluck("id", &typeID).Error)

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			held, release := parkDeleteRace(t, f.api, ctx, "query", "move", lockedDeviceQuery)
			defer release()
			moved := make(chan error, 1)
			go func() {
				_, err := f.api.UpdateDeviceCredential(context.WithValue(f.ctx, deleteRaceRole{}, "move"), "mv",
					&DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf("mv-b")})
				moved <- err
			}()
			movePID := deleteRacePID(t, ctx, held)

			old := db.Begin()
			require.NoError(t, old.Error)
			defer old.Rollback()
			stmt, args := legacy.sql(f, profileID, typeID)
			oldDone := make(chan error, 1)
			go func() { oldDone <- old.Exec(stmt, args...).Error }()
			// The legacy writer has taken B and waits for A, which the move holds.
			waitBlockedBy(t, f.mgr.Database, movePID, "%")
			release()

			oldErr := <-oldDone
			if rdb.IsDeadlock(oldErr) {
				t.Fatalf("the v1.18 %s was the deadlock victim (40P01): the move waited for B while holding A: %v", legacy.name, oldErr)
			}
			require.NoError(t, oldErr)
			require.NoError(t, old.Commit().Error)

			err = <-moved
			if rdb.IsDeadlock(err) {
				t.Fatalf("the move was the deadlock victim (40P01): %v", err)
			}
			if err != nil {
				require.ErrorIs(t, err, ErrSessionsNotEnded)
			}
			var after DeviceCredential
			require.NoError(t, db.Where("token = ?", "mv").Take(&after).Error)
			assert.Equal(t, b, after.DeviceId, "the move ran again and committed")
		})
	}
}

// Astra's three-transaction cycle, with this release's gateway assignment: a unit writer (a
// credential create) holds B and will wait on a v1.18 create's token on A; the assignment holds
// A and waits for B. Under FOR UPDATE the v1.18 create's foreign-key check waited for the
// assignment on A, closing the cycle. Under NO KEY UPDATE it does not wait at all.
func TestGatewayAssignmentDoesNotBlockAV118InsertPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("gw-a")
	f.device("gw-b")
	a, b := pgDeviceID(t, f, "gw-a"), pgDeviceID(t, f, "gw-b")
	require.Less(t, a, b)
	db := f.mgr.DB(f.ctx)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	held, release := parkDeleteRace(t, f.api, ctx, "query", "create", lockedDeviceQuery)
	defer release()
	created := make(chan error, 1)
	go func() {
		_, err := f.api.CreateDeviceCredential(context.WithValue(f.ctx, deleteRaceRole{}, "create"), &DeviceCredentialCreateRequest{
			Token: "gw-tok", DeviceToken: "gw-b", CredentialType: string(CredentialAccessToken),
			CredentialId: "gw-new-" + f.tenant, Enabled: true,
		})
		created <- err
	}()
	createPID := deleteRacePID(t, ctx, held)

	assigned := make(chan error, 1)
	go func() { _, err := f.api.AssignDeviceGateway(f.ctx, "gw-a", "gw-b"); assigned <- err }()
	waitBlockedBy(t, f.mgr.Database, createPID, "%")
	gatewayPID := deleteRaceWaiter(f.mgr.Database, createPID, "%")
	require.NotZero(t, gatewayPID)

	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	requireNotBlockedBy(t, f.mgr.Database, gatewayPID, "%INSERT%device_credentials%", func() error {
		return old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'gw-tok',?,'ACCESS_TOKEN','gw-old-'||?,true)`,
			f.tenant, a, f.tenant).Error
	}, "the v1.18 insert's foreign-key check beside the gateway assignment")
	require.NoError(t, old.Commit().Error)

	release()
	err := <-created
	require.Error(t, err)
	assert.False(t, rdb.IsDeadlock(err), "40P01: %v", err)
	assert.True(t, conflict.Is(err), "the new create loses on the token: %v", err)
	err = <-assigned
	assert.False(t, rdb.IsDeadlock(err), "the assignment was the deadlock victim (40P01): %v", err)
	require.NoError(t, err)
}

// The same cycle with a v1.18 gateway assignment (FOR UPDATE on both devices) cannot be broken
// from this release's side without moving the credential insert ahead of the unit lock. It is a
// rolling-upgrade-only window that needs an old-pod assignment of A and B and two creates of the
// SAME credential token on A (old pod) and B (new pod) at once. The outcome is bounded:
// Postgres aborts exactly one of the three with 40P01 and the other two finish. This test pins
// that outcome and reports the victim.
func TestGatewayV118AssignmentCycleIsABoundedDeadlockPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("og-a")
	f.device("og-b")
	a, b := pgDeviceID(t, f, "og-a"), pgDeviceID(t, f, "og-b")
	require.Less(t, a, b)
	db := f.mgr.DB(f.ctx)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	held, release := parkDeleteRace(t, f.api, ctx, "query", "create", lockedDeviceQuery)
	defer release()
	created := make(chan error, 1)
	go func() {
		_, err := f.api.CreateDeviceCredential(context.WithValue(f.ctx, deleteRaceRole{}, "create"), &DeviceCredentialCreateRequest{
			Token: "og-tok", DeviceToken: "og-b", CredentialType: string(CredentialAccessToken),
			CredentialId: "og-new-" + f.tenant, Enabled: true,
		})
		created <- err
	}()
	createPID := deleteRacePID(t, ctx, held)

	gateway := db.Begin()
	require.NoError(t, gateway.Error)
	defer gateway.Rollback()
	gatewayPID := backendPID(t, gateway)
	var gatewayErr atomic.Value
	gatewayDone := make(chan struct{})
	go func() {
		defer close(gatewayDone)
		err := gateway.Exec(`SELECT id FROM "device-management".devices WHERE id IN (?, ?) ORDER BY id FOR UPDATE`, a, b).Error
		if err == nil {
			err = gateway.Exec(`UPDATE "device-management".devices SET gateway_id = ? WHERE id = ?`, b, a).Error
		}
		if err == nil {
			err = gateway.Commit().Error
		}
		gatewayErr.Store(errBox{err})
	}()
	waitBlockedBy(t, f.mgr.Database, createPID, "%")

	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	oldErr := make(chan error, 1)
	go func() {
		err := old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'og-tok',?,'ACCESS_TOKEN','og-old-'||?,true)`,
			f.tenant, a, f.tenant).Error
		if err == nil {
			err = old.Commit().Error
		}
		oldErr <- err
	}()
	waitBlockedBy(t, f.mgr.Database, gatewayPID, "%INSERT%device_credentials%")
	release()

	results := map[string]error{"new create": <-created, "v1.18 create": <-oldErr}
	<-gatewayDone
	results["v1.18 gateway assignment"] = gatewayErr.Load().(errBox).err
	var victims []string
	for who, err := range results {
		if rdb.IsDeadlock(err) {
			victims = append(victims, who)
		} else if err != nil && !(who == "new create" && conflict.Is(err)) {
			t.Errorf("%s: %v", who, err)
		}
	}
	require.Len(t, victims, 1, "exactly one transaction is aborted with 40P01: %v", results)
	t.Logf("deadlock victim: %s", victims[0])
}

type errBox struct{ err error }

// requireNotLockWaiting runs write on tx (a v1.18 statement) and fails if its backend is ever
// seen waiting on a lock before it completes.
func requireNotLockWaiting(t *testing.T, db, tx *gorm.DB, write func() error, what string) {
	t.Helper()
	pid := backendPID(t, tx)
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
		var waiting string
		_ = db.Raw(`SELECT COALESCE(wait_event_type, '') FROM pg_stat_activity WHERE pid = ?`, pid).Scan(&waiting).Error
		if waiting == "Lock" {
			t.Fatalf("%s: backend %d waits on a lock the renewal completion holds", what, pid)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: did not complete in 30s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Renewal completion holds the device while the broker confirms admission. A v1.18 credential
// insert on that device must pass its foreign-key check meanwhile: the device is locked at the
// unit strength, not FOR UPDATE.
func TestX509RenewalCompletionDoesNotBlockAV118InsertPostgres(t *testing.T) {
	f := newPgCertFixture(t)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{Enabled: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err)
	first := newPki(t, f.ca, pkiOpts{cn: "renew-fk", notAfter: time.Now().Add(time.Hour)})
	_, err = f.registerLeaf(first)
	require.NoError(t, err)
	next := reissueLeaf(t, f.ca, first, first.cert.Subject.CommonName)
	_, err = f.registerLeaf(next)
	require.NoError(t, err)
	now := time.Now()
	found, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(next.cert), now)
	require.NoError(t, err)
	require.True(t, found.RenewalPending)
	verified, err := x509trust.VerifyClientChain(f.ca.cert, []*x509.Certificate{next.cert}, now)
	require.NoError(t, err)

	db := f.mgr.DB(f.ctx)
	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	confirmed := false
	err = f.api.CompleteX509Renewal(f.ctx, found, verified, now, nil, func(context.Context) error {
		confirmed = true
		requireNotLockWaiting(t, f.mgr.Database, old, func() error {
			return old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'renew-v118',?,'ACCESS_TOKEN','renew-v118-'||?,true)`,
				f.tenant, found.Device.ID, f.tenant).Error
		}, "the v1.18 insert's foreign-key check during renewal completion")
		return nil
	})
	require.NoError(t, err)
	require.True(t, confirmed, "the completion never reached its confirmation")
	require.NoError(t, old.Rollback().Error)
}

// A device type re-point bulk-updates every device of the type in scan order. With the
// higher-id device physically first, it took B and waited for A while a unit writer held A
// and waited for B: 40P01. The re-point now locks the type's devices in ascending id order
// first.
func TestDeviceTypeRepointLocksItsDevicesInIdOrderPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("rp-a")
	f.device("rp-b")
	a, b := pgDeviceID(t, f, "rp-a"), pgDeviceID(t, f, "rp-b")
	require.Less(t, a, b)
	_, err := f.api.CreateDeviceProfile(f.ctx, &DeviceProfileCreateRequest{Token: "rp-profile"})
	require.NoError(t, err)
	db := f.mgr.DB(f.ctx)
	placeAfter(t, db, a, b)

	unit := db.Begin()
	require.NoError(t, unit.Error)
	defer unit.Rollback()
	require.NoError(t, unit.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE`, a).Error)
	unitPID := backendPID(t, unit)

	repointed := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceType(f.ctx, "dt-a", &DeviceTypeUpdateRequest{
			ProfileToken: dcgraphql.OptionalString{Set: true, Value: strp("rp-profile")}})
		repointed <- err
	}()
	waitBlockedBy(t, f.mgr.Database, unitPID, "%")

	err = unit.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE`, b).Error
	if rdb.IsDeadlock(err) {
		t.Fatalf("the unit writer was the deadlock victim (40P01): the re-point held the higher-id device: %v", err)
	}
	require.NoError(t, err, "the unit writer's second lock")
	require.NoError(t, unit.Commit().Error)
	err = <-repointed
	if rdb.IsDeadlock(err) {
		t.Fatalf("the re-point was the deadlock victim (40P01): %v", err)
	}
	require.NoError(t, err)
}
