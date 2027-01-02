// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var edgeProbe = []contract.EdgePair{{Child: "probe", Rule: "r1"}}

func edgeFixture(t *testing.T, api *Api, ctx context.Context) context.Context {
	t.Helper()
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Authorities = []string{string(auth.DeviceWrite), string(auth.DeviceRead)}
	d := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: edgeRulesKey, ValueType: "JSON"}, {Key: "mode", ValueType: "STRING"}})
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "probe", DeviceTypeToken: "sensor", GatewayToken: &d.Token})
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() == "sqlite" {
		require.NoError(t, db.AutoMigrate(&EdgeAgent{}, &EdgeRuleReport{}))
	}
	api.EdgeAlarmsWriter = &previewWriter{}
	api.CompileEdgeRules = func(ctx context.Context, pairs []contract.EdgePair, profiles map[string]contract.EdgeProfile) ([]json.RawMessage, error) {
		tenant, _ := core.TenantFromContext(ctx)
		rule, ok := profiles[pairs[0].Child].Rules[pairs[0].Rule]
		if !ok || profiles[pairs[0].Child].Tenant != tenant {
			return nil, errEdgeChanged
		}
		return []json.RawMessage{json.RawMessage(rule.Definition)}, nil
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	status := ota.EdgeAgentStatus{Version: "fixture", OS: "linux", Arch: "arm64", StartedAt: now, EverySeconds: 60,
		EdgeRules: &ota.EdgeRulesStatus{GatewayID: d.ID, Installation: "fixture-install", Epoch: "fixture-stream", Semantics: 1}}
	require.NoError(t, api.ApplyEdgeAgentStatus(WithDeviceReportPublishTime(ctx, now), d.Token, status, now))
	return ctx
}

func edgeSite(t *testing.T) (*Api, context.Context) {
	api, ctx := configTestApi(t)
	return api, edgeFixture(t, api, ctx)
}

func deployedPlan(t *testing.T, api *Api, ctx context.Context) edgePlan {
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(desiredOf(t, api, ctx, "dev").Document), &doc))
	var plan edgePlan
	require.NoError(t, json.Unmarshal(doc[edgeRulesKey], &plan))
	return plan
}

func TestEdgeDeployAndDisable(t *testing.T) {
	api, ctx := edgeSite(t)
	require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
	p := deployedPlan(t, api, ctx)
	require.Equal(t, "fixture-install", p.Installation)
	require.Equal(t, "fixture-stream", p.Epoch)
	require.Equal(t, "prof@1", p.Units["probe"].Profile)
	require.Len(t, p.Definitions, 1)
	require.Positive(t, p.Generation)
	require.NotEmpty(t, p.Digest)
	require.NoError(t, api.CheckEdgeRenewal(ctx, "dev", p.Generation, p.Digest))
	require.NoError(t, api.DisableEdgeRules(ctx, "dev"))
	empty := deployedPlan(t, api, ctx)
	require.NotNil(t, empty.Definitions)
	require.Empty(t, empty.Definitions)
	require.Greater(t, empty.Generation, p.Generation)
	require.Error(t, api.CheckEdgeRenewal(ctx, "dev", p.Generation, p.Digest))
	require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
	require.Greater(t, deployedPlan(t, api, ctx).Generation, empty.Generation)
	require.EqualValues(t, 3, desiredOf(t, api, ctx, "dev").Revision)
}

// SQLite ignores FOR UPDATE but returns the rows in the SQL order. Observe
// the lock-bearing query itself. The integration test checks the actual waits.
func TestEdgeDeviceLockOrder(t *testing.T) {
	api, ctx := edgeSite(t)
	var locked []uint
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("edge:order", func(q *gorm.DB) {
		rows, ok := q.Statement.Dest.(*[]*Device)
		lock, _ := q.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if ok && lock.Strength == unitLockStrength {
			for _, d := range *rows {
				locked = append(locked, d.ID)
			}
		}
	}))
	require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
	require.Equal(t, []uint{deviceOf(t, api, ctx, "dev").ID, deviceOf(t, api, ctx, "probe").ID}, locked)
}

func TestEdgeRequiresFreshCapability(t *testing.T) {
	api, ctx := edgeSite(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Where("device_id = ?", deviceOf(t, api, ctx, "dev").ID).Delete(&EdgeRuleReport{}).Error)
	require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", edgeProbe), errEdgeSupport)
	require.ErrorIs(t, api.DisableEdgeRules(ctx, "dev"), errEdgeSupport)
	require.Zero(t, countRevisions(t, api, ctx))
}

