// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
)

// actingEnv is an intent that may act on driveFixture's devices.
type actingEnv struct {
	*driveEnv
	offer IntentExecutionOffer
}

func actingFixture(t *testing.T, n int) *actingEnv {
	t.Helper()
	d := driveFixture(t, n, FleetSafetyRequest{})
	db := d.api.RDB.DB(d.ctx)
	require.NoError(t, db.AutoMigrate(&IntentExecutionPolicy{}, &IntentOffer{}, &IntentPermit{}, &IntentPermitDevice{}))
	// driveFixture's own operation is not part of these tests.
	_, err := d.api.AbortFleetOperation(d.ctx, "drv", alice.Name)
	require.NoError(t, err)
	return actingOn(t, d)
}

// actingOn lets an intent act on the devices of any fixture whose configuration key is k.
func actingOn(t *testing.T, d *driveEnv) *actingEnv {
	t.Helper()
	d.api.IntentActing = true
	// The interval, dwell and expiry tests read one clock that they move.
	previous := fleetClock
	now := time.Now().UTC()
	d.now = now
	e := &actingEnv{driveEnv: d}
	fleetClock = func() time.Time { return e.now }

	value := "v1"
	spec := intent.Spec{Target: intent.Target{GroupToken: "lamps", GroupVersion: 1}, Class: intent.ClassOptimization,
		Point: intent.Point{ConfigKey: "k"}, Value: intent.Value{ValueType: "STRING", Value: &value},
		Ceiling: intent.Ceiling{MaxDevices: 100}, Reconcile: intent.Reconcile{MinIntervalSeconds: 300, MaxLinesPerReconcile: 50,
			MaxActuationsPerDevicePerDay: 2, ManualDwellSeconds: 3600}}
	doc, err := intent.Canonical(spec)
	require.NoError(t, err)
	digest, err := intent.SpecDigest(spec)
	require.NoError(t, err)
	e.offer = IntentExecutionOffer{IntentID: 7, Epoch: 3, IntentToken: "dim-lamps", Version: 2, ApprovalRound: 1,
		CompilerBuild: intent.CompilerBuild, Spec: string(doc), SpecDigest: digest,
		ApprovalDigest: "sha256:" + strings.Repeat("a", 64), ExpiresAt: now.Add(48 * time.Hour),
		Reviewers: []PrincipalIncarnation{{Principal: "rae", Incarnation: "i1"}}}
	for _, dev := range d.devs {
		e.offer.Members = append(e.offer.Members, int64(dev.ID))
	}
	t.Cleanup(func() { fleetClock = previous })
	return e
}

func (e *actingEnv) row(t *testing.T) *IntentExecution {
	t.Helper()
	row, err := e.api.IntentExecution(e.ctx, e.offer.IntentToken)
	require.NoError(t, err)
	return row
}

func TestAnIntentActsOnlyWhenEverySwitchIsOn(t *testing.T) {
	t.Run("instance", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.api.IntentActing = false
		_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
		requireFleetCode(t, err, IntentExecutionUnavailable)
		_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
		requireFleetCode(t, err, IntentExecutionUnavailable)
	})
	t.Run("tenant", func(t *testing.T) {
		e := actingFixture(t, 1)
		policy, err := e.api.IntentExecutionPolicy(e.ctx)
		require.NoError(t, err)
		require.False(t, policy.Enabled, "no row is off")
		_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
		requireFleetCode(t, err, IntentExecutionTenantOff)
	})
	t.Run("intent", func(t *testing.T) {
		e := actingFixture(t, 1)
		_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
		require.NoError(t, err)
		_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
		require.NoError(t, err)
		require.Zero(t, e.row(t).Permit.ID, "an offer is not a permit")
	})
}

func TestPermitsAreListedInOrder(t *testing.T) {
	e := actingFixture(t, 1)
	db := e.api.RDB.DB(e.ctx)
	for _, letter := range []string{"b", "a", "c"} {
		require.NoError(t, db.Create(&IntentPermit{IntentTerms: IntentTerms{IntentToken: letter, ApprovalDigest: letter}}).Error)
	}
	rows, err := e.api.IntentPermits(e.ctx)
	require.NoError(t, err)
	require.Equal(t, "bac", rows[0].IntentToken+rows[1].IntentToken+rows[2].IntentToken)
}
