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

// The SHADOW capture waits for a prefetch still in flight instead of recording the write as
// unverified, and the verdict it records is the one admission would give: the holder's own direct
// write is ADMITTED, another person's is MANUAL_OVER_HOLD.
func TestAttributeControlWaitsForSnapshot(t *testing.T) {
	api := NewApi(&rdb.RdbManager{})
	ctx := attributeTestTenant("acme")
	tx := &gorm.DB{Config: &gorm.Config{}}
	effect := control.Effect{Kind: control.KindDirect, Stamp: control.Stamp{Class: control.ClassManual, Writer: "principal:tester"}}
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
				read := &attributeControlRead{placement: api.RDB.EvidencePlacementOf(ctx), livePool: tx.Config.ConnPool,
					ready: make(chan struct{}), deadline: time.Now().Add(attributeControlReadBudget)}
				device := &ControlDeviceCoverage{}
				if tc.holder != "" {
					device.Claims = []ControlClaim{{Token: "hold", HolderRef: tc.holder, HolderKind: ControlHolderPrincipal,
						Class: string(control.ClassManual), Purpose: string(control.PurposeHold), Points: []byte(pointsAll), LeaseUntil: time.Now().Add(time.Hour)}}
				}
				go func() {
					time.Sleep(10 * time.Millisecond)
					read.snapshot.coverage = &ControlCoverage{At: time.Now(), Devices: map[uint]*ControlDeviceCoverage{1: device}}
					close(read.ready)
				}()
				capture := api.captureAttributeControl(ctx, tx, read)
				<-read.ready // Join the reader even if capture returned too early.
				decision := capture.decision(1, "climate", effect)
				require.Equal(t, tc.want, decision.Result, "%+v", decision)
				require.Equal(t, tc.token, decision.ClaimToken)
				// SHADOW evidence and the locked admission path judge the same effect alike.
				locked := attributeControlCapture{at: capture.at, snapshot: capture.snapshot}
				require.Equal(t, decision, locked.decision(1, "climate", effect))
			})
		})
	}
}

// The wait is one budget measured from the prefetch's launch: a capture that starts late waits
// only for what is left of it, and a timeout is an explicit gap, never a fabricated admission.
func TestAttributeControlWaitBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read := &attributeControlRead{ready: make(chan struct{}), deadline: time.Now().Add(attributeControlReadBudget)}
		time.Sleep(attributeControlReadBudget / 2)
		capture := attributeControlCapture{snapshot: read.await(t.Context())}
		require.Equal(t, read.deadline, time.Now())
		require.Equal(t, control.UnknownDecision(control.ReasonTimeout), capture.decision(1, "climate", control.Effect{}))
	})
}
