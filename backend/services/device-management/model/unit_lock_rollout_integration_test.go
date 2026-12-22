// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/x509"
	"errors"
	"strings"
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

			var profileID, typeID uint
			require.NoError(t, db.Model(&ProvisioningProfile{}).Where("token = ?", "pp-mv").Pluck("id", &profileID).Error)
			require.NoError(t, db.Model(&DeviceType{}).Where("token = ?", "dt-a").Pluck("id", &typeID).Error)

			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			var attempts atomic.Int32
			held, release := parkDeleteRace(t, f.api, ctx, "query", "move", func(tx *gorm.DB) bool {
				if !lockedDeviceQuery(tx) {
					return false
				}
				if !strings.Contains(tx.Statement.SQL.String(), "NOWAIT") {
					attempts.Add(1)
				}
				return true
			})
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
			// Force the legacy scan's B-first prefix independently of heap order.
			require.NoError(t, old.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE`, b).Error)
			stmt, args := legacy.sql(f, profileID, typeID)
			oldDone := make(chan error, 1)
			go func() { oldDone <- old.Exec(stmt, args...).Error }()
			// The legacy writer has taken B and waits for A, which the move holds.
			waitBlockedBy(t, f.mgr.Database, movePID, "%")
			require.True(t, rdb.IsLockNotAvailable(db.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE NOWAIT`, b).Error))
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
			require.GreaterOrEqual(t, attempts.Load(), int32(2))
			assert.Equal(t, b, after.DeviceId, "the move ran again and committed")
		})
	}
}

