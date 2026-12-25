// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// pausingLookup runs pause once, inside the unit check a publication makes after taking its ticket.
type pausingLookup struct {
	*rolloutUnitLookup
	armed atomic.Bool
	pause func()
}

func (d *pausingLookup) DeviceUnitOf(ctx context.Context, tenant, token string) (DeviceFacts, bool, error) {
	if d.armed.CompareAndSwap(true, false) {
		d.pause()
	}
	return d.rolloutUnitLookup.DeviceUnitOf(ctx, tenant, token)
}

// A pod paused between its ticket and the wire is listed at the close, and the gate it asks
// next keeps the old unit's work from the incoming one.
func TestPausedPublicationCannotReachTheIncomingUnitPostgres(t *testing.T) {
	e, a, _ := assignmentIssuerPG(t)
	const id = 11
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": id}
	devices := &pausingLookup{rolloutUnitLookup: &rolloutUnitLookup{syncDevices: e.devices}}
	a.Devices, a.PhysicalUnits = devices, true
	ctx := e.ctx()
	_, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	views, err := a.CurrentUpdates(ctx, "dev-0")
	require.NoError(t, err)
	require.Len(t, views, 1)
	sent := len(e.desired.sent)

	b := unitswap.Binding{Tenant: e.tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: id, Next: 7, Operation: uuid.NewString()}
	devices.pause = func() {
		require.Len(t, openAtClose(t, a, ctx, b), 1, "a ticket is open")
	}
	devices.armed.Store(true)
	require.ErrorIs(t, a.PublishSyncAnswer(ctx, "dev-0", views), unitswap.ErrBlocked)
	require.False(t, devices.armed.Load(), "the publication reached its unit check")
	require.Len(t, e.desired.sent, sent, "nothing published after the close")

	require.Empty(t, openAtClose(t, a, ctx, b), "the refused publication settled its ticket")
}

// device-management's peer token names no tenant. Its handoff still passes the unit gate, both when
// it records the assignment and when it publishes it.
func TestPeerHandoffPassesTheUnitGatePostgres(t *testing.T) {
	e, a, _ := assignmentIssuerPG(t)
	const id = 11
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": id}
	a.Devices, a.PhysicalUnits = &rolloutUnitLookup{syncDevices: e.devices}, true
	req := otaRequest(t, e.ctx(), a, "dev-0", "fw-2")
	req.DeviceIncarnation, req.UnitGeneration = id, sql.NullInt64{Valid: true}
	peer := &auth.Claims{TokenType: auth.TokenTypeService}
	peer.Subject = auth.FleetOTACaller
	decision, err := a.AssignWithOTAReceipt(auth.WithClaims(e.ctx(), peer), req)
	require.NoError(t, err)
	require.NotEmpty(t, decision.AssignmentToken, decision.RefusalDetail)
	require.Equal(t, []string{ota.KindUpdateAssignment}, e.desired.kinds(t, "dev-0"))
}

// A close whose work is still pending gives no receipt. The owner gate writes the closure before it
// calls CloseWork, so the state is made here by calling it without one.
func TestPendingUnitWorkRefusesTheClosePostgres(t *testing.T) {
	e, a, _ := assignmentIssuerPG(t)
	a.PhysicalUnits = true
	b := unitswap.Binding{Tenant: e.tenant, DeviceID: 4, Next: 7, Operation: uuid.NewString()}
	err := a.RDB.DB(e.ctx()).Transaction(func(tx *gorm.DB) error { return a.replacementOwner().CloseWork(tx, b) })
	require.ErrorIs(t, err, unitswap.ErrBlocked)
}

// A device may still ask about an update made for an earlier device or unit. No retry can change
// that answer, so it is settled with nothing sent. A replacement in progress is retried.
func TestCancelForAnEarlierDeviceIsSettledPostgres(t *testing.T) {
	e, a, _ := assignmentIssuerPG(t)
	const id = 11
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": id}
	devices := &rolloutUnitLookup{syncDevices: e.devices}
	a.Devices, a.PhysicalUnits = devices, true
	ctx := e.ctx()
	v, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	sent := len(e.desired.sent)
	cancel := func() error { return a.PublishCancelFor(ctx, "dev-0", v.Attempt.Token, v.Assignment.Token) }

	a.Devices = &vanishingDevice{DeviceLookup: devices, tenant: e.tenant}
	require.NoError(t, cancel(), "the device was deleted")
	a.Devices = devices
	e.devices.incarnations[e.tenant+"/dev-0"] = id + 1
	require.NoError(t, cancel(), "the device was created again")
	e.devices.incarnations[e.tenant+"/dev-0"] = id
	devices.generation.Store(7)
	require.NoError(t, cancel(), "the device was replaced")
	require.Len(t, e.desired.sent, sent)

	devices.generation.Store(0)
	now := time.Now()
	db := a.RDB.DB(ctx)
	require.NoError(t, db.Where("device_id = ?", id).Delete(&unitswap.Gate{}).Error)
	require.NoError(t, db.Create(&unitswap.Gate{TenantId: e.tenant, DeviceID: id, Generation: 7, ClosedAt: &now}).Error)
	require.ErrorIs(t, cancel(), unitswap.ErrBlocked, "a replacement in progress")
	require.NoError(t, db.Where("device_id = ?", id).Delete(&unitswap.Gate{}).Error)
	require.NoError(t, cancel())
	require.Equal(t, ota.KindUpdateCancel, e.desired.kinds(t, "dev-0")[sent])
}
