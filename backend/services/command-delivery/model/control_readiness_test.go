// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
)

func stampReadinessDecision(v *commandControlVerdict) {
	v.Decision.ObservedAt, v.Decision.ValidUntil = &v.ReadAt, &v.RefreshAfter
	v.Decision.Generation, v.Decision.FloorCoverageEpoch = &v.Generation, &v.CoverageEpoch
	v.Decision.DeviceCoverage = &control.DeviceCoverageVersion{Device: 1}
	v.Decision.CoverageEpoch = "coverage"
}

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
	good.TenantId = floor.TenantId
	stampReadinessDecision(&good)
	require.True(t, currentReadinessVerdict(good, &cmd, floor, now))
	// A read stamped by a pod clock slightly ahead of the store's is still current.
	skewed := good
	skewed.ReadAt = now.Add(controljournal.ReadinessClockSkew / 2)
	stampReadinessDecision(&skewed)
	require.True(t, currentReadinessVerdict(skewed, &cmd, floor, now))
	for name, plant := range map[string]func(*commandControlVerdict){
		"read in the future": func(v *commandControlVerdict) {
			v.ReadAt = now.Add(2 * controljournal.ReadinessClockSkew)
			v.Decision.ObservedAt = &v.ReadAt
		},
		"old read": func(v *commandControlVerdict) {
			v.ReadAt = now.Add(-dispatchVerdictFreshness)
			v.Decision.ObservedAt = &v.ReadAt
		},
		"expired":             func(v *commandControlVerdict) { v.RefreshAfter = now },
		"expired decision":    func(v *commandControlVerdict) { v.Decision.ValidUntil = &now },
		"no deadline":         func(v *commandControlVerdict) { v.Decision.ValidUntil = nil },
		"no observation":      func(v *commandControlVerdict) { v.Decision.ObservedAt = nil },
		"wrong read":          func(v *commandControlVerdict) { v.ReadAt = now },
		"wrong tenant":        func(v *commandControlVerdict) { v.TenantId = "other" },
		"prior placement":     func(v *commandControlVerdict) { v.PlacementEpoch++ },
		"prior incarnation":   func(v *commandControlVerdict) { v.Incarnation++ },
		"prior source":        func(v *commandControlVerdict) { v.SourceEpoch-- },
		"prior coverage":      func(v *commandControlVerdict) { v.CoverageEpoch-- },
		"prior generation":    func(v *commandControlVerdict) { v.Generation-- },
		"decision generation": func(v *commandControlVerdict) { v.Decision.Generation = &floor.SourceEpoch },
		"decision coverage":   func(v *commandControlVerdict) { v.Decision.FloorCoverageEpoch = &floor.SourceEpoch },
		"missing membership":  func(v *commandControlVerdict) { v.Decision.DeviceCoverage = nil },
		"missing coverage":    func(v *commandControlVerdict) { v.Decision.CoverageEpoch = "" },
		"prior nonce":         func(v *commandControlVerdict) { v.DispatchNonce = sql.NullString{String: "prior", Valid: true} },
		"prior status":        func(v *commandControlVerdict) { v.Status = CommandQueued.String() },
		"different effect":    func(v *commandControlVerdict) { v.Point = "other" },
		"unknown":             func(v *commandControlVerdict) { v.Decision.Result = control.OutcomeUnknown },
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
	stampReadinessDecision(&verdict)
	require.NoError(t, db.Create(&verdict).Error)
	check(true)
	var stored Command
	require.NoError(t, db.First(&stored, cmd.ID).Error)
	require.Equal(t, CommandHeld.String(), stored.Status)
	require.Equal(t, cmd.DispatchNonce, stored.DispatchNonce)
}