func TestEdgeAuthorityAndSwitch(t *testing.T) {
	api, ctx := edgeSite(t)
	c, _ := auth.ClaimsFromContext(ctx)
	c.ScopeAnchors = []string{"group:fixture"}
	require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", edgeProbe), auth.ErrForbidden)
	c.ScopeAnchors = nil
	c.Authorities = []string{string(auth.DeviceWrite)}
	require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", edgeProbe), auth.ErrForbidden)
	c.Authorities = append(c.Authorities, string(auth.DeviceRead))
	require.ErrorIs(t, api.DeployEdgeRules(core.WithTenant(ctx, "away"), "dev", edgeProbe), auth.ErrForbidden)
	other := attributeTestTenant("away")
	seedConfiguredDevice(t, api, other, nil)
	_, err := api.CreateDevice(other, &DeviceCreateRequest{Token: "foreign", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", []contract.EdgePair{{Child: "foreign", Rule: "r1"}}), errEdgeChanged)
	called := false
	api.CompileEdgeRules = func(context.Context, []contract.EdgePair, map[string]contract.EdgeProfile) ([]json.RawMessage, error) {
		called = true
		return nil, errEdgeChanged
	}
	api.EdgeAlarmsWriter = nil
	require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", edgeProbe), errEdgeSupport)
	require.ErrorIs(t, api.DisableEdgeRules(ctx, "dev"), errEdgeSupport)
	require.False(t, called)
}

func TestEdgeReservedWriters(t *testing.T) {
	api, ctx := edgeSite(t)
	setConfigAttr(t, api, ctx, AttributeScopeShared, "mode", AttributeValueString, "fixture")
	require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
	data := "{}"
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "dev",
		Scope: "SHARED", AttrKey: edgeRulesKey, ValueType: "JSON", Value: &data})
	require.ErrorIs(t, err, errEdgeReserved)
	_, err = api.DeleteEntityAttribute(ctx, "device", "dev", "SHARED", edgeRulesKey)
	require.ErrorIs(t, err, errEdgeReserved)
	_, err = api.CopyDeviceConfiguration(ctx, "dev", "probe", nil)
	require.ErrorIs(t, err, errEdgeReserved)
	_, err = api.RestoreDeviceConfiguration(ctx, "dev", 1)
	require.ErrorIs(t, err, errEdgeReserved)
	api.EdgeAlarmsWriter = nil
	_, err = api.RestoreDeviceConfiguration(ctx, "dev", 1)
	require.ErrorIs(t, err, errEdgeReserved)
	require.EqualValues(t, 2, countRevisions(t, api, ctx))
}

func TestEdgeRenewalRechecksPins(t *testing.T) {
	for _, change := range []string{"move", "publish", "reuse", "epoch", "disabled", "ineligible"} {
		t.Run(change, func(t *testing.T) {
			api, ctx := edgeSite(t)
			require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
			p := deployedPlan(t, api, ctx)
			db := api.RDB.DB(ctx)
			child := deviceOf(t, api, ctx, "probe")
			switch change {
			case "move":
				_, err := api.ClearDeviceGateway(ctx, "probe")
				require.NoError(t, err)
			case "publish":
				_, err := api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
				require.NoError(t, err)
			case "reuse":
				require.NoError(t, db.Model(child).Update("token", "former").Error)
				gw := "dev"
				_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "probe", DeviceTypeToken: "sensor", GatewayToken: &gw})
				require.NoError(t, err)
			case "epoch":
				require.NoError(t, db.Model(&EdgeRuleReport{}).Where("device_id = ?", p.Units["dev"].ID).Update("epoch", "different").Error)
			case "disabled":
				require.NoError(t, db.Model(child).Update("disabled_at", time.Now()).Error)
			case "ineligible":
				api.CompileEdgeRules = nil
			}
			require.Error(t, api.CheckEdgeRenewal(ctx, "dev", p.Generation, p.Digest))
			require.EqualValues(t, 1, countRevisions(t, api, ctx))
		})
	}
}

func TestEdgeCompilerErrorRefusesBoth(t *testing.T) {
	api, ctx := edgeSite(t)
	require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
	p := deployedPlan(t, api, ctx)
	compile := api.CompileEdgeRules
	api.CompileEdgeRules = func(ctx context.Context, pairs []contract.EdgePair, profiles map[string]contract.EdgeProfile) ([]json.RawMessage, error) {
		defs, _ := compile(ctx, pairs, profiles)
		return defs, context.DeadlineExceeded
	}
	require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", edgeProbe), context.DeadlineExceeded)
	require.ErrorIs(t, api.CheckEdgeRenewal(ctx, "dev", p.Generation, p.Digest), context.DeadlineExceeded)
	require.EqualValues(t, 1, desiredOf(t, api, ctx, "dev").Revision)
}

func TestEdgeProfileChangesAfterCompilation(t *testing.T) {
	for _, change := range []string{"publish", "same pin"} {
		t.Run(change, func(t *testing.T) {
			api, ctx := edgeSite(t)
			require.NoError(t, api.DeployEdgeRules(ctx, "dev", edgeProbe))
			p := deployedPlan(t, api, ctx)
			compile := api.CompileEdgeRules
			api.CompileEdgeRules = func(ctx context.Context, pairs []contract.EdgePair, profiles map[string]contract.EdgeProfile) ([]json.RawMessage, error) {
				defs, err := compile(ctx, pairs, profiles)
				// Simulate a writer committing after the reply, before the lock.
				if change == "publish" {
					_, err := api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
					require.NoError(t, err)
				} else {
					db := api.RDB.DB(ctx)
					var v DeviceProfileVersion
					require.NoError(t, db.Where("version = ?", 1).First(&v).Error)
					snap, err := parseProfileSnapshot(v.Snapshot)
					require.NoError(t, err)
					snap.Rules[0].Enabled = !snap.Rules[0].Enabled
					raw, err := json.Marshal(snap)
					require.NoError(t, err)
					require.NoError(t, db.Model(&v).Update("snapshot", raw).Error)
				}
				return defs, err
			}
			require.ErrorIs(t, api.DeployEdgeRules(ctx, "dev", edgeProbe), errEdgeChanged)
			require.ErrorIs(t, api.CheckEdgeRenewal(ctx, "dev", p.Generation, p.Digest), errEdgeChanged)
			require.EqualValues(t, 1, desiredOf(t, api, ctx, "dev").Revision)
		})
	}
}
