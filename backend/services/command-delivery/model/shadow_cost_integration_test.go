// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// shadowClaims turns the checks on, as an enforcing build does, for a tenant whose
// mirrored policy is the default SHADOW. It returns the unscoped handle.
func shadowClaims(t *testing.T, api *Api, tenant string) *gorm.DB {
	t.Helper()
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		t.Error("a SHADOW send reached the enforcement boundary")
		return control.ActionDefer
	}
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Create(&controljournal.Policy{TenantId: tenant, Requested: control.ModeInherit,
		Effective: control.ModeShadow, SyncedAt: time.Now()}).Error)
	return sys
}

func shadowTenantName(t *testing.T) (string, context.Context) {
	tenant := fmt.Sprintf("shadow%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), tenant), 30*time.Second)
	t.Cleanup(cancel)
	return tenant, ctx
}

// What an ordinary send costs once claims are on: one read before the admission, then
// the owner fence and one read under it. The dormant counts are pinned beside it in
// TestDirectUnitOffLockedTablePostgres.
func TestShadowSendCostPostgres(t *testing.T) {
	t.Run("mirrored policy", func(t *testing.T) { testShadowSendCost(t, true) })
	t.Run("no policy row", func(t *testing.T) { testShadowSendCost(t, false) })
}

func testShadowSendCost(t *testing.T, mirrored bool) {
	api := newPostgresApi(t)
	tenant, ctx := shadowTenantName(t)
	sys := shadowClaims(t, api, tenant)
	if !mirrored {
		require.NoError(t, sys.Where("tenant_id = ?", tenant).Delete(&controljournal.Policy{}).Error)
	}
	api.EnqueueValidator, api.BatchValidator = &stubValidator{incarnation: 4}, &countingValidator{}
	record := &unitSQL{Interface: api.RDB.Database.Logger}
	api.RDB.Database.Logger = record
	counted := context.WithValue(ctx, unitSQLKey{}, record)
	_, err := api.CreateCommand(counted, &CommandCreateRequest{Token: "new", DeviceToken: "dev", Name: "reset"})
	require.NoError(t, err)
	require.Len(t, record.queries, 5+3, strings.Join(record.queries, "\n"))

	record.queries = nil
	batch, err := api.CreateCommandBatch(counted, batchRequest("batch", deviceTokens(1000)))
	require.NoError(t, err)
	require.Equal(t, 1000, batch.Accepted)
	require.Len(t, record.queries, 11+3, strings.Join(record.queries, "\n"))

	record.queries = nil
	enforced, err := api.BrokerDispatchEnforced(counted)
	require.NoError(t, err)
	require.False(t, enforced)
	require.Len(t, record.queries, 2, strings.Join(record.queries, "\n"))
}

// The read before the admission sees a clean tenant. What another transaction commits
// while the send waits for the owner fence must still stop it: a delivery hold, as a
// tenant's deletion writes it, a staged activation, or the purge fence.
func TestShadowRecheckSeesWhatTheFenceWaitedForPostgres(t *testing.T) {
	for name, write := range map[string]string{
		"hold":  `INSERT INTO control_delivery_holds VALUES (@tenant, 1, 1, sha256('b'), NULL)`,
		"stage": `INSERT INTO control_activation_stages VALUES (@tenant, 1, 1)`,
		"purge": `INSERT INTO purged_tenants (token, epoch, planted_at) VALUES (@tenant, now(), now())`,
	} {
		for _, path := range []string{"direct", "batch"} {
			t.Run(name+" "+path, func(t *testing.T) {
				api := newPostgresApi(t)
				tenant, ctx := shadowTenantName(t)
				sys := shadowClaims(t, api, tenant)
				api.EnqueueValidator, api.BatchValidator = &stubValidator{incarnation: 4}, &countingValidator{}
				send := func(token string) error {
					if path == "batch" {
						_, err := api.CreateCommandBatch(ctx, batchRequest(token, []string{"dev"}))
						return err
					}
					_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: token, DeviceToken: "dev", Name: "reset"})
					return err
				}
				require.NoError(t, send("before"), "premise: an ordinary send passes")
				owner := sys.Begin()
				defer owner.Rollback()
				require.NoError(t, owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error)
				require.NoError(t, owner.Exec(write, sql.Named("tenant", tenant)).Error)
				done := make(chan error, 1)
				go func() { done <- send("racing") }()
				waitForLockWaiters(t, sys, 1)
				require.NoError(t, owner.Commit().Error)
				err := <-done
				require.Error(t, err)
				if name != "purge" {
					require.ErrorIs(t, err, errControlDeferred)
				}
				// The proof of the first send is not good for a later one either.
				require.Error(t, send("after"))
				var rows int64
				require.NoError(t, sys.Model(&Command{}).Where("tenant_id = ?", tenant).Count(&rows).Error)
				require.EqualValues(t, 1, rows)
			})
		}
	}
}