func TestReadinessRequiresConsistentDeviceCoverage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		count    int
		separate bool
		change   func(*control.Decision)
		want     bool
	}{
		{"same coverage", 2, false, func(*control.Decision) {}, true},
		{"membership changed", 2, false, func(d *control.Decision) { d.DeviceCoverage.Generation++ }, false},
		{"device replaced", 2, false, func(d *control.Decision) { d.DeviceCoverage.Device++ }, false},
		{"hash changed", 2, false, func(d *control.Decision) { d.CoverageEpoch = "new" }, false},
		{"different devices", 2, true, func(d *control.Decision) { d.CoverageEpoch = "new" }, true},
		{"across batches", 129, false, func(d *control.Decision) { d.DeviceCoverage.Generation++ }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, commands, keys, clock, _, _ := heldDispatchFixture(t, tc.count)
			db := api.RDB.DB(core.WithTenant(t.Context(), "A"))
			key := keys[0].tenant
			floor := commandControlFloor{TenantId: key.tenant, Generation: 2}
			last := commands[len(commands)-1]
			if !tc.separate {
				last.DeviceToken, last.Name = commands[0].DeviceToken, "setColor"
				require.NoError(t, db.Model(last).UpdateColumns(map[string]any{
					"device_token": last.DeviceToken, "name": last.Name,
				}).Error)
			}
			for _, cmd := range commands {
				effect := dispatchControlEffect(*cmd)
				v := commandControlVerdict{
					TenantId: key.tenant, CommandId: cmd.ID, Token: cmd.Token, CreatedAt: cmd.CreatedAt,
					Status: cmd.Status, Device: cmd.DeviceToken, Point: cmd.Name, Generation: floor.Generation,
					Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
					ReadAt: *clock, RefreshAfter: clock.Add(time.Second),
					Decision: control.Decision{Result: control.OutcomeAdmitted},
				}
				stampReadinessDecision(&v)
				if cmd == last {
					tc.change(&v.Decision)
				}
				require.NoError(t, db.Create(&v).Error)
			}
			current, err := readinessVerdicts(db, key, floor, *clock)
			require.NoError(t, err)
			require.Equal(t, tc.want, current)
		})
	}
}

func TestReadinessDispatchFloorRequiresRecentCorrectiveRead(t *testing.T) {
	now := time.Now()
	floor := commandControlFloor{ObservedAt: now, SyncedAt: &now}
	require.True(t, readinessFloorCurrent(floor, now))
	require.False(t, readinessFloorCurrent(floor, now.Add(dispatchFloorFreshness)))
	require.False(t, readinessFloorCurrent(floor, now.Add(-time.Second)))
	// Stamps from other clocks slightly ahead of the store's are still current.
	require.True(t, readinessFloorCurrent(floor, now.Add(-controljournal.ReadinessClockSkew/2)))
	floor.ObservedAt = now.Add(-dispatchFloorFreshness)
	require.False(t, readinessFloorCurrent(floor, now))
	floor.ObservedAt = now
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
	stampReadinessDecision(&verdict)
	require.NoError(t, db.Create(&verdict).Error)
	current, err = readinessVerdicts(db, key, floor, *clock)
	require.NoError(t, err)
	require.False(t, current, "a verdict from a prior dispatch must not count")
	require.NoError(t, db.Model(&verdict).UpdateColumn("dispatch_nonce", cmd.DispatchNonce).Error)
	current, err = readinessVerdicts(db, key, floor, *clock)
	require.NoError(t, err)
	require.True(t, current)
}

func TestCommandRouteEvidenceReadsDurableState(t *testing.T) {
	api := newTestApi(t)
	ctx := as(tenantCtx(), personClaims())
	cmd := enqueueFor(t, api, ctx, "command", "pump")
	db := api.RDB.DB(ctx)
	check := func(want, subject string) {
		out := controljournal.ReadinessEvidence{Tenant: "acme"}
		require.NoError(t, commandRouteEvidence(db, &out, dispatchTenantEpoch{tenant: "acme"}))
		routes := 4
		if control.Enforced {
			routes++ // HTTP_PULL, which only a build that closes routes reports
		}
		require.Len(t, out.Routes, routes)
		require.Equal(t, want, out.Routes[0].Route)
		// An exact subject: the device token a customer chose must not be in it.
		require.Equal(t, subject, out.Routes[0].Subject)
		require.False(t, out.Routes[0].Excluded)
	}
	check("MARK_COMMAND_SENT", "command:claim (markCommandSent), commands it can take: 1")
	_, won, err := api.MarkSentByToken(ctx, cmd.Token)
	require.NoError(t, err)
	require.True(t, won)
	check("CONFIRM_COMMAND_DISPATCH", "command:claim (confirmCommandDispatch), commands it can take: 1")
	other := controljournal.ReadinessEvidence{Tenant: "peer"}
	require.NoError(t, commandRouteEvidence(api.RDB.DB(core.WithTenant(ctx, "peer")), &other, dispatchTenantEpoch{tenant: "peer"}))
	peer := []controljournal.RouteEvidence{{Route: "LORAWAN"}, {Route: "LWM2M"}, {Route: "SPARKPLUG"}}
	if control.Enforced {
		peer = append([]controljournal.RouteEvidence{{Route: "HTTP_PULL", Subject: "UNKNOWN"}}, peer...)
	}
	require.Equal(t, peer, other.Routes)
}