// Hold the gateway's first lock while a legacy insert checks its FK.
func TestGatewayAssignmentDoesNotBlockAV118InsertPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.device("gw-a")
	f.device("gw-b")
	a := pgDeviceID(t, f, "gw-a")
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	held, release := parkDeleteRace(t, f.api, ctx, "query", "gateway", lockedDeviceQuery)
	defer release()
	assigned := make(chan error, 1)
	go func() {
		_, err := f.api.AssignDeviceGateway(context.WithValue(ctx, deleteRaceRole{}, "gateway"), "gw-a", "gw-b")
		assigned <- err
	}()
	pid := deleteRacePID(t, ctx, held)
	requireNotBlockedBy(t, f.mgr.Database, pid, "%INSERT%device_credentials%", func() error {
		return f.mgr.DB(ctx).Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,'gw-tok',?,'ACCESS_TOKEN','gw-old-'||?,true)`, f.tenant, a, f.tenant).Error
	}, "the v1.18 insert's FK beside the gateway assignment")
	release()
	require.NoError(t, <-assigned)
}

// The old gateway holds A and waits for B. A legacy credential writer
// waits for A's FK while holding either the credential or a unique entry.
// The new writer must release B before the old transactions can commit.
func TestLegacyGatewayCredentialCyclePostgres(t *testing.T) {
	for _, kind := range []string{"move-edit", "token", "lookup"} {
		t.Run(kind, func(t *testing.T) {
			f := newPgFixture(t)
			f.device("og-a")
			f.device("og-b")
			a, b := pgDeviceID(t, f, "og-a"), pgDeviceID(t, f, "og-b")
			require.Less(t, a, b)
			ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
			defer cancel()
			db := f.mgr.DB(ctx)
			old := db.Begin()
			require.NoError(t, old.Error)
			defer old.Rollback()
			token, lookup := "og-tok", "og-id-"+f.tenant
			digest, err := f.api.DeviceSecretKey.AccessTokenDigest(f.tenant, lookup)
			require.NoError(t, err)
			var original *DeviceCredential
			if kind == "move-edit" {
				original = seedCredential(t, f.api, ctx, "og-b", token, lookup, true, nil)
				_, err := rdb.LockPinned[DeviceCredential](old, original.ID, "UPDATE")
				require.NoError(t, err)
			}
			deadlocks := watchDeadlocks(t, f.api)
			held, release := parkDeleteRace(t, f.api, ctx, "query", "writer", lockedDeviceQuery)
			defer release()
			resume := func() {}
			if original != nil {
				// Its refusal releases its locks. It retries only after the old pair has committed.
				_, resume = parkUnitRefusal(t, f.api, "device_credentials")
				defer resume()
			}
			writer := make(chan error, 1)
			go func() {
				wctx := context.WithValue(ctx, deleteRaceRole{}, "writer")
				if original != nil {
					var req DeviceCredentialUpdateRequest
					req.Metadata.Set, req.Metadata.Value = true, strp(`{"site":"new"}`)
					_, err := f.api.UpdateDeviceCredential(wctx, token, &req)
					writer <- err
				} else {
					req := &DeviceCredentialCreateRequest{Token: token, DeviceToken: "og-b", CredentialType: string(CredentialAccessToken), CredentialId: lookup, Enabled: true}
					if kind == "token" {
						req.CredentialId += "-other"
					} else {
						req.Token += "-other"
					}
					_, err := f.api.CreateDeviceCredential(wctx, req)
					writer <- err
				}
			}()
			writerPID := deleteRacePID(t, ctx, held)
			gateway := db.Begin()
			require.NoError(t, gateway.Error)
			defer gateway.Rollback()
			gatewayPID := unitBackend(t, gateway)
			assigned := make(chan error, 1)
			go func() {
				err := gateway.Exec(`SELECT id FROM "device-management".devices WHERE id IN (?, ?) ORDER BY id FOR UPDATE`, a, b).Error
				if err == nil {
					err = gateway.Exec(`UPDATE "device-management".devices SET gateway_id = ? WHERE id = ?`, b, a).Error
				}
				if err == nil {
					err = gateway.Commit().Error
				}
				assigned <- err
			}()
			waitBlockedBy(t, f.mgr.Database, writerPID, "%devices%FOR UPDATE%")
			legacy := make(chan error, 1)
			go func() {
				var err error
				if original != nil {
					err = old.Exec(`UPDATE "device-management".device_credentials SET device_id = ? WHERE id = ?`, a, original.ID).Error
				} else {
					err = old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id,enabled) VALUES (?,?,?,'ACCESS_TOKEN',?,true)`, f.tenant, token, a, digest).Error
				}
				if err == nil {
					err = old.Commit().Error
				}
				legacy <- err
			}()
			waitBlockedBy(t, f.mgr.Database, gatewayPID, "%device_credentials%")
			release()
			require.NoError(t, awaitResult(t, ctx, assigned, "the gateway"), "gateway")
			require.NoError(t, awaitResult(t, ctx, legacy, "the legacy write"), "legacy")
			resume()
			err = awaitResult(t, ctx, writer, "the writer")
			if original != nil {
				require.ErrorIs(t, err, errOwnersMoved)
			} else {
				// On a slow host the attempts can run out before the old pair commits.
				require.True(t, conflict.Is(err) || errors.Is(err, errDevicesBusy), "expected a refusal, got %v", err)
			}
			require.Zero(t, deadlocks.Load(), "the cycle reached the deadlock detector")
			var child Device
			require.NoError(t, db.First(&child, a).Error)
			require.Equal(t, &b, child.GatewayId)
			var rows []DeviceCredential
			require.NoError(t, db.Find(&rows).Error)
			require.Len(t, rows, 1)
			require.Equal(t, a, rows[0].DeviceId)
			require.Equal(t, token, rows[0].Token)
			if original != nil {
				require.Equal(t, original.ID, rows[0].ID)
				require.Equal(t, original.Metadata, rows[0].Metadata)
			}
		})
	}
}

