// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestReplacementSlotPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	api, ctx := f.api, f.ctx
	pool, err := f.mgr.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	a := seedReplacementDevice(t, api, ctx, "first")
	b := seedReplacementDevice(t, api, ctx, "second")
	c := seedReplacementDevice(t, api, ctx, "pending")
	bearer := "outgoing-credential-" + f.tenant
	seedCredential(t, api, ctx, b.Token, "old", bearer, true, nil)
	op, err := api.prepareUnit(ctx, c, "tech", nil, nil)
	require.NoError(t, err)
	var prepared UnitReplacement
	require.NoError(t, operationRow(f.mgr.DB(ctx), op.binding()).Take(&prepared).Error)
	peer := NewApi(&rdb.RdbManager{Database: f.mgr.Database.WithContext(ctx)})
	peer.DeviceSecretKey, peer.Replacement = api.DeviceSecretKey, testBoundary{}
	resume := func() error {
		_, err := peer.ResumeReplacement(ctx, &DeviceReplaceRequest{DeviceToken: c.Token}, "tech", time.Now(), op.binding())
		return err
	}
	independent := newPgFixture(t)
	replacementFixture(t, independent)
	seedReplacementDevice(t, independent.api, independent.ctx, "independent")

	broker := handoffqual.ArmCheckpoint(handoffqual.AtWire)
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	api.Replacement = testBoundary{clear: func(unitswap.Binding) error {
		return broker.Hit(attempt, handoffqual.Mark{Point: handoffqual.AtWire})
	}}
	done := make(chan error, 1)
	go func() {
		_, err := api.ReplaceDevice(attempt, &DeviceReplaceRequest{DeviceToken: a.Token}, "tech", time.Now())
		done <- err
	}()
	require.NoError(t, broker.Wait(ctx))
	require.Equal(t, 1, pool.Stats().InUse)
	_, err = independent.api.ReplaceDevice(independent.ctx, &DeviceReplaceRequest{DeviceToken: "independent"}, "tech", time.Now())
	require.NoError(t, err)

	// An ordinary request can use the last connection. Keep it checked out
	// afterwards to prove even the first lookup cannot queue behind it.
	read, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	devices, err := api.DevicesByToken(read, []string{b.Token})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	before := pool.Stats().WaitCount
	_, err = peer.ReplaceDevice(read, &DeviceReplaceRequest{DeviceToken: b.Token}, "tech", time.Now())
	require.ErrorIs(t, err, ErrReplacementBusy)
	require.Equal(t, before, pool.Stats().WaitCount)
	require.NoError(t, conn.Close())
	require.ErrorIs(t, resume(), ErrReplacementBusy)
	_, err = peer.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: b.Token}, "tech", time.Now())
	require.ErrorIs(t, err, ErrReplacementBusy)

	require.EqualValues(t, 2, f.count(&UnitReplacement{}))
	live, err := api.AuthenticateDeviceConnect(ctx, accessToken(bearer), time.Now())
	require.NoError(t, err)
	require.True(t, live.ConnectUnit.Checked)
	require.False(t, live.ConnectUnit.Pending)
	var unchanged UnitReplacement
	require.NoError(t, operationRow(f.mgr.DB(ctx), op.binding()).Take(&unchanged).Error)
	require.Equal(t, prepared, unchanged)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.NoError(t, resume())
}

func TestReplacementSlotReleasePostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "panic")
	swap := func() error {
		_, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now())
		return err
	}
	var pending unitswap.Binding
	f.api.Replacement = testBoundary{clear: func(b unitswap.Binding) error {
		pending = b
		panic("broker")
	}}
	require.PanicsWithValue(t, "broker", func() { _ = swap() })
	f.api.Replacement = testBoundary{drain: unitswap.ErrUnavailable}
	resume := func() error {
		_, err := f.api.ResumeReplacement(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "tech", time.Now(), pending)
		return err
	}
	require.ErrorIs(t, resume(), unitswap.ErrUnavailable)
	f.api.Replacement = testBoundary{reply: func(r unitswap.Receipt) (unitswap.Receipt, error) {
		// A resume owns the slot through post-commit release as well.
		_, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: "absent"}, "tech", time.Now())
		require.ErrorIs(t, err, ErrReplacementBusy)
		return r, nil
	}}
	require.NoError(t, resume())
	f.api.Replacement = testBoundary{}
	require.NoError(t, swap())
}

