// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
)

func originPerson(ctx context.Context) context.Context {
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "alice"})
}
func originAgent(ctx context.Context) context.Context {
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: "alice", ClientId: "mcp-client"})
}
func originService(ctx context.Context) context.Context {
	return auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeService, Tenant: "acme",
		Username: "lwm2m-ingest", RegisteredClaims: jwt.RegisteredClaims{Subject: "lwm2m-ingest"}})
}

func headOf(t *testing.T, api *Api, ctx context.Context, deviceID uint, scope, key string) AttributeGeneration {
	t.Helper()
	var h AttributeGeneration
	require.NoError(t, api.RDB.DB(ctx).Where("device_id = ? AND scope = ? AND attr_key = ?", deviceID, scope, key).First(&h).Error)
	return h
}

func requireOrigin(t *testing.T, h AttributeGeneration, class control.Class, writer string) {
	t.Helper()
	got, recorded := h.Origin()
	require.Truef(t, recorded, "head %s/%s: origin not recorded (%+v)", h.Scope, h.AttrKey, h)
	require.Equal(t, control.Stamp{Class: class, Writer: writer}, got)
}

func requireNoOrigin(t *testing.T, h AttributeGeneration) {
	t.Helper()
	got, recorded := h.Origin()
	require.Falsef(t, recorded, "head %s/%s: origin %+v recorded", h.Scope, h.AttrKey, got)
}

// TestASharedWriteStampsItsHeadWithTheCallersOrigin is the per-site table for the token-derived
// sites: set, unset, restore, copy and facet import record the caller's class and writer.
func TestASharedWriteStampsItsHeadWithTheCallersOrigin(t *testing.T) {
	declared := []ConfigurationKey{{Key: "k", ValueType: "STRING"}}
	for _, tc := range []struct {
		name   string
		as     func(context.Context) context.Context
		class  control.Class
		writer string
	}{
		{"a person", originPerson, control.ClassManual, "principal:alice"},
		{"an agent", originAgent, control.ClassOptimization, "principal:alice"},
		{"an ingest service holding device:write", originService, control.ClassOptimization, "service:lwm2m-ingest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, base := configTestApi(t)
			ctx := tc.as(base)
			dev := seedConfiguredDevice(t, api, ctx, declared)

			setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v1")
			requireOrigin(t, headOf(t, api, ctx, dev.ID, "SHARED", "k"), tc.class, tc.writer)

			// Unset: the head survives an unset, and the unset is an effect.
			_, err := api.DeleteEntityAttribute(originPerson(base), string(entity.TypeDevice), "dev", "SHARED", "k")
			require.NoError(t, err)
			requireOrigin(t, headOf(t, api, ctx, dev.ID, "SHARED", "k"), control.ClassManual, "principal:alice")

			// Restore the revision that held v1, as this case's caller.
			setConfigAttr(t, api, originPerson(base), AttributeScopeShared, "k", AttributeValueString, "v1")
			target := desiredOf(t, api, ctx, "dev")
			setConfigAttr(t, api, originPerson(base), AttributeScopeShared, "k", AttributeValueString, "v2")
			_, err = api.RestoreDeviceConfiguration(ctx, "dev", target.Revision)
			require.NoError(t, err)
			requireOrigin(t, headOf(t, api, ctx, dev.ID, "SHARED", "k"), tc.class, tc.writer)

			// Copy onto a second device of the same type.
			second, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dev2", DeviceTypeToken: "sensor"})
			require.NoError(t, err)
			_, err = api.CopyDeviceConfiguration(ctx, "dev", "dev2", nil)
			require.NoError(t, err)
			requireOrigin(t, headOf(t, api, ctx, second.ID, "SHARED", "k"), tc.class, tc.writer)
		})
	}
}

func TestAFacetImportStampsTheImportersOrigin(t *testing.T) {
	api, base := facetImportFixture(t)
	ctx := originAgent(base)
	_, err := api.ImportFacetValues(ctx, []*FacetValueImportRow{{MemberType: "device", Token: "d1", Key: "floors", Value: "3"}}, false)
	require.NoError(t, err)
	var dev Device
	require.NoError(t, api.RDB.DB(ctx).Where("token = ?", "d1").First(&dev).Error)
	requireOrigin(t, headOf(t, api, ctx, dev.ID, "SHARED", "floors"), control.ClassOptimization, "principal:alice")
}

