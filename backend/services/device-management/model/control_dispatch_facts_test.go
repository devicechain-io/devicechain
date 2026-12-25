// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func dispatchRequest(dispatch bool) *ControlAdmissionRequest {
	return &ControlAdmissionRequest{IncludeCoverageEpoch: true, IncludeMembershipVersion: dispatch, DeviceTokens: []string{"d-arid"},
		PointKey: "setpoint", OriginClass: string(control.ClassManual), Kind: control.KindDirect}
}

type dispatchRig struct {
	api      *Api
	ctx      context.Context
	db       *gorm.DB
	replaced *bool // set to withdraw the route's verification key: the route is then refused
}

func newDispatchRig(t *testing.T) dispatchRig {
	api, ctx, _ := controlFixture(t)
	replaced := new(bool)
	ctx = signedFloorContextFor(t, ctx, enableLogicalFloors(t), 0, replaced)
	tenant, _ := core.TenantFromContext(ctx)
	ctx = auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Tenant: tenant, Authorities: []string{"device:read"}})
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&holdIntent{}, &controlProjection{}))
	return dispatchRig{api, ctx, db, replaced}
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
	added := 3
	if control.Enforced {
		added++ // the floor's route, read from the tenant's policy
	}
	require.Equal(t, off+added, on)
}

func countStatements(t *testing.T, r dispatchRig, req *ControlAdmissionRequest) (int, *ControlAdmissionEvidence, error) {
	n := 0
	require.NoError(t, r.api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:count-all", func(*gorm.DB) { n++ }))
	defer r.api.RDB.Database.Callback().Query().Remove("test:count-all")
	got, err := r.api.ControlAdmissionEvidenceFor(r.ctx, req)
	return n, got, err
}

// With claims off a dispatch read is an ordinary evidence read: no fact is told, no statement is
// added, and a tenant whose purge fence stands (which the floor read would refuse) is answered as
// before.
func TestDispatchFactsAreNullAndFreeWithClaimsOff(t *testing.T) {
	r := newDispatchRig(t)
	attributeClaimsEnabled = false
	off, _, err := countStatements(t, r, dispatchRequest(false))
	require.NoError(t, err)
	on, got, err := countStatements(t, r, dispatchRequest(true))
	require.NoError(t, err)
	require.Equal(t, off, on, "a dispatch read added statements with claims off")
	require.NotNil(t, got.Dispatch)
	require.Nil(t, got.Dispatch.Clear)
	require.Nil(t, got.Dispatch.Floor)
	require.Nil(t, got.Dispatch.Activation)

	tenant, _ := core.TenantFromContext(r.ctx)
	sys := r.api.RDB.Database.WithContext(core.WithSystemContext(r.ctx))
	require.NoError(t, sys.AutoMigrate(&rdb.PurgedTenant{}))
	require.NoError(t, sys.Create(&rdb.PurgedTenant{Token: tenant, Epoch: got.At.Add(-time.Hour), PlantedAt: got.At.Add(-time.Hour)}).Error)
	purged, err := r.api.ControlAdmissionEvidenceFor(r.ctx, dispatchRequest(true))
	require.NoError(t, err, "a standing purge fence failed an evidence read with claims off")
	require.Equal(t, got.Entries, purged.Entries)
	require.Nil(t, purged.Dispatch.Floor)
}

// A route refusal (SHADOW, or no signed route yet) leaves the facts unknown and keeps the entries;
// a database error still fails the read.
func TestDispatchRouteRefusalKeepsEntriesAndDatabaseErrorFails(t *testing.T) {
	r := newDispatchRig(t)
	whole := r.facts(t)
	require.NotNil(t, whole.Dispatch.Floor)
	*r.replaced = true
	got, err := r.api.ControlAdmissionEvidenceFor(r.ctx, dispatchRequest(true))
	require.NoError(t, err, "a refused route failed the whole answer")
	require.Equal(t, whole.Entries, got.Entries)
	require.Nil(t, got.Dispatch.Floor)
	require.Nil(t, got.Dispatch.Clear, "a clearance was told beside an unknown floor")
	require.Nil(t, got.Dispatch.Activation)

	*r.replaced = false
	sys := r.api.RDB.Database.WithContext(core.WithSystemContext(r.ctx))
	require.NoError(t, sys.Migrator().DropTable(&holdIntent{}))
	_, err = r.api.ControlAdmissionEvidenceFor(r.ctx, dispatchRequest(true))
	require.Error(t, err, "a database error was swallowed")
}