// Concurrent attempts now compete for the same outgoing generation.
// Race retries from two pools so the database fence still has to arbitrate.
func TestReplaceDeviceConcurrentOnPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.api.SessionKicker = nil
	f.api.Replacement = testBoundary{}
	ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
	defer cancel()
	d := seedReplacementDevice(t, f.api, ctx, "replacement-race")
	seedCredential(t, f.api, ctx, d.Token, "original", "original-bearer-0123456789abcdefghij", true, nil)
	op, err := f.api.prepareUnit(ctx, d, "operator", nil, nil)
	require.NoError(t, err)
	require.NoError(t, f.api.exchangeUnit(ctx, op))
	peer := NewApi(newPostgresRdbManager(t))
	peer.DeviceSecretKey, peer.Replacement = f.api.DeviceSecretKey, testBoundary{}
	tx, waiting := holdDeviceRow(t, f.api, ctx, d.ID)
	const writers = 20
	type attempt struct {
		result *DeviceReplaceResult
		err    error
	}
	attempts := make(chan attempt, writers)
	for i := range writers {
		writer := []*Api{f.api, peer}[i%2]
		go func() {
			// Not the operator who prepared it.
			result, err := writer.ResumeReplacement(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "second", time.Now(), op.binding())
			attempts <- attempt{result, err}
		}()
	}
	waiting()
	require.NoError(t, tx.Commit().Error)
	wins := 0
	for range writers {
		got := <-attempts
		if errors.Is(got.err, ErrReplacementBusy) {
			continue
		}
		if got.err != nil {
			require.ErrorIs(t, got.err, unitswap.ErrBlocked)
		} else if got.result.NewCredential != nil {
			wins++
		}
	}
	require.Equal(t, 1, wins)
	var journal []DeviceReplacement
	db := f.api.RDB.DB(ctx)
	require.NoError(t, db.Where("device_id = ?", d.ID).Find(&journal).Error)
	require.Len(t, journal, 1)
	require.Equal(t, "second", journal[0].Actor)
	var kept UnitReplacement
	require.NoError(t, operationRow(db, op.binding()).Take(&kept).Error)
	require.Equal(t, "operator", kept.Actor)
	var audited int64
	require.NoError(t, db.Model(&rdb.AuditEvent{}).Where("table_name LIKE ? AND operation = ? AND actor = ? AND entity_label LIKE ?",
		"%unit_replacements", "update", "second", "%"+op.Operation).Count(&audited).Error)
	require.Positive(t, audited)
	other := core.WithTenant(ctx, f.tenant+"-other")
	_, err = f.api.ResumeReplacement(other, &DeviceReplaceRequest{DeviceToken: d.Token}, "second", time.Now(), op.binding())
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	require.Equal(t, []string{"original"}, journal[0].RetiredCredentialTokenList())
	var live []DeviceCredential
	require.NoError(t, db.Where("device_id = ? AND enabled", d.ID).Find(&live).Error)
	require.Len(t, live, 1)
	require.Equal(t, journal[0].NewCredentialToken, live[0].Token)
}

func TestReplacementOldWriterVetoPostgres(t *testing.T) {
	mgr := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcunit%d", time.Now().UnixNano()), schema.Migrations)
	api := NewApi(mgr)
	api.DeviceSecretKey = testSecretKey
	api.Replacement = testBoundary{}
	ctx := core.WithTenant(t.Context(), "one")
	d := seedReplacementDevice(t, api, ctx, "old")
	seedCredential(t, api, ctx, d.Token, "original", "original-bearer-0123456789abcdefghij", true, nil)
	db := mgr.DB(ctx)
	op, err := api.prepareUnit(ctx, d, "operator", nil, nil)
	require.NoError(t, err)
	sys := mgr.Database.WithContext(core.WithSystemContext(ctx))
	for range 2 {
		require.NoError(t, schema.NewUnitReplacementSchema().Migrate(sys))
	}
	// A legacy transaction retires the credential then journals. Even a
	// guessed operation name and transaction stamp cannot replace owner ACKs.
	attempt := func(name, stamp bool) {
		t.Helper()
		err := db.Transaction(func(tx *gorm.DB) error {
			if _, err := rdb.LockPinned[Device](tx, d.ID, "UPDATE"); err != nil {
				return err
			}
			if name {
				require.NoError(t, tx.Exec("SELECT set_config('devicechain.replacement_operation', ?, true)", op.Operation).Error)
			}
			if stamp {
				require.NoError(t, operationRow(tx, op.binding()).Update("qualified_xid", gorm.Expr("pg_current_xact_id()::text")).Error)
			}
			require.NoError(t, tx.Model(&DeviceCredential{}).Where("device_id = ?", d.ID).Update("enabled", false).Error)
			return tx.Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES (?, ?, clock_timestamp(),'[]','incoming','ACCESS_TOKEN')`, d.TenantId, d.ID).Error
		})
		require.Equal(t, "23514", rdb.SQLState(err), "legacy credential change committed or failed for the wrong reason: %v", err)
		var cred DeviceCredential
		require.NoError(t, db.Where("device_id = ?", d.ID).Take(&cred).Error)
		require.True(t, cred.Enabled)
	}
	attempt(false, false)
	// A session that switches ordinary triggers off (replication role replica) is still vetoed.
	replica := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("SET LOCAL session_replication_role = replica").Error)
		require.NoError(t, tx.Model(&DeviceCredential{}).Where("device_id = ?", d.ID).Update("enabled", false).Error)
		return tx.Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES (?, ?, clock_timestamp(),'[]','incoming','ACCESS_TOKEN')`, d.TenantId, d.ID).Error
	})
	require.Equal(t, "23514", rdb.SQLState(replica), "a replica-role writer bypassed the veto: %v", replica)
	require.NoError(t, schema.CheckUnitVeto(sys))
	for _, weaker := range []string{"DISABLE TRIGGER", "ENABLE TRIGGER", "ENABLE REPLICA TRIGGER"} {
		require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`ALTER TABLE "device-management".device_replacements ` + weaker + ` block_unprepared_replacement`).Error; err != nil {
				return err
			}
			require.Error(t, schema.CheckUnitVeto(tx), weaker)
			return tx.Exec(`ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement`).Error
		}))
	}
	// Drift ENABLE ALWAYS cannot repair: another event, or the function gone. The check answers
	// with the repair (never a regprocedure cast error), and the documented repair, deleting the
	// one migration row and re-running the chain, restores the veto.
	for _, drift := range []string{
		`CREATE OR REPLACE TRIGGER block_unprepared_replacement BEFORE UPDATE ON "device-management".device_replacements
 FOR EACH ROW EXECUTE FUNCTION "device-management".block_unprepared_replacement()`,
		`DROP FUNCTION "device-management".block_unprepared_replacement() CASCADE`,
	} {
		require.NoError(t, sys.Exec(drift).Error)
		err := schema.CheckUnitVeto(sys)
		require.Error(t, err, drift)
		require.Contains(t, err.Error(), `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033'`)
		deleted := sys.Exec(`DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033'`)
		require.NoError(t, deleted.Error)
		require.EqualValues(t, 1, deleted.RowsAffected)
		require.NoError(t, mgr.ExecuteInitialize(context.Background()))
		require.NoError(t, schema.CheckUnitVeto(sys), "the repair did not restore the veto after %s", drift)
	}
	attempt(true, true)
	require.NoError(t, api.exchangeUnit(ctx, op))
	attempt(false, false)
	attempt(true, false)
	attempt(false, true)
	result, err := api.ResumeReplacement(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now(), op.binding())
	require.NoError(t, err)
	var saved UnitReplacement
	require.NoError(t, operationRow(db, op.binding()).Take(&saved).Error)
	require.Equal(t, result.Replacement.ID, *saved.Generation)
	require.NotNil(t, saved.CommandsReleased)
	require.NotNil(t, saved.UpdatesReleased)
	attemptReplay := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("SELECT set_config('devicechain.replacement_operation', ?, true)", op.Operation).Error)
		require.NoError(t, operationRow(tx, op.binding()).Update("qualified_xid", gorm.Expr("pg_current_xact_id()::text")).Error)
		return tx.Exec(`INSERT INTO "device-management".device_replacements
 (tenant_id,device_id,occurred_time,retired_credential_tokens,new_credential_token,new_credential_type)
 VALUES (?, ?, clock_timestamp(),'[]','next','ACCESS_TOKEN')`, d.TenantId, d.ID).Error
	})
	require.Equal(t, "23514", rdb.SQLState(attemptReplay))
}