// Only a tenant that is SHADOW and never had an activation gets the short answer. For
// every other one the full checks decide as before.
func TestShadowTenantProofPostgres(t *testing.T) {
	const identity = `INSERT INTO control_activation_identities (tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch,
 epoch, revision, request_id, target, binding_hash, state, prepared_at, committed_at, released_at)
 VALUES (@tenant, 1, 0, 0, 0, 2, 2, 'return', 'SHADOW', sha256('b'), 'RELEASED', @now, @now, @now)`
	const release = `INSERT INTO control_activation_releases (tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch,
 epoch, revision, request_id, target, binding_hash, release_hash, "authorization", released_at)
 VALUES (@tenant, 1, 0, 0, 0, 2, 2, 'return', 'SHADOW', sha256('b'), sha256('r'), 'r', @now)`
	const stage = `INSERT INTO control_activation_stages VALUES (@tenant, 1, 1)`
	const hold = `INSERT INTO control_delivery_holds VALUES (@tenant, 1, 1, sha256('b'), NULL)`
	const lost = `DELETE FROM control_admission_policies WHERE tenant_id = @tenant`
	const returned = `UPDATE control_admission_policies SET requested = 'SHADOW', revision = 2 WHERE tenant_id = @tenant`
	for name, c := range map[string]struct {
		writes []string
		shadow bool
		err    error
	}{
		"ordinary":                {shadow: true},
		"hold returned":           {writes: []string{`INSERT INTO control_delivery_holds VALUES (@tenant, 1, 1, sha256('b'), 2)`}, shadow: true},
		"hold open":               {writes: []string{hold}, err: errControlDeferred},
		"no policy row":           {writes: []string{lost}, shadow: true},
		"no policy row, stage":    {writes: []string{lost, stage}, err: errControlDeferred},
		"no policy row, identity": {writes: []string{lost, identity}, err: errControlDeferred},
		"no policy row, release":  {writes: []string{lost, release}, err: errControlDeferred},
		"no policy row, hold":     {writes: []string{lost, hold}, err: errControlDeferred},
		"enforce, identity lost":  {writes: []string{`UPDATE control_admission_policies SET requested = 'ENFORCE', effective = 'ENFORCE', revision = 2, activation_epoch = 2 WHERE tenant_id = @tenant`}, err: errControlDeferred},
		// The full checks also want a live placement, which this rig has not. That a returned
		// tenant sends again is TestClaimsV20CDCommitsAReturnAnOldWriterAlreadyCopied's.
		"back from enforce":     {writes: []string{returned, identity, release}, err: errControlDeferred},
		"old identity, renamed": {writes: []string{identity}, err: errControlDeferred},
		"old release, renamed":  {writes: []string{release}, err: errControlDeferred},
	} {
		t.Run(name, func(t *testing.T) {
			api := newPostgresApi(t)
			tenant, ctx := shadowTenantName(t)
			sys := shadowClaims(t, api, tenant)
			for _, write := range c.writes {
				require.NoError(t, sys.Exec(write, sql.Named("tenant", tenant), sql.Named("now", time.Now().UTC().Truncate(time.Microsecond))).Error)
			}
			db := api.RDB.DB(ctx)
			shadow, level, err := controljournal.ShadowTenant(db, tenant, true)
			require.NoError(t, err)
			require.Equal(t, c.shadow, shadow)
			require.Equal(t, controljournal.ReadCommitted, level)
			hint, err := controljournal.ShadowTenantHint(db, tenant)
			require.NoError(t, err)
			require.Equal(t, c.shadow, hint)
			active, err := api.commandActivation(db)
			require.ErrorIs(t, err, c.err)
			require.False(t, active.Verified)
			_, err = api.CreateCommand(ctx, &CommandCreateRequest{Token: "send", DeviceToken: "dev", Name: "reset"})
			require.ErrorIs(t, err, c.err)
			if name == "hold open" {
				shadow, _, err = controljournal.ShadowTenant(db, tenant, false)
				require.NoError(t, err)
				require.True(t, shadow, "a settlement passes an open hold")
			}
		})
	}
}

