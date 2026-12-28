// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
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

func TestDispatchHoldExpiryUsesPullCaptureTime(t *testing.T) {
	capturedAt := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	readAt := capturedAt.Add(-time.Second)
	observedAt := capturedAt.Add(2 * time.Millisecond)
	const between = time.Millisecond
	const later = time.Second
	const earlier = -time.Millisecond

	for _, tt := range []struct {
		name             string
		pull             bool
		admitted         bool
		readAfterCapture bool
		mismatch         string
		validUntil       time.Duration
		refreshAfter     time.Duration
		wantHold         bool
	}{
		{name: "pull hold expires after capture", pull: true, validUntil: between, refreshAfter: between, wantHold: true},
		{name: "pull hold refresh due after capture", pull: true, validUntil: later, refreshAfter: between, wantHold: true},
		{name: "pull hold validity ends at capture", pull: true, validUntil: 0, refreshAfter: later},
		{name: "pull hold validity ends before capture", pull: true, validUntil: earlier, refreshAfter: later},
		{name: "pull hold refresh due at capture", pull: true, validUntil: later, refreshAfter: 0},
		{name: "pull hold refresh due before capture", pull: true, validUntil: later, refreshAfter: earlier},
		{name: "pull hold read after capture with unchanged revision", pull: true, readAfterCapture: true, validUntil: later, refreshAfter: later},
		{name: "pull hold for another status", pull: true, mismatch: "status", validUntil: between, refreshAfter: between},
		{name: "queued hold before a sent reclaim", pull: true, mismatch: "sent", validUntil: later, refreshAfter: later},
		{name: "queued hold before a parked pull", pull: true, mismatch: "parked", validUntil: later, refreshAfter: later},
		{name: "pull hold for another nonce", pull: true, mismatch: "nonce", validUntil: between, refreshAfter: between},
		{name: "pull hold on superseded device coverage", pull: true, mismatch: "coverage", validUntil: between, refreshAfter: between},
		{name: "admitted pull uses observation time", pull: true, admitted: true, validUntil: between, refreshAfter: between},
		{name: "non-pull hold uses observation time", validUntil: between, refreshAfter: between},
	} {
		t.Run(tt.name, func(t *testing.T) {
			readAt := readAt
			if tt.readAfterCapture {
				readAt = capturedAt.Add(between)
			}
			cmd := Command{DeviceToken: "pump", Name: "reboot", Status: CommandQueued.String()}
			cmd.ID, cmd.CreatedAt, cmd.Token = 12, readAt, "queued"
			effect := dispatchControlEffect(cmd)
			key := dispatchFloorKey{tenant: dispatchTenantEpoch{tenant: "A"}, id: cmd.ID}
			floor := commandControlFloor{Presence: control.FloorPresent, Generation: 3, ObservedAt: readAt, SyncedAt: &readAt}
			validUntil := capturedAt.Add(tt.validUntil)
			decision := control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold,
				ClaimToken: "active-hold", ValidUntil: &validUntil, ObservedAt: &readAt}
			if tt.admitted {
				decision.Result, decision.Reason, decision.ClaimToken = control.OutcomeAdmitted, control.ReasonNone, ""
			}
			var state dispatchFloor
			state.publishHead(key.tenant, floor)
			verdict := commandControlVerdict{
				Token: cmd.Token, CreatedAt: cmd.CreatedAt, Status: cmd.Status, DispatchNonce: cmd.DispatchNonce,
				Device: cmd.DeviceToken, Point: cmd.Name, Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
				Generation: floor.Generation, ReadAt: readAt, RefreshAfter: capturedAt.Add(tt.refreshAfter), Decision: decision,
			}
			switch tt.mismatch {
			case "status":
				verdict.Status = CommandSent.String()
			case "sent":
				cmd.Status = CommandSent.String()
			case "parked":
				cmd.Status = CommandParked.String()
			case "nonce":
				verdict.DispatchNonce = sql.NullString{String: "superseded", Valid: true}
			case "coverage":
				verdict.Decision.DeviceCoverage = &control.DeviceCoverageVersion{Device: 1, Generation: 1}
			}
			state.publishVerdict(key, verdict)
			if tt.mismatch == "coverage" {
				// Evidence for a second command supersedes coverage for the same device.
				verdict.Decision.DeviceCoverage = &control.DeviceCoverageVersion{Device: 1, Generation: 2}
				state.publishVerdict(dispatchFloorKey{tenant: key.tenant, id: key.id + 1}, verdict)
			}
			capture := dispatchCapture{at: capturedAt, revision: state.version(), resyncHold: tt.pull, directPull: tt.pull}
			got, _ := state.observe(key, &cmd, cmd.Status, cmd.DispatchNonce, capture, observedAt)
			if tt.wantHold {
				require.Equal(t, control.OutcomeWouldRefuse, got.Result)
				require.Equal(t, control.ReasonControlHold, got.Reason)
				require.Equal(t, "active-hold", got.ClaimToken)
			} else {
				require.Equal(t, control.OutcomeWouldDefer, got.Result)
				require.Equal(t, control.ReasonVerdictExpired, got.Reason)
				require.Empty(t, got.ClaimToken)
			}
		})
	}
}