// Use the same lock barriers as the deletion races. A named writer parks
// on its own connection, without any timing assumption about prepare.
func replacementFixture(t *testing.T, f *pgFixture) {
	t.Helper()
	f.ctx = core.WithTenant(t.Context(), f.tenant)
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	t.Cleanup(cancel)
	f.ctx = ctx
	f.api.Replacement = testBoundary{}
	f.api.SessionKicker = nil
}

func capturedUnit(tx *gorm.DB) bool {
	_, ok := tx.Statement.Dest.(*unitDevice)
	return ok
}

func TestReplacementClaimAcrossClosurePostgres(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		for _, release := range []bool{false, true} {
			t.Run(fmt.Sprintf("reopen=%t/released=%t", reopen, release), func(t *testing.T) {
				f := newPgFixture(t)
				replacementFixture(t, f)
				d := seedReplacementDevice(t, f.api, f.ctx, "possession")
				if reopen {
					_, err := f.api.InitiateDeviceClaim(f.ctx, &DeviceClaimInitiateRequest{DeviceToken: d.Token, ClaimSecret: "original"})
					require.NoError(t, err)
					ok, err := f.api.CancelDeviceClaim(f.ctx, d.Token)
					require.NoError(t, err)
					require.True(t, ok)
				}
				reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "init", capturedUnit)
				defer resume()
				done := make(chan error, 1)
				go func() {
					_, err := f.api.InitiateDeviceClaim(context.WithValue(f.ctx, deleteRaceRole{}, "init"), &DeviceClaimInitiateRequest{DeviceToken: d.Token, ClaimSecret: "late"})
					done <- err
				}()
				deleteRacePID(t, f.ctx, reached)
				op, err := f.api.prepareUnit(f.ctx, d, "operator", nil, nil)
				require.NoError(t, err)
				if release {
					_, err = f.api.ResumeReplacement(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now(), op.binding())
					require.NoError(t, err)
				}
				resume()
				err = <-done
				var claims []DeviceClaim
				require.NoError(t, f.mgr.DB(f.ctx).Where("device_id = ?", d.ID).Find(&claims).Error)
				if reopen {
					require.Len(t, claims, 1)
					require.Equal(t, string(ClaimStatusCanceled), claims[0].Status, "stale reopen")
				} else {
					require.Empty(t, claims, "stale insert")
				}
				require.ErrorIs(t, err, unitswap.ErrBlocked)
			})
		}
	}
}

func TestReplacementClaimWriterFirstPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "first")
	reached, resume := parkDeleteRace(t, f.api, f.ctx, "create", "first", func(tx *gorm.DB) bool {
		return strings.HasSuffix(tx.Statement.Table, "device_claims")
	})
	defer resume()
	done := make(chan error, 1)
	go func() {
		_, err := f.api.InitiateDeviceClaim(context.WithValue(f.ctx, deleteRaceRole{}, "first"), &DeviceClaimInitiateRequest{DeviceToken: d.Token, ClaimSecret: "first"})
		done <- err
	}()
	pid := deleteRacePID(t, f.ctx, reached)
	swap := make(chan error, 1)
	go func() {
		_, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now())
		swap <- err
	}()
	require.Eventually(t, func() bool { return deleteRaceWaiter(f.mgr.DB(f.ctx), pid, "%devices%FOR UPDATE%") != 0 }, 5*time.Second, 10*time.Millisecond)
	resume()
	require.NoError(t, <-done)
	require.NoError(t, <-swap)
	claim, err := f.api.DeviceClaimByDeviceToken(f.ctx, d.Token)
	require.NoError(t, err)
	require.Equal(t, string(ClaimStatusCanceled), claim.Status, "claim survived closure")
	require.False(t, claim.ClaimSecretDigest.Valid)
}

func TestReplacementSettlementPostgres(t *testing.T) {
	for _, winner := range []string{"swap", "reopen", "redemption"} {
		t.Run(winner, func(t *testing.T) {
			f := newPgFixture(t)
			replacementFixture(t, f)
			d := seedReplacementDevice(t, f.api, f.ctx, "owned")
			ct := &CustomerType{}
			ct.Token = "type"
			db := f.mgr.DB(f.ctx)
			require.NoError(t, db.Create(ct).Error)
			_, err := f.api.CreateCustomer(f.ctx, &CustomerCreateRequest{Token: "customer", CustomerTypeToken: ct.Token})
			require.NoError(t, err)
			_, err = f.api.EnsureAssignmentType(f.ctx)
			require.NoError(t, err)
			_, err = f.api.InitiateDeviceClaim(f.ctx, &DeviceClaimInitiateRequest{DeviceToken: d.Token, ClaimSecret: "proof"})
			require.NoError(t, err)
			// The relationship type is resolved only after verification.
			reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "redeem", func(tx *gorm.DB) bool {
				return strings.HasSuffix(tx.Statement.Table, "entity_relationship_types")
			})
			defer resume()
			done := make(chan error, 1)
			go func() {
				_, err := f.api.ClaimDevice(context.WithValue(f.ctx, deleteRaceRole{}, "redeem"), &DeviceClaimRequest{DeviceToken: d.Token, ClaimSecret: "proof", CustomerToken: "customer"}, time.Now())
				done <- err
			}()
			deleteRacePID(t, f.ctx, reached)
			if winner == "redemption" {
				resume()
				require.NoError(t, <-done)
			}
			if winner == "reopen" {
				_, err = f.api.InitiateDeviceClaim(f.ctx, &DeviceClaimInitiateRequest{DeviceToken: d.Token, ClaimSecret: "other"})
			} else {
				_, err = f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now())
			}
			require.NoError(t, err)
			var before, after []PendingOwnershipFact
			facts := func(out *[]PendingOwnershipFact) { require.NoError(t, db.Where("device_id = ?", d.ID).Find(out).Error) }
			facts(&before)
			var late error
			if winner != "redemption" {
				resume()
				late = <-done
			}
			facts(&after)
			var edges int64
			require.NoError(t, db.Model(&EntityRelationship{}).Where("source_id = ? AND target_type = ?", d.ID, "customer").Count(&edges).Error)
			claim, err := f.api.DeviceClaimByDeviceToken(f.ctx, d.Token)
			require.NoError(t, err)
			if winner == "redemption" {
				require.EqualValues(t, 1, edges)
				require.Len(t, after, 1)
				require.Equal(t, string(ClaimStatusClaimed), claim.Status)
			} else {
				require.Zero(t, edges, "late redemption created ownership")
				require.Equal(t, before, after, "late redemption queued ownership")
				if winner == "swap" {
					require.Empty(t, after)
					require.ErrorIs(t, late, unitswap.ErrBlocked)
				} else {
					require.ErrorIs(t, late, ErrClaimNotOpen)
				}
			}
		})
	}
}

func TestReplacementResetAcrossPreparePostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "reset")
	reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "reset", capturedUnit)
	defer resume()
	done := make(chan error, 1)
	go func() {
		ctx := operatorWithDeviceAuthority(context.WithValue(f.ctx, deleteRaceRole{}, "reset"), auth.DeviceWrite)
		_, err := f.api.ResetDeviceCertificates(ctx, d.Token)
		done <- err
	}()
	deleteRacePID(t, f.ctx, reached)
	_, err := f.api.prepareUnit(f.ctx, d, "operator", nil, nil)
	require.NoError(t, err)
	resume()
	err = <-done
	require.Zero(t, f.count(&DeviceCertificateReset{}), "stale reset committed")
	require.ErrorIs(t, err, unitswap.ErrBlocked)
}