// requireNotLockWaiting runs write on tx (a v1.18 statement) and fails if its backend is ever
// seen waiting on a lock before it completes.
func requireNotLockWaiting(t *testing.T, db, tx *gorm.DB, write func() error, what string) {
	t.Helper()
	pid := unitBackend(t, tx)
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

// Force the B-first prefix of an unordered legacy scan. B stays locked
// throughout all attempts. Finish the legacy statement after rollback.
func TestLaterDeviceAgainstLegacyScanPostgres(t *testing.T) {
	for _, kind := range []string{"gateway", "type", "provisioning"} {
		t.Run(kind, func(t *testing.T) {
			f := newPgFixture(t)
			f.profile("ear", ProvisionAllowNew)
			for _, token := range []string{"a", "b"} {
				_, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt-a", ProvisioningProfileToken: strp("ear")})
				require.NoError(t, err)
			}
			_, err := f.api.CreateDeviceProfile(f.ctx, &DeviceProfileCreateRequest{Token: "next"})
			require.NoError(t, err)
			a, b := pgDeviceID(t, f, "a"), pgDeviceID(t, f, "b")
			require.Less(t, a, b)
			db := f.mgr.DB(f.ctx)
			var before Device
			require.NoError(t, db.First(&before, a).Error)
			old := db.Begin()
			require.NoError(t, old.Error)
			defer old.Rollback()
			require.NoError(t, old.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE`, b).Error)
			oldPID := unitBackend(t, old)
			deadlocks := watchDeadlocks(t, f.api)
			ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				switch kind {
				case "gateway":
					_, err = f.api.AssignDeviceGateway(ctx, "a", "b")
				case "type":
					_, err = f.api.UpdateDeviceType(ctx, "dt-a", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("next")})
				case "provisioning":
					_, err = f.api.DeleteProvisioningProfile(ctx, "ear")
				}
				done <- err
			}()
			// A writer that waits for B holds A here, and the legacy statement below closes the cycle.
			blocked := blockedOrDone(t, f.mgr.Database, oldPID, done)
			finishLegacy := func() error {
				if kind == "provisioning" {
					return old.Exec(`UPDATE "device-management".devices SET expected_since = now() WHERE device_type_id = ?`, before.DeviceTypeId).Error
				}
				return old.Exec(`DELETE FROM "device-management".provisioning_profiles WHERE id = ?`, *before.ExpectedProvisioningProfileId).Error
			}
			if blocked {
				legacyErr := finishLegacy()
				_ = old.Rollback().Error
				writerErr := awaitResult(t, ctx, done, kind)
				t.Fatalf("the writer held A and waited for B: %d deadlock(s) (40P01), v1.18 error %v, writer error %v", deadlocks.Load(), legacyErr, writerErr)
			}
			busy := errDevicesBusy
			if kind == "type" {
				busy = errDeviceOfTypeBusy
			}
			require.ErrorIs(t, <-done, busy, "writer waited on later device B")
			var after Device
			require.NoError(t, db.First(&after, a).Error)
			require.Nil(t, after.GatewayId)
			require.Equal(t, before.ExpectedSince, after.ExpectedSince)
			require.Equal(t, before.ExpectedProvisioningProfileId, after.ExpectedProvisioningProfileId)
			var typ DeviceType
			require.NoError(t, db.First(&typ, before.DeviceTypeId).Error)
			require.Nil(t, typ.ProfileId)
			require.NoError(t, old.Exec(`SELECT id FROM "device-management".devices WHERE id = ? FOR NO KEY UPDATE NOWAIT`, a).Error)
			require.NoError(t, finishLegacy())
			require.NoError(t, old.Commit().Error)
			require.Zero(t, deadlocks.Load())
		})
	}
}

func TestTypeRepointFencesLowerIDJoinPostgres(t *testing.T) {
	f := newPgFixture(t)
	lower, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "lower", DeviceTypeToken: "dt-b"})
	require.NoError(t, err)
	member, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "member", DeviceTypeToken: "dt-a"})
	require.NoError(t, err)
	require.Less(t, lower.ID, member.ID)
	_, err = f.api.CreateDeviceProfile(f.ctx, &DeviceProfileCreateRequest{Token: "next"})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	// Stopped at the join fence, before the stamp.
	held, release := parkDeleteRace(t, f.api, ctx, "query", "stamp", func(tx *gorm.DB) bool {
		_, locking := tx.Statement.Clauses["FOR"]
		return locking && tx.Statement.Table == "device_types"
	})
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceType(context.WithValue(ctx, deleteRaceRole{}, "stamp"), "dt-a", &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("next")})
		done <- err
	}()
	deleteRacePID(t, ctx, held)
	db := f.mgr.DB(ctx)
	// A v1.18 retype has no application fence. Its FK must see the type lock.
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, "200ms"); err != nil {
			return err
		}
		return tx.Model(&Device{}).Where("id = ?", lower.ID).UpdateColumn("device_type_id", member.DeviceTypeId).Error
	})
	require.True(t, rdb.IsLockNotAvailable(err), "unlocked lower-ID member joined after prelock: %v", err)
	release()
	require.NoError(t, <-done)
	var after Device
	require.NoError(t, db.First(&after, member.ID).Error)
	require.True(t, after.ExpectedSince.Valid)
	require.NotEqual(t, member.ExpectedSince, after.ExpectedSince)
	moved, err := f.api.UpdateDevice(ctx, "lower", &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("dt-a")})
	require.NoError(t, err)
	require.Equal(t, member.DeviceTypeId, moved.DeviceTypeId)
	require.True(t, moved.ExpectedSince.Valid)
}

// Change the source after discovery but before the writer takes its
// dependent locks. The write is refused as stale, and the caller's next one
// must run the application guard on the new source. Falling through to the
// database trigger gives a different code.
func TestStaleBindingRechecksProtectedSourcePostgres(t *testing.T) {
	for _, kind := range []string{"repoint", "retype", "source profile"} {
		t.Run(kind, func(t *testing.T) {
			r := newPGEnforcementRig(t)
			bound, other, _ := pgEnforcementBindings(t, r)
			_, err := r.api.CreateDeviceType(r.ctx, &DeviceTypeCreateRequest{Token: "target"})
			require.NoError(t, err)
			_, err = r.api.CreateDeviceProfile(r.ctx, &DeviceProfileCreateRequest{Token: "target-profile"})
			require.NoError(t, err)
			d, err := r.api.CreateDevice(r.ctx, &DeviceCreateRequest{Token: "moving", DeviceTypeToken: other.Token})
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
			defer cancel()
			reached, resume := parkDeleteRace(t, r.api, ctx, "query", "stale", func(tx *gorm.DB) bool {
				_, typeRead := tx.Statement.Dest.(*DeviceType)
				_, many := tx.Statement.Dest.(*[]*DeviceType)
				_, locking := tx.Statement.Clauses["FOR"]
				return (typeRead || many && kind == "repoint") && !locking
			})
			defer resume()
			write := func(ctx context.Context) error {
				var err error
				if kind == "repoint" {
					_, err = r.api.UpdateDeviceType(ctx, other.Token, &DeviceTypeUpdateRequest{ProfileToken: dcgraphql.OptionalStringOf("target-profile")})
				} else {
					_, err = r.api.UpdateDevice(ctx, d.Token, &DeviceUpdateRequest{DeviceTypeToken: dcgraphql.OptionalStringOf("target")})
				}
				return err
			}
			done := make(chan error, 1)
			go func() { done <- write(context.WithValue(ctx, deleteRaceRole{}, "stale")) }()
			deleteRacePID(t, ctx, reached)
			db := r.api.RDB.DB(ctx)
			if kind == "retype" {
				require.NoError(t, db.Model(&Device{}).Where("id = ?", d.ID).UpdateColumn("device_type_id", bound.ID).Error)
			} else {
				require.NoError(t, db.Model(&DeviceType{}).Where("id = ?", other.ID).UpdateColumn("profile_id", r.profile.ID).Error)
			}
			protectReviewRig(t, r, DefaultReviewPolicySettings())
			resume()
			stale := ErrDeviceTypeMoved
			if kind == "repoint" {
				stale = ErrDeviceTypeProfileMoved
			}
			require.ErrorIs(t, <-done, stale)
			reviewErrorCode(t, write(ctx), "BREAK_GLASS_REASON_REQUIRED")
			var after Device
			require.NoError(t, db.First(&after, d.ID).Error)
			var typ DeviceType
			require.NoError(t, db.First(&typ, after.DeviceTypeId).Error)
			require.Equal(t, &r.profile.ID, typ.ProfileId)
		})
	}
}

func TestUnitTimeoutRestoresCallerPostgres(t *testing.T) {
	f := newPgFixture(t)
	for _, prior := range []string{"0", "2s", "25ms"} {
		require.NoError(t, f.mgr.DB(f.ctx).Transaction(func(tx *gorm.DB) error {
			require.NoError(t, fleetSetLockTimeout(tx, prior))
			read := func() string {
				var value string
				require.NoError(t, tx.Raw("SHOW lock_timeout").Scan(&value).Error)
				return value
			}
			require.NoError(t, boundedUnitWrite(tx, func() error {
				if prior == "25ms" {
					require.Equal(t, prior, read())
				} else {
					require.Equal(t, "100ms", read())
				}
				return nil
			}))
			require.Equal(t, prior, read())
			return nil
		}))
	}
}