func TestPullDispatchResyncsOnlyForControlHold(t *testing.T) {
	for _, tt := range []struct {
		name           string
		route          string
		held           bool
		holdCommand    bool
		cachedStatus   string
		changedNonce   bool
		churn          bool
		stale          bool
		wrongEffect    bool
		newGeneration  bool
		readAfterClaim bool
		expired        bool
		refreshDue     bool
		result         control.Outcome
		reason         control.Reason
	}{
		{name: "pull just after HoldCommand", held: true, holdCommand: true, result: control.OutcomeWouldRefuse, reason: control.ReasonControlHold},
		{name: "pull just after HoldCommand with revision change", held: true, holdCommand: true, churn: true, result: control.OutcomeWouldRefuse, reason: control.ReasonControlHold},
		{name: "changed nonce after hold", held: true, holdCommand: true, changedNonce: true, result: control.OutcomeWouldDefer, reason: control.ReasonVerdictExpired},
		{name: "expired queued hold", held: true, holdCommand: true, expired: true, result: control.OutcomeWouldDefer, reason: control.ReasonVerdictExpired},
		{name: "queued admission for held command", holdCommand: true, result: control.OutcomeWouldDefer, reason: control.ReasonVerdictExpired},
		{name: "held verdict for queued command", held: true, cachedStatus: CommandHeld.String(), result: control.OutcomeWouldDefer, reason: control.ReasonVerdictExpired},
		{name: "parked verdict for held command", held: true, holdCommand: true, cachedStatus: CommandParked.String(), result: control.OutcomeWouldDefer, reason: control.ReasonVerdictExpired},
		{name: "sent verdict for held command", held: true, holdCommand: true, cachedStatus: CommandSent.String(), result: control.OutcomeWouldDefer, reason: control.ReasonVerdictExpired},
		{name: "held after revision moves", held: true, churn: true, result: control.OutcomeWouldRefuse, reason: control.ReasonControlHold},
		{name: "unheld after revision moves", churn: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "unheld after floor expires", stale: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "unheld with fresh capture", result: control.OutcomeAdmitted, reason: control.ReasonNone},
		{name: "held for a different effect", held: true, churn: true, wrongEffect: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "held on a superseded generation", held: true, churn: true, newGeneration: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "hold evidence read after the claim", held: true, churn: true, readAfterClaim: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "hold validity expired", held: true, churn: true, expired: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "hold refresh due", held: true, churn: true, refreshDue: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "held after floor expires", held: true, churn: true, stale: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "sweep does not resync", route: "sweep", held: true, churn: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
		{name: "nudge does not resync", route: "nudge", held: true, churn: true, result: control.OutcomeWouldDefer, reason: control.ReasonFloorStale},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := newBatchTestApi(t)
			ctx := tenantCtx()
			tenant, _ := core.TenantFromContext(ctx)
			db := api.RDB.Database
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}, &rdb.PurgedTenant{}))
			cmd := enqueueFor(t, api, ctx, "before-hold", "hp-light-pull-1")
			api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
			t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			reader := watchEvidence(t, api, "")
			reads := &pullDispatchReadSpy{ControlEvidenceReader: reader}
			api.ControlEvidence = reads

			now := time.Now()
			until := now.Add(time.Minute)
			placement := api.RDB.EvidencePlacementOf(ctx)
			// What a claim on this fixture observes: SQLite stamps no incarnation.
			epoch := dispatchEpoch(tenant, placement, rdb.TenantIncarnation{})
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
			if tt.expired {
				decision.ValidUntil = &now
			}
			effect := dispatchControlEffect(*cmd)
			verdict := commandControlVerdict{
				Token: cmd.Token, CreatedAt: cmd.CreatedAt, Status: cmd.Status, DispatchNonce: cmd.DispatchNonce,
				Device: cmd.DeviceToken, Point: cmd.Name, Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
				Generation: floor.Generation, ReadAt: now, RefreshAfter: until, Decision: decision,
			}
			if tt.wrongEffect {
				verdict.Token += "-other"
			}
			if tt.refreshDue {
				verdict.RefreshAfter = now
			}
			if tt.cachedStatus != "" {
				verdict.Status = tt.cachedStatus
			}
			if tt.changedNonce {
				verdict.DispatchNonce = sql.NullString{String: "previous", Valid: true}
			}
			api.dispatchFloor.publishVerdict(key, verdict)
			before := api.dispatchFloor.version()

			if tt.holdCommand {
				held, err := api.HoldCommand(ctx, cmd.ID)
				require.NoError(t, err)
				require.True(t, held)
				cmd = loadOrFail(t, api, ctx, cmd.ID)
				require.Equal(t, CommandHeld.String(), cmd.Status)
				// A non-pull with the same prior status and nonce still needs an exact match.
				got, _ := api.dispatchFloor.observe(key, cmd, cmd.Status, cmd.DispatchNonce,
					dispatchCapture{at: now, revision: before}, now)
				require.Equal(t, control.OutcomeWouldDefer, got.Result)
				require.Equal(t, control.ReasonVerdictExpired, got.Reason)
			}

			if tt.churn {
				require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:dispatch-floor-churn", func(tx *gorm.DB) {
					if tx.Statement.Table == "commands" && tx.RowsAffected == 1 {
						floor.ObservedAt = floor.ObservedAt.Add(time.Nanosecond)
						if tt.newGeneration {
							floor.Generation++
						}
						api.dispatchFloor.publishHead(epoch, floor)
						if tt.readAfterClaim {
							// The capture time precedes the winning UPDATE.
							verdict.ReadAt = time.Now().Add(time.Minute)
							api.dispatchFloor.publishVerdict(key, verdict)
						}
					}
				}))
			}
			type pullReadKey struct{}
			var queries int
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:dispatch-floor-query-count", func(tx *gorm.DB) {
				if tx.Statement.Context.Value(pullReadKey{}) != nil {
					queries++
				}
			}))

			var nonce string
			baselineReason := tt.route
			if tt.route == "" {
				pulled, err := api.claimForPull(context.WithValue(pagePinned(t, api, ctx), pullReadKey{}, true), cmd, cmd.DeviceToken)
				require.NoError(t, err)
				require.NotNil(t, pulled)
				require.Equal(t, CommandSent.String(), pulled.Status)
				require.EqualValues(t, 1, pulled.DeliveryAttempts.Int32)
				want := 4
				if control.Enforced {
					want = 13 // and the route fence's, with the command's history and activation
				}
				require.Equal(t, want, queries, "the pull uses only its existing database queries")
				nonce = pulled.DispatchNonce.String
				baselineReason = "PULL_CLAIM"
			} else {
				var won bool
				nonce, won, err = api.MarkSent(WithDispatchRoute(ctx, tt.route), cmd.ID)
				require.NoError(t, err)
				require.True(t, won)
			}
			require.NotEmpty(t, nonce)
			if tt.churn {
				require.Greater(t, api.dispatchFloor.version(), before)
			}
			require.Empty(t, reader.asked(), "a claim never calls the evidence service")
			require.Zero(t, reads.floorReads, "claiming from the floor never calls the floor reader")
			require.NoError(t, api.ControlJournal.Close(context.Background()))

			var rows []controljournal.Row
			require.NoError(t, api.RDB.DB(ctx).Where("stage = ? AND related_effect_id = ?", controljournal.StageCommandDispatch,
				cmd.Token).Find(&rows).Error)
			require.Len(t, rows, 1)
			row := rows[0]
			require.Equal(t, cmd.Token+"/"+nonce, row.EffectID)
			require.Equal(t, control.ModeShadow, row.Mode)
			require.Equal(t, tt.reason, row.Decision.Reason)
			require.Equal(t, tt.result, row.Decision.Result)
			require.Equal(t, control.ActionContinue, row.Action)
			require.Equal(t, baselineReason, row.BaselineReason)
			require.Equal(t, &floor.Generation, row.Decision.Generation)
			if tt.result == control.OutcomeWouldRefuse {
				require.Equal(t, "active-hold", row.Decision.ClaimToken)
			} else {
				require.Empty(t, row.Decision.ClaimToken)
			}
		})
	}
}