func TestReplacementCertificateSettlementPostgres(t *testing.T) {
	f := newPgCertFixture(t)
	replacementFixture(t, f.pgFixture)
	_, err := f.api.SetProvisioningProfileRenewal(f.ctx, "pp-x", X509RenewalPolicyInput{Enabled: dcgraphql.OptionalBoolOf(true), RetireOnFirstUse: dcgraphql.OptionalBoolOf(true)})
	require.NoError(t, err)
	leaf := newPki(t, f.ca, pkiOpts{cn: "enrollment", notAfter: time.Now().Add(time.Hour)})
	result, err := f.registerLeaf(leaf)
	require.NoError(t, err)
	next := reissueLeaf(t, f.ca, leaf, "enrollment")
	_, err = f.registerLeaf(next)
	require.NoError(t, err)
	pending, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(next.cert), time.Now())
	require.NoError(t, err)
	require.True(t, pending.RenewalPending)
	verified, err := x509trust.VerifyClientChain(f.ca.cert, []*x509.Certificate{next.cert}, time.Now())
	require.NoError(t, err)
	d := pending.Device
	db := f.mgr.DB(f.ctx)
	require.NoError(t, markDeviceCertificateReset(db, d, time.Now()))
	claim, err := f.api.InitiateDeviceClaim(f.ctx, &DeviceClaimInitiateRequest{DeviceToken: result.DeviceToken, ClaimSecret: "original"})
	require.NoError(t, err)
	require.NoError(t, db.Model(claim).UpdateColumn("claim_secret", "old-pod").Error)
	op, err := f.api.prepareUnit(f.ctx, d, "operator", nil, nil)
	require.NoError(t, err)
	check := func(committed bool) {
		t.Helper()
		var stored DeviceClaim
		require.NoError(t, db.Take(&stored, claim.ID).Error)
		state, err := f.api.claimSecretOf(f.ctx, &stored)
		require.NoError(t, err)
		require.Equal(t, !committed, state.legacy.Valid, "legacy proof")
		require.Equal(t, !committed, state.storedDigest.Valid, "proof digest")
		require.Equal(t, !committed, stored.Status == string(ClaimStatusOpen))
		require.Equal(t, !committed, f.count(&DeviceCertificateReset{}) == 1, "reset authorization")
		var pin DeviceCredential
		require.NoError(t, db.Take(&pin, pending.CredentialId).Error)
		require.False(t, pin.Enabled)
		require.Equal(t, !committed, pin.CertificateRenewalPending, "disabled pending pin")
		var history DeviceCertificateRenewal
		require.NoError(t, db.Take(&history, pending.CredentialId).Error)
		require.Equal(t, committed, history.SupersededAt.Valid)
		require.False(t, history.FirstUsedAt.Valid)
		var old DeviceCredential
		require.NoError(t, db.Take(&old, history.PredecessorCredentialId).Error)
		require.Equal(t, !committed, old.Enabled)
	}
	// Fail after cleanup, retirement and mint, just before journal insertion.
	fail := errors.New("injected journal failure")
	creates := db.Callback().Create()
	const hook = "test:fail-replacement"
	require.NoError(t, creates.Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*DeviceReplacement); ok {
			tx.AddError(fail)
		}
	}))
	swap := func() (*DeviceReplaceResult, error) {
		return f.api.ResumeReplacement(f.ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now(), op.binding())
	}
	_, err = swap()
	require.NoError(t, creates.Remove(hook))
	require.ErrorIs(t, err, fail)
	check(false)
	require.EqualValues(t, 2, f.count(&DeviceCredential{}))
	swapped, err := swap()
	require.NoError(t, err)
	check(true)
	require.ErrorIs(t, f.api.CompleteX509Renewal(f.ctx, pending, verified, time.Now(), nil, confirmX509TestAdmission), unitswap.ErrBlocked)
	_, err = f.registerLeaf(next)
	require.Error(t, err)
	_, err = f.registerLeaf(leaf)
	require.Error(t, err)
	_, err = f.api.ResetDeviceCertificates(operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite), d.Token)
	require.NoError(t, err)
	fresh := newPki(t, f.ca, pkiOpts{cn: "enrollment", notAfter: time.Now().Add(time.Hour)})
	adopted, err := f.registerLeaf(fresh)
	require.NoError(t, err)
	require.Equal(t, ProvisionAdopted, adopted.Outcome)
	renewed := reissueLeaf(t, f.ca, fresh, "enrollment")
	_, err = f.registerLeaf(renewed)
	require.NoError(t, err)
	found, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(renewed.cert), time.Now())
	require.NoError(t, err)
	verified, err = x509trust.VerifyClientChain(f.ca.cert, []*x509.Certificate{renewed.cert}, time.Now())
	require.NoError(t, err)
	require.NoError(t, f.api.CompleteX509Renewal(f.ctx, found, verified, time.Now(), nil, confirmX509TestAdmission))
	var pin DeviceCredential
	require.NoError(t, db.Take(&pin, found.CredentialId).Error)
	require.Equal(t, &swapped.Replacement.ID, pin.ReplacementGeneration)
	require.ErrorIs(t, refuseRetiredCertificate(db, d.TenantId, x509trust.Fingerprint(fresh.cert)), errProvisioningRetiredCertificate)
}

