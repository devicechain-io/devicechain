// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func installInterlock(api *Api, device string) *control.Observation {
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	obs := &control.Observation{Policy: stamp, Device: device, Fact: "idle", At: time.Now()}
	api.interlocks = func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
		return control.Interlock{Version: 1, Policy: stamp,
			Require: &control.Precondition{Fact: "idle", Want: true, MaxAge: time.Minute}}, obs, nil
	}
	return obs
}

func TestPartialBatchRecordsInterlockRefusalBeforeCeiling(t *testing.T) {
	api, _ := commandActivationFixture(t)
	ctx := machineryCtx(tenantCtx())
	api.DefaultHeldCommandCeiling = 1
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	observed := time.Now()
	api.interlocks = func(_ *gorm.DB, device, _ string) (control.Interlock, *control.Observation, error) {
		rule := control.Interlock{Version: 1, Policy: stamp,
			Require: &control.Precondition{Fact: "idle", Want: true, MaxAge: time.Minute}}
		return rule, &control.Observation{Policy: stamp, Device: device, Fact: "idle",
			At: observed, Value: device != "busy"}, nil
	}
	req := batchRequest("interlocked", []string{"busy", "free", "overflow"})
	var refusal *EnqueueRejected
	_, err := api.CreateCommandBatch(ctx, req)
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, RejectionCode(control.ReasonPreconditionFailed), refusal.Code)

	req.AllowPartial = true
	observed = time.Now().Add(-time.Hour)
	_, err = api.CreateCommandBatch(ctx, req)
	require.ErrorIs(t, err, errControlDeferred)
	var count int64
	for _, model := range []any{&CommandBatch{}, &Command{}} {
		require.NoError(t, api.RDB.DB(ctx).Model(model).Count(&count).Error)
		require.Zero(t, count)
	}

	observed = time.Now()
	batch, err := api.CreateCommandBatch(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, batch.Accepted)
	written := commandsOf(t, api, ctx, batch.Token)
	require.Len(t, written, 1)
	require.Equal(t, "free", written[0].DeviceToken)
	var denied []BatchDeviceRefusal
	require.NotNil(t, batch.Refusals)
	require.NoError(t, json.Unmarshal(*batch.Refusals, &denied))
	require.Len(t, denied, 2)
	require.Equal(t, "busy", denied[0].DeviceToken)
	require.Equal(t, RejectionCode(control.ReasonPreconditionFailed), denied[0].Code)
	require.Equal(t, "overflow", denied[1].DeviceToken)
	require.Equal(t, RejectHeldCeilingExceeded, denied[1].Code)
}

func TestCommandInterlockBeforeEnqueueAndDispatch(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	obs := installInterlock(api, "pump")
	request := &CommandCreateRequest{Token: "test", DeviceToken: "pump", Name: "reboot"}
	_, err := api.CreateCommand(ctx, request)
	var refusal *EnqueueRejected
	require.ErrorAs(t, err, &refusal)
	require.Equal(t, string(control.ReasonPreconditionFailed), string(refusal.Code))
	obs.Value = true
	cmd, err := api.CreateCommand(ctx, request)
	require.NoError(t, err)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(ctx) })
	api.syncDispatchGroup(ctx, "acme", cmd.Name, dispatchControlEffect(*cmd), []Command{*cmd},
		dispatchScanCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: rdb.TenantIncarnation{Known: true}, at: time.Now().UTC()})
	obs.At = time.Now().Add(-time.Hour)
	_, won, err := api.MarkSent(ctx, cmd.ID)
	require.ErrorIs(t, err, errControlDeferred)
	require.False(t, won)
	require.Equal(t, CommandQueued.String(), loadOrFail(t, api, ctx, cmd.ID).Status)
	obs.At = time.Now()
	nonce, won, err := api.MarkSent(ctx, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	obs.Value = false
	require.ErrorAs(t, api.CheckDispatchHandoff(ctx, cmd, nonce), &refusal)
	require.Equal(t, string(control.ReasonPreconditionFailed), string(refusal.Code))
}