// An older snapshot can predate the transition the fence waited for. The answer is no,
// and the full checks refuse it, for a tenant that is SHADOW by every other measure.
func TestShadowTenantNeedsReadCommittedPostgres(t *testing.T) {
	api := newPostgresApi(t)
	tenant, ctx := shadowTenantName(t)
	sys := shadowClaims(t, api, tenant)
	for _, mirrored := range []bool{true, false} {
		if !mirrored {
			require.NoError(t, sys.Where("tenant_id = ?", tenant).Delete(&controljournal.Policy{}).Error)
		}
		for _, level := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable} {
			require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				shadow, _, err := controljournal.ShadowTenant(tx, tenant, true)
				require.NoError(t, err)
				require.Equal(t, level == sql.LevelReadCommitted, shadow, level.String())
				_, err = api.commandActivation(tx)
				if level == sql.LevelReadCommitted {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, errControlDeferred, level.String())
				}
				return nil
			}, &sql.TxOptions{Isolation: level}))
		}
	}
}

// A caller that read "no policy row" cannot lock it. The owner fence it holds keeps the
// activation from writing one until the caller commits.
func TestShadowMissingPolicyHoldsOffActivationPostgres(t *testing.T) {
	api := newPostgresApi(t)
	tenant, ctx := shadowTenantName(t)
	sys := shadowClaims(t, api, tenant)
	require.NoError(t, sys.Where("tenant_id = ?", tenant).Delete(&controljournal.Policy{}).Error)
	caller := api.RDB.DB(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted})
	defer caller.Rollback()
	active, err := api.commandActivation(caller)
	require.NoError(t, err)
	require.False(t, active.Verified)

	// The real first step gives up on the fence.
	_, err = api.applyCommandOperation(ctx, commandOperation{Phase: controljournal.OwnerPrepared, Deadline: time.Now().Add(time.Minute),
		Binding: controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, ErasureEpoch: new(int64),
			Epoch: 2, Revision: 2, Target: control.ModeEnforce, RequestID: "enforce"}})
	require.Equal(t, "55P03", rdb.SQLState(err), "%v", err)

	// One that waits longer writes its row only after the caller has committed.
	done := make(chan error, 1)
	go func() {
		done <- sys.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error; err != nil {
				return err
			}
			return tx.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch, synced_at)
 VALUES (?, 'ENFORCE', 'ENFORCE', 2, 2, now())`, tenant).Error
		})
	}()
	waitForLockWaiters(t, sys, 1)
	select {
	case err := <-done:
		t.Fatalf("the activation did not wait for the caller: %v", err)
	default:
	}
	shadow, _, err := controljournal.ShadowTenant(caller, tenant, true)
	require.NoError(t, err)
	require.True(t, shadow)
	require.NoError(t, caller.Commit().Error)
	require.NoError(t, <-done)
	_, err = api.commandActivation(api.RDB.DB(ctx))
	require.ErrorIs(t, err, errControlDeferred)
}