func TestReplacementEnableOrderPostgres(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			f := newPgFixture(t)
			replacementFixture(t, f)
			api, ctx := f.api, f.ctx
			d, other := esimPostgresDevices(t, api, ctx)
			first := seedCredential(t, api, ctx, d.Token, "first", "first-credential-"+f.tenant, true, nil)
			late := seedCredential(t, api, ctx, d.Token, "late", "later-credential-"+f.tenant, false, nil)
			swap := func(ctx context.Context) (*DeviceReplaceResult, error) {
				return api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now())
			}
			b, err := swap(ctx)
			require.NoError(t, err)
			db := f.mgr.DB(ctx)
			require.Equal(t, &b.Replacement.ID, b.NewCredential.ReplacementGeneration)
			enable := func() error {
				_, err := api.UpdateDeviceCredential(ctx, late.Token, &DeviceCredentialUpdateRequest{Enabled: dcgraphql.OptionalBoolOf(true)})
				return err
			}
			require.ErrorIs(t, enable(), unitswap.ErrBlocked)
			_, err = api.UpdateDeviceCredential(ctx, late.Token, &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(other.Token)})
			require.ErrorIs(t, err, unitswap.ErrBlocked)
			require.NoError(t, db.Model(first).Update("enabled", true).Error) // legacy writer
			type result struct {
				r   *DeviceReplaceResult
				err error
			}
			done := make(chan result, 1)
			start := func() {
				go func() {
					r, err := swap(context.WithValue(ctx, deleteRaceRole{}, "swap"))
					done <- result{r, err}
				}()
			}
			if legacy {
				// The legacy writer holds the second pin and will need the journal.
				// The swap must not hold that journal yet.
				tx := db.Begin()
				require.NoError(t, tx.Error)
				defer tx.Rollback()
				_, err := rdb.LockPinned[DeviceCredential](tx, late.ID, "UPDATE")
				require.NoError(t, err)
				refused, resume := parkUnitRefusal(t, api, "device_credentials")
				defer resume()
				start()
				awaitSignal(t, refused, "swap to yield on the legacy pin")
				require.NoError(t, tx.Model(late).Update("enabled", true).Error)
				require.NoError(t, tx.Commit().Error)
				resume()
			} else {
				reached, resume := parkDeleteRace(t, api, ctx, "query", "swap", func(tx *gorm.DB) bool {
					_, locked := tx.Statement.Clauses["FOR"]
					return locked && strings.HasSuffix(tx.Statement.Table, "unit_replacements")
				})
				defer resume()
				start()
				pid := deleteRacePID(t, ctx, reached)
				enabled := make(chan error, 1)
				go func() { enabled <- enable() }()
				require.Eventually(t, func() bool { return deleteRaceWaiter(db, pid, "%devices%FOR NO KEY UPDATE%") != 0 }, 5*time.Second, 10*time.Millisecond, "enable must wait on the device")
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return tx.Exec(`SELECT id FROM "device-management".device_credentials WHERE id = ? FOR UPDATE NOWAIT`, late.ID).Error
				}), "enable took a credential lock before admission")
				resume()
				require.ErrorIs(t, <-enabled, unitswap.ErrBlocked)
			}
			c := <-done
			require.NoError(t, c.err)
			var live []DeviceCredential
			require.NoError(t, db.Where("device_id = ? AND enabled", d.ID).Find(&live).Error)
			require.Len(t, live, 1)
			require.Equal(t, c.r.NewCredential.ID, live[0].ID)
			require.Equal(t, &c.r.Replacement.ID, live[0].ReplacementGeneration)
			require.Greater(t, c.r.Replacement.ID, b.Replacement.ID)
		})
	}
}

func TestReplacementRepointRecreationPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	a, b := esimPostgresDevices(t, f.api, f.ctx)
	pin := seedCredential(t, f.api, f.ctx, a.Token, "move", "move-credential-"+f.tenant, true, nil)
	reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "move", capturedUnit)
	defer resume()
	done := make(chan error, 1)
	go func() {
		_, err := f.api.UpdateDeviceCredential(context.WithValue(f.ctx, deleteRaceRole{}, "move"), pin.Token, &DeviceCredentialUpdateRequest{DeviceToken: dcgraphql.OptionalStringOf(b.Token)})
		done <- err
	}()
	deleteRacePID(t, f.ctx, reached)
	ok, err := f.api.DeleteDevice(f.ctx, b.Token)
	require.NoError(t, err)
	require.True(t, ok)
	recreated := recreateDeviceAfterTokenQuarantine(t, f.api, f.ctx, &DeviceCreateRequest{Token: b.Token, DeviceTypeToken: "modem"})
	require.NotEqual(t, b.ID, recreated.ID)
	resume()
	require.ErrorIs(t, <-done, gorm.ErrRecordNotFound)
	var stored DeviceCredential
	require.NoError(t, f.mgr.DB(f.ctx).Take(&stored, pin.ID).Error)
	require.Equal(t, a.ID, stored.DeviceId)
}

func TestReplacementCompatibilityPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "rolling")
	db := f.mgr.DB(f.ctx)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	for range 2 {
		require.NoError(t, schema.NewCredentialReplacementGenerationSchema().Migrate(sys))
	}
	old := db.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	require.NoError(t, old.Exec(`INSERT INTO "device-management".device_credentials
 (tenant_id,token,device_id,credential_type,credential_id) VALUES (?,'legacy',?,'ACCESS_TOKEN','legacy-id')`, f.tenant, d.ID).Error, "v1.18 insert")
	// The old insert's FK holds KEY SHARE. Use a different device so
	// the new writer can take FOR UPDATE on a separate connection.
	fresh := seedReplacementDevice(t, f.api, f.ctx, "fresh")
	stamped := seedCredential(t, f.api, f.ctx, fresh.Token, "stamped", "stamped-credential-"+f.tenant, true, nil)
	require.NoError(t, old.Commit().Error)
	var rows []DeviceCredential
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Nil(t, rows[0].ReplacementGeneration)
	require.Equal(t, stamped.ID, rows[1].ID)
	require.Equal(t, new(uint), rows[1].ReplacementGeneration)
	result, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: fresh.Token}, "operator", time.Now())
	require.NoError(t, err)
	rotated, err := f.api.UpdateDeviceCredential(f.ctx, result.NewCredential.Token, &DeviceCredentialUpdateRequest{CredentialId: dcgraphql.OptionalStringOf("rotated-credential-" + f.tenant)})
	require.NoError(t, err)
	require.Equal(t, &result.Replacement.ID, rotated.ReplacementGeneration)
}

func TestReplacementScopedGatePostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d, other := esimPostgresDevices(t, f.api, f.ctx)
	// Model the owner table on one connection only. DM never migrates
	// this table or reaches into another area's schema.
	claims := &auth.Claims{Tenant: f.tenant, ScopeAnchors: []string{"customer:mine"}}
	ctx := auth.WithClaims(f.ctx, claims)
	require.NoError(t, f.mgr.DB(ctx).Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`CREATE TEMP TABLE unit_admission_gates (tenant_id varchar(128), device_id bigint, generation bigint, operation text, closed_at timestamptz, released_at timestamptz, expected bigint, PRIMARY KEY(tenant_id,device_id)) ON COMMIT DROP`).Error)
		mine := unitswap.ResolvedUnit{Tenant: d.TenantId, DeviceID: d.ID, Anchors: []string{"customer:mine"}}
		require.ErrorIs(t, unitswap.AdmitResolved(tx.WithContext(auth.WithClaims(t.Context(), claims)), mine), unitswap.ErrBlocked)
		foreign := mine
		foreign.Tenant = "foreign"
		require.ErrorIs(t, unitswap.AdmitResolved(tx, foreign), unitswap.ErrBlocked)
		theirs := unitswap.ResolvedUnit{Tenant: other.TenantId, DeviceID: other.ID, Anchors: []string{"customer:other"}}
		require.ErrorIs(t, unitswap.AdmitResolved(tx, theirs), unitswap.ErrBlocked)
		var n int64
		count := func(want int64) {
			require.NoError(t, tx.WithContext(f.ctx).Model(&unitswap.Gate{}).Count(&n).Error)
			require.Equal(t, want, n)
		}
		count(0)
		require.NoError(t, unitswap.AdmitResolved(tx, mine))
		count(1)
		require.ErrorIs(t, tx.Model(&unitswap.Gate{}).Count(&n).Error, auth.ErrScopeUnsupported)
		return nil
	}))
}

func TestReplacementCancelObservedVersionPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "cancel")
	initiate := func(secret string) {
		t.Helper()
		_, err := f.api.InitiateDeviceClaim(f.ctx, &DeviceClaimInitiateRequest{DeviceToken: d.Token, ClaimSecret: secret})
		require.NoError(t, err)
	}
	initiate("old")
	reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "cancel", func(tx *gorm.DB) bool {
		return strings.HasSuffix(tx.Statement.Table, "device_claims")
	})
	defer resume()
	type result struct {
		changed bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		changed, err := f.api.CancelDeviceClaim(context.WithValue(f.ctx, deleteRaceRole{}, "cancel"), d.Token)
		done <- result{changed, err}
	}()
	deleteRacePID(t, f.ctx, reached)
	initiate("fresh")
	resume()
	stale := <-done
	require.NoError(t, stale.err)
	require.False(t, stale.changed, "cancel spent a later proof")
	_, err := f.api.prepareUnit(f.ctx, d, "operator", nil, nil)
	require.NoError(t, err)
	changed, err := f.api.CancelDeviceClaim(f.ctx, d.Token)
	require.NoError(t, err)
	require.True(t, changed, "explicit withdrawal must work while prepared")
}

func TestReplacementKnownEnrollmentPostgres(t *testing.T) {
	f := newPgCertFixture(t)
	replacementFixture(t, f.pgFixture)
	first := f.ca.leaf(t, "known")
	res, err := f.registerLeaf(first)
	require.NoError(t, err)
	operator := operatorWithDeviceAuthority(f.ctx, auth.DeviceWrite)
	_, err = f.api.ResetDeviceCertificates(operator, res.DeviceToken)
	require.NoError(t, err)
	// Hold A's JIT after resolving the existing device. Give B a fresh
	// reset so a missing generation check would let A consume it.
	reached, resume := parkDeleteRace(t, f.api, f.ctx, "query", "jit", capturedUnit)
	defer resume()
	profiles, err := f.api.X509ProfileAnchors(f.ctx)
	require.NoError(t, err)
	verified, err := x509trust.VerifyClientChain(f.ca.cert, []*x509.Certificate{first.cert}, time.Now())
	require.NoError(t, err)
	req := &ProvisionRequest{Profile: profiles[0].Profile, Certificate: &X509Registration{
		Leaf: first.cert, NotAfter: verified.NotAfter, AnchorId: f.anchor.ID, AnchorFingerprint: f.anchor.FingerprintSha256, Verified: verified}}
	done := make(chan error, 1)
	go func() {
		_, err := f.api.ProvisionDevice(context.WithValue(f.ctx, deleteRaceRole{}, "jit"), req)
		done <- err
	}()
	deleteRacePID(t, f.ctx, reached)
	b, err := f.api.ReplaceDevice(f.ctx, &DeviceReplaceRequest{DeviceToken: res.DeviceToken}, "operator", time.Now())
	require.NoError(t, err)
	_, err = f.api.ResetDeviceCertificates(operator, res.DeviceToken)
	require.NoError(t, err)
	resume()
	require.ErrorIs(t, <-done, unitswap.ErrBlocked)
	require.EqualValues(t, 1, f.count(&DeviceCertificateReset{}))
	fresh := f.ca.leaf(t, "known")
	_, err = f.registerLeaf(fresh)
	require.NoError(t, err)
	found, err := f.api.ResolveX509Connect(f.ctx, x509trust.Fingerprint(fresh.cert), time.Now())
	require.NoError(t, err)
	require.Equal(t, b.Replacement.ID, found.unitGeneration)
}

