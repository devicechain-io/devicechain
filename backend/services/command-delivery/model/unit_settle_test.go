// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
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
	in := unitswap.Request{Binding: b, Target: "cd-pod", Deadline: time.Now().Add(time.Second), Epoch: 17, Revision: 3}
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
