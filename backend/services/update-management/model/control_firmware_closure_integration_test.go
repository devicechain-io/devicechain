// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
)

type closurePG struct {
	*pgRollouts
	api    *Api
	policy cj.Policy
	onRead func()
}

func newClosurePG(t *testing.T, devices int) *closurePG {
	t.Helper()
	e := newPGRollouts(t, devices)
	registerIssuerPG(t, e)
	f := &closurePG{pgRollouts: e, api: e.bareReplica(),
		policy: cj.Policy{TenantId: e.tenant, Requested: control.ModeShadow, Effective: control.ModeShadow}}
	f.api.issuerEnabledForTest, f.api.issuerBoot = true, firstIssuer
	f.api.SetControlPolicySource(func(context.Context, string) (cj.Policy, error) {
		if f.onRead != nil {
			f.onRead()
		}
		return f.policy, nil
	})
	return f
}

func (f *closurePG) close() (FirmwareClosure, error) {
	return f.api.CloseFirmware(f.ctx(), "operator", "enforcing claims")
}

func (f *closurePG) reopen() (FirmwareClosure, error) {
	return f.api.ReopenFirmware(f.ctx(), "operator", "rolling back")
}

func (f *closurePG) assign() error {
	_, err := f.api.AssignArtifact(f.ctx(), "dev-0", "fw-2")
	return err
}

func requireDraining(t *testing.T, err error, updates, downloads int64) {
	t.Helper()
	var draining *FirmwareDrainingError
	require.ErrorAs(t, err, &draining)
	require.Equal(t, FirmwareDrainingError{updates, downloads}, *draining)
}

func TestClaimsV20OTAFirmwareCloseRacesAssignmentPostgres(t *testing.T) {
	for _, assignFirst := range []bool{false, true} {
		name, table := "close first", "control_firmware_closures"
		if assignFirst {
			name, table = "assign first", "update_attempts"
		}
		t.Run(name, func(t *testing.T) {
			f := newClosurePG(t, 1)
			closing := func() error { _, err := f.close(); return err }
			first, second := closing, f.assign
			if assignFirst {
				first, second = f.assign, closing
			}
			errA, errB, blocked := raceIssuer(t, f.mgr.DB(f.ctx()), table, false, first, second)
			require.NoError(t, errA)
			if assignFirst {
				requireDraining(t, errB, 1, 0)
			} else {
				require.ErrorIs(t, errB, errUpdateDeferred)
				require.Empty(t, f.inFlightAttempts(t, f.api))
			}
			require.True(t, blocked, "the second operation must queue behind the first")
		})
	}
}

func TestClaimsV20OTAFirmwareClosedRefusesAndKeepsRolloutPostgres(t *testing.T) {
	f := newClosurePG(t, 2)
	f.api.Devices = &syncDevices{err: errors.New("held")}
	id := f.start(t, f.api, "r1", 2)
	f.api.Devices = f.devices

	row, err := f.close()
	require.NoError(t, err)
	require.Equal(t, FirmwareClosed, row.State)
	again, err := f.close()
	require.NoError(t, err)
	require.Equal(t, row.Generation, again.Generation)

	require.ErrorIs(t, f.assign(), errUpdateDeferred)
	_, err = f.api.StepRollout(f.ctx(), id)
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Equal(t, 2, f.progress(t, f.api, "r1").Pending)
	require.Equal(t, RolloutRunning, f.progressState(t, f.api, "r1"))
	scope, err := f.api.issuers().capture(f.ctx())
	require.NoError(t, err)
	for _, prefix := range []string{"", cj.DownloadWorkPrefix} {
		_, err = f.api.issuers().beginWork(f.ctx(), firstIssuer, scope, prefix)
		require.ErrorIs(t, err, errUpdateDeferred, "publishing and downloads")
	}
	require.Empty(t, f.desired.sent)

	row, err = f.reopen()
	require.NoError(t, err)
	require.Equal(t, FirmwareOpen, row.State)
	_, err = f.api.StepRollout(f.ctx(), id)
	require.NoError(t, err)
	require.Len(t, f.inFlightAttempts(t, f.api), 2)
}