func TestCommandUnitSnapshotAcrossReplacementPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.api.Replacement = testBoundary{}
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	d := seedReplacementDevice(t, f.api, ctx, "snapshot")
	kind := seedRelType(t, f.api, ctx, f.tenant, "tracked", true)
	edge := seedEdge(t, f.api, ctx, f.tenant, "assigned", d.ID, kind, "customer", "old")
	var generation uint
	queries := f.mgr.Database.Callback().Query()
	const hook = "test:replace-after-unit-read"
	require.NoError(t, queries.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]unitDevice); !ok || generation != 0 {
			return
		}
		swap, err := f.api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: d.Token}, "operator", time.Now())
		require.NoError(t, err)
		generation = swap.Replacement.ID
		require.NoError(t, f.mgr.DB(ctx).Model(edge).Update("target_token", "new").Error)
	}))
	t.Cleanup(func() { require.NoError(t, queries.Remove(hook)) })
	before, err := f.api.CommandUnits(ctx, []string{d.Token}, "reboot", nil)
	require.NoError(t, err)
	require.Positive(t, generation)
	require.Equal(t, unitswap.ResolvedUnit{Tenant: f.tenant, DeviceID: d.ID, Anchors: []string{"customer:old"}}, *before[0].Unit)
	after, err := f.api.CommandUnits(ctx, []string{d.Token}, "reboot", nil)
	require.NoError(t, err)
	var op UnitReplacement
	require.NoError(t, f.mgr.DB(ctx).Where("generation = ?", generation).Take(&op).Error)
	require.NotNil(t, op.CommandsReleased)
	require.True(t, op.CommandsReleased.Add(time.Minute).Equal(after[0].Unit.Since),
		"the unit's service time is its release plus the margin, got %s for %s", after[0].Unit.Since, op.CommandsReleased)
	since := func() time.Time {
		t.Helper()
		units, err := f.api.CommandUnits(ctx, []string{d.Token}, "reboot", nil)
		require.NoError(t, err)
		return units[0].Unit.Since
	}
	row := f.mgr.DB(ctx).Model(&UnitReplacement{}).Where("operation = ?", op.Operation)
	require.NoError(t, row.Session(&gorm.Session{}).Update("commands_released", nil).Error)
	require.Zero(t, since(), "a release that is not recorded is unknown")
	require.NoError(t, row.Session(&gorm.Session{}).Update("commands_released", op.CommandsReleased).Error)
	require.NotZero(t, since())
	require.NoError(t, f.mgr.DB(ctx).Create(&UnitReplacement{Operation: "00000000-0000-4000-8000-000000000001",
		DeviceID: d.ID, Expected: generation, Actor: "operator", PreparedAt: time.Now()}).Error)
	require.Zero(t, since(), "a later replacement still pending is unknown")
	require.NoError(t, f.mgr.DB(ctx).Where("operation = ?", "00000000-0000-4000-8000-000000000001").Delete(&UnitReplacement{}).Error)
	after[0].Unit.Since = time.Time{}
	require.Equal(t, unitswap.ResolvedUnit{Tenant: f.tenant, DeviceID: d.ID, Generation: generation, Anchors: []string{"customer:new"}}, *after[0].Unit)
}

func TestCommandUnitBatchStatementBudgetPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.api.Replacement = testBoundary{}
	tokens := make([]string, 1000)
	types := make([]DeviceType, len(tokens))
	devices := make([]Device, len(tokens))
	for i := range tokens {
		tokens[i] = fmt.Sprintf("budget-%d", i)
		types[i].Token = tokens[i]
	}
	require.NoError(t, f.mgr.DB(f.ctx).CreateInBatches(&types, 100).Error)
	for i, dt := range types {
		devices[i].Token, devices[i].DeviceTypeId = tokens[i], dt.ID
	}
	require.NoError(t, f.mgr.DB(f.ctx).CreateInBatches(&devices, 100).Error)
	counter := countQueries(t, f.api)
	for _, size := range []int{1, len(tokens)} {
		counter.reset()
		rows, err := f.api.CommandUnits(f.ctx, tokens[:size], "reboot", nil)
		require.NoError(t, err)
		require.Len(t, rows, size)
		require.Equal(t, 4, len(counter.taken()), "queries for %d targets", size)
	}
}