// TestASharedWriteWithoutAValidStampIsRefusedBeforeAnyWrite: a token that names nobody (no
// claims at all) cannot build a stamp, so a device SHARED write fails and writes nothing; a
// SERVER write in the same call path needs no stamp.
func TestASharedWriteWithoutAValidStampIsRefusedBeforeAnyWrite(t *testing.T) {
	api, _ := configTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme") // no token at all
	dev := seedConfiguredDevice(t, api, originPerson(ctx), []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	value := "v1"
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "dev",
		Scope: "SHARED", AttrKey: "k", ValueType: "STRING", Value: &value})
	require.ErrorIs(t, err, control.ErrInvalidStamp)
	require.Zero(t, countOf(t, api, ctx, &EntityAttribute{}))
	require.Zero(t, countOf(t, api, ctx, &AttributeGeneration{}))

	for name, stamp := range map[string]control.Stamp{
		"zero":       {},
		"no writer":  {Class: control.ClassManual},
		"bad class":  {Class: "manual", Writer: "principal:alice"},
		"bad prefix": {Class: control.ClassManual, Writer: "alice"},
	} {
		err := api.runDeviceAttributeTx(ctx, "set", func(tx *gorm.DB) error {
			_, err := api.applyAttributePatchTx(ctx, tx, "device", dev.ID, AttributePatch{
				{Scope: "SERVER", Key: "s", ValueType: "STRING", Value: &value, LastUpdated: time.Now()},
				{Scope: "SHARED", Key: "k", ValueType: "STRING", Value: &value, LastUpdated: time.Now()},
			}, stamp)
			return err
		})
		require.ErrorIsf(t, err, control.ErrInvalidStamp, name)
		require.Zerof(t, countOf(t, api, ctx, &EntityAttribute{}), "%s: a refused patch wrote a value", name)
	}

	// A non-device entity, or a device's other scopes, need no stamp.
	_, err = api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "dev",
		Scope: "SERVER", AttrKey: "s", ValueType: "STRING", Value: &value})
	require.NoError(t, err)
	requireNoOrigin(t, headOf(t, api, ctx, dev.ID, "SERVER", "s"))
}

// TestAMixedPatchStampsOnlyItsSharedOps: a patch can mix scopes, so the stamp is decided per op,
// and a non-SHARED bump writes NULL explicitly on the conflict arm: a head that somehow carried a
// class keeps none once a write it does not describe moves it.
func TestAMixedPatchStampsOnlyItsSharedOps(t *testing.T) {
	api, ctx := configTestApi(t)
	ctx = originPerson(ctx)
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	value := "v1"
	patch := func(v string) AttributePatch {
		return AttributePatch{
			{Scope: "SERVER", Key: "k", ValueType: "STRING", Value: &v, LastUpdated: time.Now()},
			{Scope: "SHARED", Key: "k", ValueType: "STRING", Value: &v, LastUpdated: time.Now()},
		}
	}
	require.NoError(t, api.runDeviceAttributeTx(ctx, "set", func(tx *gorm.DB) error {
		_, err := api.applyAttributePatchTx(ctx, tx, "device", dev.ID, patch(value), attributeStampFor(ctx))
		return err
	}))
	requireOrigin(t, headOf(t, api, ctx, dev.ID, "SHARED", "k"), control.ClassManual, "principal:alice")
	requireNoOrigin(t, headOf(t, api, ctx, dev.ID, "SERVER", "k"))

	// Plant a class on the SERVER head for its current generation, then move it.
	server := headOf(t, api, ctx, dev.ID, "SERVER", "k")
	require.NoError(t, api.RDB.DB(ctx).Model(&AttributeGeneration{}).Where("id = ?", server.ID).Updates(map[string]any{
		"origin_class": "MANUAL", "origin_writer": "principal:mallory", "origin_generation": server.Generation}).Error)
	requireOrigin(t, headOf(t, api, ctx, dev.ID, "SERVER", "k"), control.ClassManual, "principal:mallory")
	require.NoError(t, api.runDeviceAttributeTx(ctx, "set", func(tx *gorm.DB) error {
		_, err := api.applyAttributePatchTx(ctx, tx, "device", dev.ID, patch("v2"), attributeStampFor(ctx))
		return err
	}))
	moved := headOf(t, api, ctx, dev.ID, "SERVER", "k")
	require.Greater(t, moved.Generation, server.Generation)
	require.False(t, moved.OriginClass.Valid || moved.OriginWriter.Valid || moved.OriginGeneration.Valid,
		"a non-SHARED bump kept origin columns: %+v", moved)
}

