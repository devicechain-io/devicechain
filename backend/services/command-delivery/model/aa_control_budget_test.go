// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPartialInterlockRefusal(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	api.interlocks = func(_ *gorm.DB, device, _ string) (control.Interlock, *control.Observation, error) {
		rule := control.Interlock{Version: 1, Policy: stamp,
			Require: &control.Precondition{Fact: "idle", Want: true, MaxAge: time.Minute}}
		if device == "unknown" {
			return rule, nil, nil
		}
		return rule, &control.Observation{Policy: stamp, Device: device, Fact: "idle", At: time.Now(), Value: device == "free"}, nil
	}
	req := batchRequest("strict", []string{"busy", "free"})
	_, err := api.CreateCommandBatch(ctx, req)
	var refusal *EnqueueRejected
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, RejectionCode(control.ReasonPreconditionFailed), refusal.Code)
	req = batchRequest("uncertain", []string{"free", "unknown"})
	req.AllowPartial = true
	_, err = api.CreateCommandBatch(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
	req = batchRequest("partial", []string{"busy", "free"})
	req.AllowPartial = true
	batch, err := api.CreateCommandBatch(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, batch.Accepted)
	cmds := commandsOf(t, api, ctx, batch.Token)
	require.Len(t, cmds, 1)
	require.Equal(t, "free", cmds[0].DeviceToken)
	var denied []BatchDeviceRefusal
	require.NotNil(t, batch.Refusals)
	require.NoError(t, json.Unmarshal(*batch.Refusals, &denied))
	require.Equal(t, []BatchDeviceRefusal{{DeviceToken: "busy", Code: refusal.Code, Reason: refusal.Reason}}, denied)
}

func TestScopedCommandInterlock(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", ScopeAnchors: []string{"customer:one"}})
	installInterlock(api, "pump").Value = true
	effect := ControlEffect{Class: control.FromClaims(callerClaims(ctx), false), Kind: control.KindDirect}
	receipt, err := api.beginEnqueue(ctx, effect)
	require.NoError(t, err)
	devices := []string{"pump"}
	api.controlEvidenceFor(ctx, evidencePathSingle, devices, "reboot", effect, true, receipt)
	require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := api.admitEnqueue(tx, receipt, []enqueueTarget{{Command: &Command{DeviceToken: "pump", Name: "reboot"}}}, nil)
		return err
	}))
}

func TestSameTickEnqueueInterlocks(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	at := time.Now()
	db := api.RDB.DB(ctx).Session(&gorm.Session{NowFunc: func() time.Time { return at }})
	active, err := api.commandActivation(db)
	require.NoError(t, err)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	defer api.ControlJournal.Close(ctx)
	for _, device := range []string{"one", "one", "two"} {
		obs := installInterlock(api, device)
		obs.At, obs.Value = at, true
		row := controljournal.Row{TenantId: "acme", Stage: controljournal.StageCommandEnqueue, Point: "reboot", Device: device}
		require.NoError(t, api.commandInterlock(db, active, row, 0))
	}
	require.NoError(t, api.ControlJournal.Close(ctx))
	var devices []string
	require.NoError(t, db.Model(&controljournal.Row{}).Where("baseline = ? AND attempt = ?", "CHECKED", at.UnixNano()).Pluck("device", &devices).Error)
	require.ElementsMatch(t, []string{"one", "one", "two"}, devices)
}

func budgetCommand(t *testing.T) (*Api, context.Context, *Command) {
	t.Helper()
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&controljournal.BudgetScope{}))
	require.NoError(t, db.Create(&controljournal.BudgetScope{TenantId: "acme", Scope: "site", Leases: "{}"}).Error)
	cmd := enqueueFor(t, api, ctx, "test", "pump")
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	api.syncDispatchGroup(ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd},
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now().UTC()})
	require.NoError(t, api.ControlJournal.Close(ctx))
	api.ControlJournal = nil
	api.interlocks = func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
		return control.Interlock{Version: 1, Policy: control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3},
			Budget: &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}}, nil, nil
	}
	return api, ctx, cmd
}

func TestHandoffRechecksAfterBudgetWait(t *testing.T) {
	for _, expiry := range []string{"claims", "floor"} {
		t.Run(expiry, func(t *testing.T) {
			api, ctx, cmd := budgetCommand(t)
			nonce, won, err := api.MarkSent(ctx, cmd.ID)
			require.NoError(t, err)
			require.True(t, won)
			db := api.RDB.DB(ctx)
			until := time.Now().UTC().Add(2 * time.Second) // The budget read has to start first.
			if expiry == "claims" {
				var v commandControlVerdict
				require.NoError(t, db.Take(&v).Error)
				v.Decision.ValidUntil = &until
				require.NoError(t, db.Model(&v).Where("command_id = ?", cmd.ID).Select("decision").Updates(&v).Error)
			} else {
				synced := until.Add(-dispatchFloorFreshness)
				require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id = ?", "acme").UpdateColumn("synced_at", synced).Error)
				var floor commandControlFloor
				require.NoError(t, db.Take(&floor).Error)
				require.Equal(t, &synced, floor.SyncedAt)
			}
			// Hold the scope on another connection. Shared-cache SQLite blocks the
			// budget read even with the production reservation gate closed.
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(3)
			lock := db.Begin()
			require.NoError(t, lock.Error)
			require.NoError(t, lock.Model(&controljournal.BudgetScope{}).Where("scope = ?", "site").UpdateColumn("leases", "{}").Error)
			var entered time.Time
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:scope", func(q *gorm.DB) {
				if _, ok := q.Statement.Dest.(*controljournal.BudgetScope); ok {
					entered = time.Now()
				}
			}))
			released := make(chan error, 1)
			time.AfterFunc(time.Until(until.Add(100*time.Millisecond)), func() { released <- lock.Rollback().Error })
			err = api.CheckDispatchHandoff(ctx, cmd, nonce)
			returned := time.Now()
			require.NoError(t, <-released)
			require.False(t, entered.IsZero())
			require.True(t, entered.Before(until))
			require.False(t, returned.Before(until))
			require.ErrorIs(t, err, errControlDeferred)
		})
	}
}

func TestLostDispatchRollsBackBudget(t *testing.T) {
	api, ctx, cmd := budgetCommand(t)
	ctx = controljournal.WithBudgetEnforcementForTest(ctx)
	db := api.RDB.DB(ctx)
	// Veto only if the real reservation is visible inside the claim transaction.
	require.NoError(t, db.Exec(`CREATE TRIGGER lose BEFORE UPDATE ON commands
		WHEN (SELECT leases FROM control_budget_scopes WHERE tenant_id = 'acme' AND scope = 'site') <> '{}'
		BEGIN SELECT RAISE(IGNORE); END`).Error)
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	var scope controljournal.BudgetScope
	require.NoError(t, db.Take(&scope).Error)
	require.JSONEq(t, "{}", scope.Leases)

	require.NoError(t, db.Exec("DROP TRIGGER lose").Error)
	_, won, err = api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, db.Take(&scope).Error)
	var leases map[string]struct {
		Token string
		Until time.Time
	}
	require.NoError(t, json.Unmarshal([]byte(scope.Leases), &leases))
	require.Len(t, leases, 1)
	saved := leases[fmt.Sprintf("command/%d", cmd.ID)]
	require.NotEmpty(t, saved.Token)
	require.True(t, saved.Until.After(time.Now()))
}