func TestClaimsV20OTAFirmwareCloseCountsPostgres(t *testing.T) {
	f := newClosurePG(t, 1)
	require.NoError(t, f.assign())
	db := f.mgr.DB(f.ctx())
	set := func(values map[string]any) {
		require.NoError(t, db.Model(&UpdateAttempt{}).Where("tenant_id = ?", f.tenant).Updates(values).Error)
	}
	for _, state := range []ota.State{ota.StateQueued, ota.StateUnknown} {
		set(map[string]any{"state": string(state)})
		_, err := f.close()
		requireDraining(t, err, 1, 0)
	}
	// A replaced unit's attempt keeps its last state and is over.
	set(map[string]any{"failure_platform": true, "failure_code": CodeDeviceReplaced})

	s := f.api.issuers()
	scope, err := s.capture(f.ctx())
	require.NoError(t, err)
	_, err = s.begin(f.ctx(), firstIssuer, scope) // a publish of unknown outcome
	require.NoError(t, err)
	work, err := s.beginWork(f.ctx(), firstIssuer, scope, cj.DownloadWorkPrefix)
	require.NoError(t, err)
	_, err = f.close()
	requireDraining(t, err, 0, 1)

	// As if this process had first seen the ticket a whole download window ago.
	closureDownloadSeen.Store(closureTickets{f.api.RDB, f.tenant},
		map[string]time.Time{work.WorkID: time.Now().Add(-cj.IssuerDownloadDrainWindow)})
	_, err = f.close()
	require.NoError(t, err)
	var left int64
	require.NoError(t, db.Model(&issuerWork{}).Where("tenant_id = ?", f.tenant).Count(&left).Error)
	require.EqualValues(t, 1, left, "only the expired download ticket is removed")
}

func TestClaimsV20OTAFirmwareReopenPostgres(t *testing.T) {
	f := newClosurePG(t, 1)
	closed, err := f.close()
	require.NoError(t, err)

	read := func() FirmwareClosure {
		var row FirmwareClosure
		require.NoError(t, f.mgr.DB(f.ctx()).Where("tenant_id = ?", f.tenant).Take(&row).Error)
		return row
	}
	for _, p := range []cj.Policy{
		{TenantId: f.tenant, Requested: control.ModeEnforce, Effective: control.ModeShadow},
		{TenantId: f.tenant, Requested: control.ModeShadow, Effective: control.ModeEnforce},
	} {
		f.policy = p
		// The evidence is already withdrawn, and committed, when the policy is read.
		f.onRead = func() { require.True(t, read().Withdrawn) }
		_, err = f.reopen()
		require.ErrorIs(t, err, ErrFirmwareReopenFenced)
		require.Equal(t, FirmwareClosed, read().State)
		require.ErrorIs(t, f.assign(), errUpdateDeferred)
	}

	f.onRead = nil
	restored, err := f.close()
	require.NoError(t, err)
	require.False(t, restored.Withdrawn)
	require.Greater(t, restored.Generation, closed.Generation)

	// A close between the withdrawal and the opening stands.
	f.policy = cj.Policy{TenantId: f.tenant, Requested: control.ModeShadow, Effective: control.ModeShadow}
	f.onRead = func() {
		_, err := f.close()
		require.NoError(t, err)
	}
	_, err = f.reopen()
	require.ErrorIs(t, err, errUpdateDeferred)
	require.Equal(t, FirmwareClosed, read().State)

	f.onRead = nil
	_, err = f.reopen()
	require.NoError(t, err)
	require.NoError(t, f.assign())
}

// The route verbs and the evidence: a part and a floor exist only while the closure stands.
func TestClaimsV20OTAFirmwareRoutePostgres(t *testing.T) {
	f := newClosurePG(t, 1)
	require.NoError(t, f.assign())
	run := func(verb string) (string, string) {
		route, note, err := f.api.ControlFirmwareRoute(f.ctx(), verb, "operator", "claims enforcement request r1")
		require.NoError(t, err)
		require.Equal(t, route.State == FirmwareOpen, route.Since.IsZero())
		return route.State, note
	}
	read := func() FirmwareRoute {
		route, err := f.api.ReadFirmwareRoute(f.ctx())
		require.NoError(t, err)
		return route
	}

	state, note := run(cj.RouteClose)
	require.Equal(t, FirmwareOpen, state)
	require.Contains(t, note, "1 unfinished updates")
	require.Nil(t, read().Closed)

	require.NoError(t, f.mgr.DB(f.ctx()).Model(&UpdateAttempt{}).Where("tenant_id = ?", f.tenant).
		Update("state", string(ota.StateUpdated)).Error)
	state, note = run(cj.RouteClose)
	require.Equal(t, FirmwareClosed, state)
	require.Empty(t, note)
	route := read()
	require.NotNil(t, route.Closed)
	require.Equal(t, "READY_TO_FENCE", route.Closed.Part)
	require.Positive(t, route.Closed.Generation)
	require.Positive(t, route.Closed.AdmissionGeneration)
	require.Len(t, route.Closed.Digest, 32)
	scope, err := f.api.issuers().capture(f.ctx())
	require.NoError(t, err)
	require.Equal(t, scope.ErasureEpoch, route.Floor)

	f.policy.Requested = control.ModeEnforce
	state, note = run(cj.RouteOpen)
	require.Equal(t, FirmwareWithdrawn, state)
	require.Equal(t, ErrFirmwareReopenFenced.Error(), note)
	require.Nil(t, read().Closed, "a record being reopened is no evidence")

	f.policy.Requested = control.ModeShadow
	state, _ = run(cj.RouteOpen)
	require.Equal(t, FirmwareOpen, state)
	_, _, err = f.api.ControlFirmwareRoute(f.ctx(), "DROP", "operator", "r")
	require.Error(t, err)
}
