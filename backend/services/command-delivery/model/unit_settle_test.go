// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (f *dispatchFixture) closed(t *testing.T, device uint) unitswap.Binding {
	t.Helper()
	b := unitswap.Binding{Tenant: "acme", Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: device, Next: 7, Operation: uuid.NewString()}
	now := time.Now()
	require.NoError(t, f.db.Save(&unitswap.Gate{TenantId: b.Tenant, DeviceID: b.DeviceID, Generation: b.Next, Operation: b.Operation, ClosedAt: &now}).Error)
	return b
}

func (f *dispatchFixture) settled(b unitswap.Binding, change func(*unitswap.Request)) (unitswap.Settled, error) {
	var out unitswap.Settled
	in := unitswap.Request{Binding: b, Target: "cd-pod", Deadline: time.Now().Add(time.Second), Epoch: 17, Revision: 3, DeviceToken: "pump"}
	if change != nil {
		change(&in)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	// The listener's context carries no tenant: the signed request names it.
	raw, err = f.API.AnswerUnit(context.Background(), "settle", "cd-pod", raw)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// A send is open from its reservation to its settlement, whichever pod holds it.
func (f *dispatchFixture) settlesOnlyOnceSendsEnd(t *testing.T) {
	t.Helper()
	f.primaryDeviceID = 42
	f.request.Certificate.Producer.PodUID = "another-pod"
	send := f.reserve(t)
	b := f.closed(t, 42)
	open := func(state h.AttemptState) {
		t.Helper()
		got, err := f.settled(b, nil)
		require.NoError(t, err)
		require.Equal(t, 1, got.Open, "%s", state)
		require.Equal(t, []string{"another-pod"}, got.Pods)
		require.Equal(t, b.Operation, got.Operation)
		require.EqualValues(t, 17, got.Epoch)
	}
	open(h.Reserved)
	other, err := f.settled(f.closed(t, 43), nil)
	require.NoError(t, err)
	require.Zero(t, other.Open, "another device's send")

	for name, change := range map[string]func(*unitswap.Request){
		"another epoch":     func(r *unitswap.Request) { r.Epoch++ },
		"another revision":  func(r *unitswap.Request) { r.Revision++ },
		"another operation": func(r *unitswap.Request) { r.Operation = uuid.NewString() },
		"a unit not closed": func(r *unitswap.Request) { r.DeviceID = 44 },
		"another pod":       func(r *unitswap.Request) { r.Target = "other" },
	} {
		_, err := f.settled(b, change)
		require.Error(t, err, name)
	}
	_, err = f.settled(b, func(r *unitswap.Request) { r.Epoch = 0 })
	require.ErrorIs(t, err, controljournal.ErrUnitRequest)
	_, err = f.settled(b, func(r *unitswap.Request) { r.DeviceToken = "" })
	require.ErrorIs(t, err, controljournal.ErrUnitRequest)
	_, err = f.settled(b, unenforced)
	require.ErrorIs(t, err, unitswap.ErrBlocked, "this tenant enforces claims")

	// Begun before the close, still on the wire after it.
	require.NoError(t, f.db.Where("device_id = 42").Delete(&unitswap.Gate{}).Error)
	_, err = f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	b = f.closed(t, 42)
	open(h.InFlight)
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	got, err := f.settled(b, nil)
	require.NoError(t, err)
	require.Zero(t, got.Open)
	require.Empty(t, got.Pods)

	require.NoError(t, f.db.Model(&unitswap.Gate{}).Where("device_id = 42").Update("released_at", time.Now()).Error)
	_, err = f.settled(b, nil)
	require.ErrorIs(t, err, unitswap.ErrBlocked, "a released unit has no drain to prove")
}

func (f *dispatchFixture) stopEnforcing(t *testing.T) {
	t.Helper()
	require.NoError(t, f.db.Where("tenant_id = 'acme'").Delete(&commandIdentity{}).Error)
	require.NoError(t, f.db.Where("tenant_id = 'acme'").Delete(&commandRelease{}).Error)
	require.NoError(t, f.db.Exec("UPDATE control_admission_policies SET requested='SHADOW', effective='SHADOW', activation_epoch=NULL").Error)
}

func unenforced(r *unitswap.Request) { r.Epoch, r.Revision = 0, 0 }

// Without enforcement a claim leaves no reservation, so the claim itself must read the gate.
func (f *dispatchFixture) unenforcedClaimsObeyTheGate(t *testing.T) {
	t.Helper()
	f.stopEnforcing(t)
	c := commandRow(t, f.API, f.ctx, f.request.Body.CommandToken)
	now := time.Now()
	gate := unitswap.Gate{TenantId: "acme", DeviceID: 42, Operation: uuid.NewString()}
	for _, tc := range []struct {
		name             string
		unit, generation uint
		closed, released *time.Time
		claims           bool
	}{
		{"never replaced", 0, 0, nil, nil, true},
		{"being replaced", 0, 7, &now, nil, false},
		{"made for the replaced unit", 0, 7, &now, &now, false},
		{"made for the unit now in service", 7, 7, &now, &now, true},
	} {
		gate.Generation, gate.ClosedAt, gate.ReleasedAt = tc.generation, tc.closed, tc.released
		require.NoError(t, f.db.Save(&gate).Error)
		require.NoError(t, f.db.Where("command_id = ?", c.ID).Delete(&CommandUnit{}).Error)
		if tc.unit != 0 {
			require.NoError(t, f.db.Create(&CommandUnit{TenantId: "acme", CommandID: c.ID, UnitGeneration: sql.NullInt64{Int64: int64(tc.unit), Valid: true}}).Error)
		}
		for path, claim := range map[string]func(){
			"MarkSent":     func() { _, _, _ = f.API.MarkSent(f.ctx, c.ID) },
			"PullCommands": func() { _, _ = f.API.PullCommands(f.ctx, c.DeviceToken, 1) },
		} {
			require.NoError(t, f.db.Model(&Command{}).Where("id = ?", c.ID).UpdateColumns(map[string]any{"device_incarnation": 42,
				"status": CommandQueued, "dispatch_nonce": nil, "sent_time": nil}).Error)
			claim()
			require.Equal(t, tc.claims, loadOrFail(t, f.API, f.ctx, c.ID).DispatchNonce.Valid, "%s: %s", tc.name, path)
		}
	}
}

func TestUnenforcedClaimsObeyTheReplacementGate(t *testing.T) {
	newDispatchFixture(t).unenforcedClaimsObeyTheGate(t)
}

// Commands and sends that carry only the device token belong to the outgoing unit as well.
func (f *dispatchFixture) unenforcedSettleReadsTheToken(t *testing.T) {
	t.Helper()
	f.reserve(t)
	require.NoError(t, f.db.Model(&dispatchReservation{}).Where("1=1").Update("state", h.NotSent).Error)
	f.stopEnforcing(t)
	c := commandRow(t, f.API, f.ctx, f.request.Body.CommandToken)
	require.NoError(t, f.db.Model(&Command{}).Where("id = ?", c.ID).UpdateColumns(map[string]any{"device_incarnation": nil, "status": CommandQueued}).Error)
	b := f.closed(t, 42)

	got, err := f.settled(b, func(r *unitswap.Request) { unenforced(r); r.DeviceToken = "valve" })
	require.NoError(t, err)
	require.Zero(t, got.Open)
	require.Equal(t, string(CommandQueued), loadOrFail(t, f.API, f.ctx, c.ID).Status, "another device's command")

	var row dispatchReservation
	require.NoError(t, f.db.Take(&row).Error)
	row.Attempt.DeviceID, row.Device, row.State = 0, "pump", h.Reserved
	require.NoError(t, f.db.Select("attempt", "device", "state").Where("winning_nonce = ?", row.WinningNonce).Updates(&row).Error)
	for token, open := range map[string]int{"valve": 0, "pump": 1} {
		got, err = f.settled(b, func(r *unitswap.Request) { unenforced(r); r.DeviceToken = token })
		require.NoError(t, err)
		require.Equal(t, open, got.Open, token)
	}
	require.True(t, CommandStatus(loadOrFail(t, f.API, f.ctx, c.ID).Status).Terminal(), "a command stored without a device ID stayed open")
}

func TestUnenforcedSettleReadsTheToken(t *testing.T) {
	newDispatchFixture(t).unenforcedSettleReadsTheToken(t)
}

func TestReplacementSettlesOnlyOnceSendsEnd(t *testing.T) {
	newDispatchFixture(t).settlesOnlyOnceSendsEnd(t)
}

type noPullDevices struct{}

func (noPullDevices) PullDevices(context.Context, []string) (map[string]bool, error) { return nil, nil }

// A pull counts by its row, not by the device type's channel, which can have changed since.
func TestReplacementCountsAPullAfterTheTypeLeavesHTTPPull(t *testing.T) {
	f := newDispatchFixture(t)
	f.primaryDeviceID = 42
	f.at(h.HTTPPull, h.SiteHTTPPull)
	send := f.reserve(t)
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	f.API.PullChannels = noPullDevices{}
	b := f.closed(t, 42)
	got, err := f.settled(b, nil)
	require.NoError(t, err)
	require.Equal(t, 1, got.Open)
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	got, err = f.settled(b, nil)
	require.NoError(t, err)
	require.Zero(t, got.Open)
}

// The drain reads the ledger, so no claim may hand a command to a sender without a row in it.
func TestEveryEnforcedClaimLeavesAReservation(t *testing.T) {
	f := newDispatchFixture(t)
	f.API.qualifyAdapterSites = false
	covered := func(path string) {
		t.Helper()
		var naked int64
		require.NoError(t, f.db.Model(&Command{}).Where("dispatch_nonce IS NOT NULL AND NOT EXISTS (?)",
			f.db.Model(&dispatchReservation{}).Select("1").Where("command_id = commands.id AND winning_nonce = commands.dispatch_nonce")).
			Count(&naked).Error)
		require.Zero(t, naked, "%s claimed a command without a reservation", path)
	}
	c := commandRow(t, f.API, f.ctx, f.request.Body.CommandToken)
	paths := map[string]func(){
		"MarkSent":        func() { _, _, _ = f.API.MarkSent(f.ctx, c.ID) },
		"MarkSentByToken": func() { _, _, _ = f.API.MarkSentByToken(f.ctx, c.Token) },
		"PullCommands":    func() { _, _ = f.API.PullCommands(f.ctx, c.DeviceToken, 1) },
		"claimForPull":    func() { _, _ = f.API.claimForPull(f.ctx, c, c.DeviceToken) },
	}
	// Without a verdict a claim is refused for that alone, which would prove nothing here.
	scaleJournal(t, f.API)
	f.API.syncDispatchGroup(f.ctx, "acme", c.Name, dispatchControlEffect(*c), []Command{*c},
		dispatchScanCapture{placement: f.API.RDB.EvidencePlacementOf(f.ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now()})
	for path, claim := range paths {
		claim()
		covered(path)
	}
	send := f.reserve(t)
	covered("ReserveDispatch")
	sent := loadOrFail(t, f.API, f.ctx, c.ID)
	require.Equal(t, send.Body.Attempts[0].WinningNonce, sent.DispatchNonce.String)
	_, _, _ = f.API.ConfirmDispatch(f.ctx, c.Token, sent.DispatchNonce.String)
	covered("ConfirmDispatch")
}