// TestASkipUnchangedNoOpKeepsTheStampAndGeneration: a restore that changes nothing does not bump,
// so the head keeps the stamp of the write whose value still stands.
func TestASkipUnchangedNoOpKeepsTheStampAndGeneration(t *testing.T) {
	api, base := configTestApi(t)
	person := originPerson(base)
	dev := seedConfiguredDevice(t, api, person, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	setConfigAttr(t, api, person, AttributeScopeShared, "k", AttributeValueString, "v1")
	before := headOf(t, api, person, dev.ID, "SHARED", "k")
	value := "v1"
	require.NoError(t, api.runDeviceAttributeTx(base, "restore", func(tx *gorm.DB) error {
		_, err := api.applyAttributePatchTx(base, tx, "device", dev.ID, AttributePatch{{Scope: "SHARED", Key: "k",
			ValueType: "STRING", Value: &value, LastUpdated: time.Now(), SkipUnchanged: true}},
			control.Stamp{Class: control.ClassOptimization, Writer: "principal:bot"})
		return err
	}))
	after := headOf(t, api, person, dev.ID, "SHARED", "k")
	require.Equal(t, before.Generation, after.Generation)
	requireOrigin(t, after, control.ClassManual, "principal:alice")
}

// v110BumpSQL is the shape of a v1.10 pod's generation bump on SQLite (v1.10.0
// model/api_attribute_generation.go bumpAttributeGenerationTx): its conflict arm sets generation
// and updated_at only, so it leaves the origin columns as a newer pod wrote them.
const v110BumpSQL = `INSERT INTO entity_attribute_generations (tenant_id, device_id, scope, attr_key, generation, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (tenant_id, device_id, scope, attr_key) DO UPDATE SET generation = excluded.generation, updated_at = excluded.updated_at`

// TestAPreviousReleaseBumpLeavesTheOriginUnrecorded: a stamped write, then an old pod's bump of the
// same head. The class it leaves behind describes the value the old pod replaced, so it must read
// as unrecorded, never as the MANUAL it was.
func TestAPreviousReleaseBumpLeavesTheOriginUnrecorded(t *testing.T) {
	api, base := configTestApi(t)
	ctx := originPerson(base)
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	setConfigAttr(t, api, ctx, AttributeScopeShared, "k", AttributeValueString, "v1")
	stamped := headOf(t, api, ctx, dev.ID, "SHARED", "k")
	requireOrigin(t, stamped, control.ClassManual, "principal:alice")

	require.NoError(t, api.RDB.Database.Exec(v110BumpSQL, "acme", dev.ID, "SHARED", "k", stamped.Generation+1, time.Now()).Error)
	old := headOf(t, api, ctx, dev.ID, "SHARED", "k")
	require.Equal(t, "MANUAL", old.OriginClass.String, "the old pod's bump left the class in place, as it does")
	requireNoOrigin(t, old)

	// A v1.10 pod's insert of a new head names none of the columns.
	require.NoError(t, api.RDB.Database.Exec(v110BumpSQL, "acme", dev.ID, "SHARED", "fresh", int64(1), time.Now()).Error)
	requireNoOrigin(t, headOf(t, api, ctx, dev.ID, "SHARED", "fresh"))
}

func TestOriginReadsOnlyARecordedStampForTheCurrentGeneration(t *testing.T) {
	ok := AttributeGeneration{Generation: 7, OriginClass: sql.NullString{String: "MANUAL", Valid: true},
		OriginWriter: sql.NullString{String: "principal:alice", Valid: true}, OriginGeneration: sql.NullInt64{Int64: 7, Valid: true}}
	_, recorded := ok.Origin()
	require.True(t, recorded)
	for name, mutate := range map[string]func(*AttributeGeneration){
		"stale generation": func(h *AttributeGeneration) { h.OriginGeneration.Int64 = 6 },
		"null generation":  func(h *AttributeGeneration) { h.OriginGeneration = sql.NullInt64{} },
		"null class":       func(h *AttributeGeneration) { h.OriginClass = sql.NullString{} },
		"unknown class":    func(h *AttributeGeneration) { h.OriginClass.String = "TOMORROW" },
		"null writer":      func(h *AttributeGeneration) { h.OriginWriter = sql.NullString{} },
		"bad writer":       func(h *AttributeGeneration) { h.OriginWriter.String = "alice" },
	} {
		h := ok
		mutate(&h)
		got, recorded := h.Origin()
		require.Falsef(t, recorded, "%s: read %+v", name, got)
		require.Equal(t, control.Stamp{}, got, name)
	}
}

// TestAFleetLineStampsTheOperationsContractNotTheDriver: a fleet line posts MANUAL for an
// operation a person defined and started (HUMAN_DIRECT), whoever's lease drives it, with the
// operation as the writer; a contract of any other kind posts OPTIMIZATION.
//
// 🔴 MANUAL HERE RESTS ON A GATE ELSEWHERE: HUMAN_DIRECT is written for every operation, and it is
// true only because fleetCaller refuses agents, service accounts and services at create and start
// (graphql TestBulkChangeAuthorizationMatrix).
func TestAFleetLineStampsTheOperationsContractNotTheDriver(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		class control.Class
	}{
		{FleetApprovalHumanDirect, control.ClassManual},
		{"AGENT_APPROVED", control.ClassOptimization},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e := postFixture(t, "v1", false)
			if tc.kind != FleetApprovalHumanDirect {
				require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperationContract{}).
					Where("operation_id = ?", e.op.ID).Update("approval_kind", tc.kind).Error)
			}
			// The driver's own token is an agent's: it must not reach the stamp.
			e.ctx = originAgent(e.ctx)
			require.Equal(t, FleetPosted, e.post(t).Outcome)
			requireOrigin(t, headOf(t, e.api, e.ctx, e.dev.ID, "SHARED", "k"), tc.class, "fleetop:"+e.op.Token)
		})
	}
	t.Run("a missing contract fails the post", func(t *testing.T) {
		e := postFixture(t, "v1", false)
		require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", e.op.ID).Delete(&FleetOperationContract{}).Error)
		_, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
		require.Error(t, err)
		require.False(t, errors.Is(err, gorm.ErrRecordNotFound), "read as a vanished target: %v", err)
		_, present := attrOf(t, e)
		require.False(t, present)
	})
}
