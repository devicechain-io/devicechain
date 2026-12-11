// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestReadinessVerdictForHeldCommand(t *testing.T) {
	now := time.Now().UTC()
	cmd := Command{DeviceToken: "device", Name: "dim", Status: CommandHeld.String()}
	cmd.Token = "command"
	cmd.CreatedAt = now.Add(-time.Minute)
	floor := commandControlFloor{TenantId: "acme", Generation: 2, CoverageEpoch: 3, SourceEpoch: 4}
	good := commandControlVerdict{
		Token: cmd.Token, Device: cmd.DeviceToken, Point: cmd.Name, Status: cmd.Status, CreatedAt: cmd.CreatedAt,
		Kind: control.KindDirect, Generation: 2, CoverageEpoch: 3, SourceEpoch: 4,
		ReadAt: now.Add(-time.Second), RefreshAfter: now.Add(time.Second),
		Decision: control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold},
	}
	good.Class = dispatchControlEffect(cmd).Class
	require.True(t, currentReadinessVerdict(good, &cmd, floor, now))
	// A read stamped by a pod clock slightly ahead of the store's is still current.
	skewed := good
	skewed.ReadAt = now.Add(controljournal.ReadinessClockSkew / 2)
	require.True(t, currentReadinessVerdict(skewed, &cmd, floor, now))
	for name, plant := range map[string]func(*commandControlVerdict){
		"read in the future": func(v *commandControlVerdict) { v.ReadAt = now.Add(2 * controljournal.ReadinessClockSkew) },
		"expired":            func(v *commandControlVerdict) { v.RefreshAfter = now },
		"prior floor":        func(v *commandControlVerdict) { v.Generation-- },
		"prior nonce":        func(v *commandControlVerdict) { v.DispatchNonce = sql.NullString{String: "prior", Valid: true} },
		"prior status":       func(v *commandControlVerdict) { v.Status = CommandQueued.String() },
		"different effect":   func(v *commandControlVerdict) { v.Point = "other" },
		"unknown":            func(v *commandControlVerdict) { v.Decision.Result = control.OutcomeUnknown },
	} {
		t.Run(name, func(t *testing.T) {
			verdict := good
			plant(&verdict)
			require.False(t, currentReadinessVerdict(verdict, &cmd, floor, now))
		})
	}
}

func TestReadinessScansHeldCommandsWithoutChangingThem(t *testing.T) {
	api, commands, keys, clock, _, _ := heldDispatchFixture(t, 1)
	ctx := core.WithTenant(t.Context(), "A")
	db := api.RDB.DB(ctx)
	cmd := commands[0]
	require.NoError(t, db.Model(cmd).UpdateColumn("status", CommandHeld.String()).Error)
	cmd.Status = CommandHeld.String()
	key := keys[0].tenant
	floor := commandControlFloor{TenantId: key.tenant, Generation: 2}
	effect := dispatchControlEffect(*cmd)
	verdict := commandControlVerdict{
		TenantId: key.tenant, CommandId: cmd.ID, Token: cmd.Token, CreatedAt: cmd.CreatedAt,
		Status: cmd.Status, Device: cmd.DeviceToken, Point: cmd.Name, Generation: floor.Generation,
		Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
		ReadAt: *clock, RefreshAfter: clock.Add(time.Second),
		Decision: control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold},
	}
	check := func(want bool) {
		t.Helper()
		current, err := readinessVerdicts(db, key, floor, *clock)
		require.NoError(t, err)
		require.Equal(t, want, current)
	}
	check(false)
	require.NoError(t, db.Create(&verdict).Error)
	check(true)
	var stored Command
	require.NoError(t, db.First(&stored, cmd.ID).Error)
	require.Equal(t, CommandHeld.String(), stored.Status)
	require.Equal(t, cmd.DispatchNonce, stored.DispatchNonce)
}

func TestReadinessDispatchFloorRequiresRecentCorrectiveRead(t *testing.T) {
	now := time.Now()
	floor := commandControlFloor{ObservedAt: now, SyncedAt: &now}
	require.True(t, readinessFloorCurrent(floor, now))
	require.False(t, readinessFloorCurrent(floor, now.Add(dispatchFloorFreshness)))
	require.False(t, readinessFloorCurrent(floor, now.Add(-time.Second)))
	// Stamps from other clocks slightly ahead of the store's are still current.
	require.True(t, readinessFloorCurrent(floor, now.Add(-controljournal.ReadinessClockSkew/2)))
	floor.SyncedAt = nil
	require.False(t, readinessFloorCurrent(floor, now))
}

func TestReadinessRequiresCurrentVerdictForSentCommand(t *testing.T) {
	api, commands, keys, clock, _, _ := heldDispatchFixture(t, 1)
	db := api.RDB.DB(core.WithTenant(t.Context(), "A"))
	cmd := commands[0]
	cmd.Status = CommandSent.String()
	cmd.DispatchNonce = sql.NullString{String: "current", Valid: true}
	require.NoError(t, db.Model(cmd).UpdateColumns(map[string]any{
		"status": cmd.Status, "dispatch_nonce": cmd.DispatchNonce,
	}).Error)
	key := keys[0].tenant
	floor := commandControlFloor{TenantId: key.tenant, Generation: 2, ObservedAt: *clock, SyncedAt: clock}
	effect := dispatchControlEffect(*cmd)
	verdict := commandControlVerdict{
		TenantId: key.tenant, CommandId: cmd.ID, Token: cmd.Token, CreatedAt: cmd.CreatedAt,
		Status: cmd.Status, Device: cmd.DeviceToken, Point: cmd.Name, Generation: floor.Generation,
		Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
		DispatchNonce: sql.NullString{String: "prior", Valid: true},
		ReadAt:        *clock, RefreshAfter: clock.Add(time.Second),
		Decision: control.Decision{Result: control.OutcomeAdmitted},
	}
	current, err := readinessVerdicts(db, key, floor, *clock)
	require.NoError(t, err)
	require.False(t, current, "a sent command still needs a verdict")
	require.NoError(t, db.Create(&verdict).Error)
	current, err = readinessVerdicts(db, key, floor, *clock)
	require.NoError(t, err)
	require.False(t, current, "a verdict from a prior dispatch must not count")
	require.NoError(t, db.Model(&verdict).UpdateColumn("dispatch_nonce", cmd.DispatchNonce).Error)
	current, err = readinessVerdicts(db, key, floor, *clock)
	require.NoError(t, err)
	require.True(t, current)
}
