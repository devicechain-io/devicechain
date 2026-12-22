// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func pendingAttributeRead(api *Api, tx *gorm.DB) *attributeControlRead {
	return &attributeControlRead{placement: api.RDB.EvidencePlacementOf(attributeTestTenant("acme")), livePool: tx.Config.ConnPool,
		ready: make(chan struct{}), deadline: time.Now().Add(attributeControlReadBudget)}
}

func heldCoverage(holder string, lease time.Duration) *ControlCoverage {
	device := &ControlDeviceCoverage{}
	if holder != "" {
		device.Claims = []*ControlClaim{{Token: "hold", HolderRef: holder, HolderKind: ControlHolderPrincipal,
			Class: string(control.ClassManual), Purpose: string(control.PurposeHold), Points: []byte(pointsAll), LeaseUntil: time.Now().Add(lease)}}
	}
	return &ControlCoverage{At: time.Now(), Devices: map[uint]*ControlDeviceCoverage{1: device}}
}

var manualTester = control.Effect{Kind: control.KindDirect, Stamp: control.Stamp{Class: control.ClassManual, Writer: "principal:tester"}}

// A direct write joins a prefetch still in flight before it opens its transaction, instead of
// recording the write as unverified, and the verdict it records is admission's: the holder's own
// direct write is ADMITTED, another person's is MANUAL_OVER_HOLD.
func TestAttributeControlWaitsForSnapshot(t *testing.T) {
	api := NewApi(&rdb.RdbManager{})
	ctx := attributeTestTenant("acme")
	tx := &gorm.DB{Config: &gorm.Config{}}
	for _, tc := range []struct {
		name, holder string
		want         control.Outcome
		token        string
	}{
		{name: "unheld", want: control.OutcomeAdmitted},
		{name: "own hold", holder: "principal:tester", want: control.OutcomeAdmitted},
		{name: "another person's hold", holder: "principal:colleague", want: control.OutcomeManualOverHold, token: "hold"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				read := pendingAttributeRead(api, tx)
				go func() {
					time.Sleep(10 * time.Millisecond)
					read.publish(attributeControlSnapshot{coverage: heldCoverage(tc.holder, time.Hour)})
				}()
				api.awaitAttributeControl(ctx, read)
				decision := api.captureAttributeControl(ctx, tx, read).decision(1, "climate", manualTester)
				require.Equal(t, tc.want, decision.Result, "%+v", decision)
				require.Equal(t, tc.token, decision.ClaimToken)
			})
		})
	}
}

// The wait is one budget measured from the prefetch's launch: a writer that joins late waits only
// for what is left of it, and a timeout is an explicit gap, never a fabricated admission. A writer
// that does not join (bulk posting, facet import) never blocks and records the write as
// unverified, as before.
func TestAttributeControlWaitBudget(t *testing.T) {
	api := NewApi(&rdb.RdbManager{})
	ctx := attributeTestTenant("acme")
	tx := &gorm.DB{Config: &gorm.Config{}}
	synctest.Test(t, func(t *testing.T) {
		read := pendingAttributeRead(api, tx)
		started := time.Now()
		require.Equal(t, control.UnknownDecision(control.ReasonWriteBoundaryUnverified),
			api.captureAttributeControl(ctx, tx, read).decision(1, "climate", manualTester))
		require.Equal(t, started, time.Now(), "a capture that was not joined must not block")

		time.Sleep(attributeControlReadBudget / 2)
		api.awaitAttributeControl(ctx, read)
		require.Equal(t, read.deadline, time.Now())
		require.Equal(t, control.UnknownDecision(control.ReasonTimeout),
			api.captureAttributeControl(ctx, tx, read).decision(1, "climate", manualTester))
	})
}

// A snapshot published after the budget is a TIMEOUT even when the writer only looks after it
// arrived: lateness is judged where the result is published, not where it is read.
func TestAttributeControlLatePublication(t *testing.T) {
	api := NewApi(&rdb.RdbManager{})
	ctx := attributeTestTenant("acme")
	tx := &gorm.DB{Config: &gorm.Config{}}
	synctest.Test(t, func(t *testing.T) {
		read := pendingAttributeRead(api, tx)
		go func() {
			time.Sleep(attributeControlReadBudget + time.Millisecond)
			read.publish(attributeControlSnapshot{coverage: heldCoverage("", time.Hour)})
		}()
		time.Sleep(2 * attributeControlReadBudget)
		api.awaitAttributeControl(ctx, read)
		require.Equal(t, control.UnknownDecision(control.ReasonTimeout),
			api.captureAttributeControl(ctx, tx, read).decision(1, "climate", manualTester))
	})
}

// A verdict is aged from the snapshot's publication, not from a capture that started before the
// read finished: a hold with 60 ms left when it was read still decides a write 15 ms later.
func TestAttributeControlAgesFromObservation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		capture := attributeControlCapture{at: time.Now()}
		time.Sleep(60 * time.Millisecond)
		read := &attributeControlRead{ready: make(chan struct{}), deadline: time.Now().Add(attributeControlReadBudget)}
		read.publish(attributeControlSnapshot{coverage: heldCoverage("principal:colleague", 60*time.Millisecond)})
		capture.snapshot = read.snapshot
		time.Sleep(15 * time.Millisecond)
		decision := capture.decision(1, "climate", manualTester)
		require.Equal(t, control.OutcomeManualOverHold, decision.Result, "%+v", decision)
		require.NotNil(t, decision.ValidUntil)

		// Past the lease the same capture is expired, so the check is still made.
		time.Sleep(50 * time.Millisecond)
		require.Equal(t, control.ReasonVerdictExpired, capture.decision(1, "climate", manualTester).Reason)
	})
}
