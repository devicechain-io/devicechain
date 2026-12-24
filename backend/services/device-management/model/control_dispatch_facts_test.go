// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func dispatchRequest(dispatch bool) *ControlAdmissionRequest {
	return &ControlAdmissionRequest{IncludeCoverageEpoch: true, IncludeMembershipVersion: dispatch, DeviceTokens: []string{"d-arid"},
		PointKey: "setpoint", OriginClass: string(control.ClassManual), Kind: control.KindDirect}
}

type dispatchRig struct {
	api *Api
	ctx context.Context
	db  *gorm.DB
}

func newDispatchRig(t *testing.T) dispatchRig {
	api, ctx, _ := controlFixture(t)
	ctx = signedFloorContext(t, ctx, enableLogicalFloors(t))
	tenant, _ := core.TenantFromContext(ctx)
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Tenant: tenant, Authorities: []string{"device:read"}})
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&holdIntent{}, &controlProjection{}))
	return dispatchRig{api, ctx, db}
}

func (r dispatchRig) facts(t *testing.T) *ControlAdmissionEvidence {
	got, err := r.api.ControlAdmissionEvidenceFor(r.ctx, dispatchRequest(true))
	require.NoError(t, err)
	require.NotNil(t, got.Dispatch)
	return got
}

func TestDispatchFactsAreOneSnapshotAndTellNothingByDefault(t *testing.T) {
	r := newDispatchRig(t)
	got := r.facts(t)
	require.NotNil(t, got.Dispatch.Clear)
	require.True(t, *got.Dispatch.Clear)
	require.NotNil(t, got.Dispatch.Floor)
	require.True(t, got.Dispatch.Floor.ObservedAt.Equal(got.At), "the floor and the entries have two instants")
	require.Equal(t, got.Generation, got.Dispatch.Floor.Generation)
	require.Nil(t, got.Dispatch.Activation, "no policy row is no activation")
	epoch := int64(5)
	sys := r.api.RDB.Database.WithContext(core.WithSystemContext(r.ctx))
	require.NoError(t, sys.Create(&controlProjection{Policy: controljournal.Policy{TenantId: got.Dispatch.Floor.Tenant, Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 8}, ActivationEpoch: &epoch}).Error)
	require.Nil(t, r.facts(t).Dispatch.Activation, "a shadow policy is not an enforced activation")
	require.NoError(t, sys.Model(&controlProjection{}).Where("tenant_id = ?", got.Dispatch.Floor.Tenant).
		Updates(map[string]any{"requested": control.ModeEnforce, "effective": control.ModeEnforce, "revision": 9, "activation_epoch": epoch}).Error)
	require.Equal(t, &control.PolicyStamp{Tenant: got.Dispatch.Floor.Tenant, Epoch: 5, Revision: 9}, r.facts(t).Dispatch.Activation)
}

func TestDispatchClearIsNotTrueWithAnyOutstandingHold(t *testing.T) {
	r := newDispatchRig(t)
	tenant, _ := core.TenantFromContext(r.ctx)
	sys := r.api.RDB.Database.WithContext(core.WithSystemContext(r.ctx))
	// Another tenant's hold, whatever its phase, is not this tenant's.
	require.NoError(t, sys.Create(&holdIntent{TenantId: "someone-else", RequestID: "theirs", Phase: holdPending}).Error)
	require.True(t, *r.facts(t).Dispatch.Clear)
	for _, phase := range []string{holdPending, "COMMITTED"} {
		require.NoError(t, sys.Create(&holdIntent{TenantId: tenant, RequestID: "mine", Phase: phase}).Error)
		require.False(t, *r.facts(t).Dispatch.Clear, phase)
		require.NoError(t, sys.Model(&holdIntent{}).Where("tenant_id = ? AND request_id = ?", tenant, "mine").Update("reopened", true).Error)
		require.True(t, *r.facts(t).Dispatch.Clear, "a delivered hold is over")
		require.NoError(t, sys.Where("tenant_id = ?", tenant).Delete(&holdIntent{}).Error)
	}
}

// A read that did not ask for dispatch facts runs exactly the statements it ran before them: the
// three the facts add (the floor's head, the hold, the activation policy) run only when asked.
func TestNoDispatchNoDispatchQueries(t *testing.T) {
	r := newDispatchRig(t)
	count := func(dispatch bool) (all int, holds int) {
		require.NoError(t, r.api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:count", func(tx *gorm.DB) {
			all++
			if strings.HasSuffix(tx.Statement.Table, "control_hold_intents") {
				holds++
			}
		}))
		defer r.api.RDB.Database.Callback().Query().Remove("test:count")
		got, err := r.api.ControlAdmissionEvidenceFor(r.ctx, dispatchRequest(dispatch))
		require.NoError(t, err)
		require.Equal(t, dispatch, got.Dispatch != nil)
		return all, holds
	}
	off, offHolds := count(false)
	on, onHolds := count(true)
	require.Zero(t, offHolds)
	require.Equal(t, 1, onHolds)
	require.Equal(t, off+3, on)
}
