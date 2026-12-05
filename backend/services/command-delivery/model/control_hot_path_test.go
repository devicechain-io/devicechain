// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWarmEnqueueReusesOneProofAcrossTheBatch(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := tenantCtx()
	clock := time.Now()
	api.controlEvidenceNow = func() time.Time { return clock }
	reads := 0
	api.ControlEvidence = readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
		reads++
		return ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{devices[0]: neverHeldEvidence}}, nil
	})
	devices := deviceTokens(1000)
	effect := ControlEffect{Class: control.ClassManual, Kind: control.KindBulk}
	api.controlEvidenceFor(ctx, evidencePathBatch, devices[:1], "reboot", effect, true)
	receipt := new(enqueueControlReceipt)
	evidence := api.controlEvidenceFor(ctx, evidencePathBatch, devices, "reboot", effect, true, receipt)
	require.Equal(t, 1, reads)
	require.Nil(t, evidence.devices, "a shared cache proof should require no per-device evidence map")
	require.Nil(t, evidence.cached, "a shared cache proof should require no per-device proof map")
	require.Nil(t, receipt.devices, "a shared cache proof should require no per-device audit map")
	for _, device := range []string{devices[0], devices[len(devices)-1]} {
		cmd := &Command{DeviceToken: device}
		stampControlEvidence(cmd, evidence)
		require.True(t, cmd.ControlWouldRefuse.Valid)
		require.Equal(t, string(control.OutcomeAdmitted), cmd.ControlWouldRefuse.String)
		decision := receipt.row("A", "hot-path", device, "reboot").Decision
		require.Equal(t, control.GenerationEnqueueCache, decision.GenerationFrom)
	}
	clock = clock.Add(DefaultControlEvidenceNeverHeldTTL)
	cmd := &Command{DeviceToken: devices[0]}
	stampControlEvidence(cmd, evidence)
	requireNoEvidence(t, cmd)
}

func TestConfirmDispatchWinnerUsesOneCommandStatement(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := tenantCtx()
	command := enqueueFor(t, api, ctx, "hot-path", "device")
	nonce, won, err := api.MarkSent(ctx, command.ID)
	require.NoError(t, err)
	require.True(t, won)

	var updates int
	require.NoError(t, api.RDB.Database.Callback().Update().After("gorm:update").Register("test:count-command-updates", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" {
			updates++
		}
	}))
	next, won, err := api.ConfirmDispatch(ctx, command.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEmpty(t, next)
	require.NotEqual(t, nonce, next)
	require.Equal(t, 1, updates, "successful nonce rotation should use one command UPDATE")
}
