// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type pullDispatchReadSpy struct {
	ControlEvidenceReader
	floorReads int
}

func (r *pullDispatchReadSpy) ReadControlFloor(context.Context) (control.ClaimFloor, error) {
	r.floorReads++
	return control.ClaimFloor{}, nil
}

func TestPullDispatchResyncsOnlyForControlHold(t *testing.T) {
	for _, tt := range []struct {
		name   string
		held   bool
		churn  bool
		stale  bool
		result control.Outcome
		reason control.Reason
	}{
		{name: "held after revision moves", held: true, churn: true, result: control.OutcomeWouldRefuse, reason: control.ReasonControlHold},
		{name: "unheld after revision moves", churn: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "unheld after floor expires", stale: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "unheld with fresh capture", result: control.OutcomeAdmitted, reason: control.ReasonNone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := newBatchTestApi(t)
			ctx := tenantCtx()
			tenant, _ := core.TenantFromContext(ctx)
			db := api.RDB.Database
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
			cmd := enqueueFor(t, api, ctx, "before-hold", "hp-light-pull-1")
			api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			reader := watchEvidence(t, api, "")
			reads := &pullDispatchReadSpy{ControlEvidenceReader: reader}
			api.ControlEvidence = reads

			now := time.Now()
			until := now.Add(time.Minute)
			placement := api.RDB.EvidencePlacementOf(ctx)
			incarnation, err := controljournal.EvidenceIncarnation(api.ControlJournal.EvidenceDB(ctx, placement), tenant, now)
			require.NoError(t, err)
			epoch := dispatchEpoch(tenant, placement, incarnation)
			key := dispatchFloorKey{tenant: epoch, id: cmd.ID}
			synced := now
			if tt.stale {
				synced = now.Add(-dispatchFloorFreshness)
			}
			floor := commandControlFloor{Presence: control.FloorPresent, Generation: 3, ObservedAt: synced, SyncedAt: &synced}
			api.dispatchFloor.publishHead(epoch, floor)
			decision := control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone, Generation: &floor.Generation,
				ObservedAt: &now, ValidUntil: &until}
			if tt.held {
				decision.Result, decision.Reason, decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "active-hold"
			}
			effect := dispatchControlEffect(*cmd)
			api.dispatchFloor.publishVerdict(key, commandControlVerdict{
				Token: cmd.Token, CreatedAt: cmd.CreatedAt, Status: cmd.Status, DispatchNonce: cmd.DispatchNonce,
				Device: cmd.DeviceToken, Point: cmd.Name, Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
				Generation: floor.Generation, ReadAt: now, RefreshAfter: until, Decision: decision,
			})
			before := api.dispatchFloor.version()

			if tt.churn {
				require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:dispatch-floor-churn", func(tx *gorm.DB) {
					if tx.Statement.Table == "commands" && tx.RowsAffected == 1 {
						// A floor publication during the claim advances the revision at the same generation.
						floor.ObservedAt = floor.ObservedAt.Add(time.Nanosecond)
						api.dispatchFloor.publishHead(epoch, floor)
					}
				}))
			}
			type pullReadKey struct{}
			pullCtx := context.WithValue(ctx, pullReadKey{}, true)
			var queries int
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:dispatch-floor-query-count", func(tx *gorm.DB) {
				if tx.Statement.Context.Value(pullReadKey{}) != nil {
					queries++
				}
			}))

			pulled, err := api.claimForPull(pullCtx, cmd, cmd.DeviceToken)
			require.NoError(t, err)
			require.NotNil(t, pulled)
			require.Equal(t, CommandSent.String(), pulled.Status)
			if tt.churn {
				require.Greater(t, api.dispatchFloor.version(), before)
			}
			require.Equal(t, 4, queries, "the pull uses only its existing database queries")
			require.Empty(t, reader.asked(), "a pull never calls the evidence service")
			require.Zero(t, reads.floorReads, "claiming from the floor never calls the floor reader")
			require.NoError(t, api.ControlJournal.Close(context.Background()))

			var row controljournal.Row
			require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND effect_id = ?", controljournal.StageCommandDispatch,
				cmd.Token+"/"+pulled.DispatchNonce.String).Take(&row).Error)
			require.Equal(t, tt.reason, row.Decision.Reason)
			require.Equal(t, tt.result, row.Decision.Result)
			require.Equal(t, control.ActionContinue, row.Action)
			require.Equal(t, "PULL_CLAIM", row.BaselineReason)
			require.Equal(t, &floor.Generation, row.Decision.Generation)
			if tt.held {
				require.Equal(t, "active-hold", row.Decision.ClaimToken)
			}
		})
	}
}
