// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAO4ConfigurationWritesAreInert(t *testing.T) {
	type effect struct {
		path string
		run  func() any
	}
	type fixture struct {
		api    *Api
		ctx    context.Context
		device string
		effect
	}
	direct := func(t *testing.T, unset bool) fixture {
		api, ctx, _ := observationFixture(t)
		writer := controlWriterCtx("acme", "optimizer", true)
		const device = "d-arid"
		if unset {
			return fixture{api, ctx, device, effect{ControlPathUnset, func() any {
				removed, err := api.DeleteEntityAttribute(writer, "device", device, "SHARED", "climate")
				require.NoError(t, err)
				require.True(t, removed)
				again, err := api.DeleteEntityAttribute(writer, "device", device, "SHARED", "climate")
				require.NoError(t, err)
				return []bool{removed, again}
			}}}
		}
		return fixture{api, ctx, device, effect{ControlPathSet, func() any {
			value := "31"
			_, invalid := api.SetEntityAttribute(writer, &EntityAttributeSetRequest{
				EntityType: "device", Entity: device, Scope: "bogus", AttrKey: "setpoint", ValueType: "STRING", Value: &value,
			})
			require.Error(t, invalid)
			row, err := api.SetEntityAttribute(writer, &EntityAttributeSetRequest{
				EntityType: "device", Entity: device, Scope: "SHARED", AttrKey: "setpoint", ValueType: "STRING", Value: &value,
			})
			require.NoError(t, err)
			require.Equal(t, value, row.Value.String)
			return []string{invalid.Error(), row.Value.String}
		}}}
	}
	document := func(t *testing.T, copyToOther bool) fixture {
		api, ctx := configTestApi(t)
		seedDeclaredDevice(t, api, ctx, "prof", "dev", restoreDeclaration)
		writer := controlWriterCtx("acme", "optimizer", true)
		setShared(t, api, ctx, "dev", "interval", AttributeValueLong, "30")
		setShared(t, api, ctx, "dev", "label", AttributeValueString, "north")
		target := desiredOf(t, api, ctx, "dev")
		if copyToOther {
			_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "dst", DeviceTypeToken: "prof-type"})
			require.NoError(t, err)
			return fixture{api, ctx, "dst", effect{ControlPathCopy, func() any {
				cfg, err := api.CopyDeviceConfiguration(writer, "dev", "dst", nil)
				require.NoError(t, err)
				require.Equal(t, target.Document, cfg.Desired.Document)
				return cfg.Desired.Document
			}}}
		}
		setShared(t, api, ctx, "dev", "interval", AttributeValueLong, "60")
		return fixture{api, ctx, "dev", effect{ControlPathRestore, func() any {
			cfg, err := api.RestoreDeviceConfiguration(writer, "dev", target.Revision)
			require.NoError(t, err)
			require.Equal(t, target.Document, cfg.Desired.Document)
			return cfg.Desired.Document
		}}}
	}
	fleet := func(t *testing.T, unset bool) fixture {
		e := postFixture(t, "v1", unset)
		if unset {
			setShared(t, e.api, e.ctx, e.dev.Token, "k", AttributeValueString, "old")
		}
		return fixture{e.api, e.ctx, e.dev.Token, effect{ControlPathFleet, func() any {
			require.Equal(t, FleetPosted, e.post(t).Outcome)
			line := e.reload(t)
			require.Equal(t, FleetPostingPosted, line.Posting)
			again := e.post(t)
			require.Equal(t, FleetPostLostRace, again.Outcome)
			return []any{line.Posting, line.Settlement, line.Prior, line.PostedValue, line.PostedRevision, again}
		}}}
	}

	for _, tc := range []struct {
		name  string
		setup func(*testing.T) fixture
	}{
		{"set", func(t *testing.T) fixture { return direct(t, false) }},
		{"unset", func(t *testing.T) fixture { return direct(t, true) }},
		{"restore", func(t *testing.T) fixture { return document(t, false) }},
		{"copy", func(t *testing.T) fixture { return document(t, true) }},
		{"import", func(t *testing.T) fixture {
			api, ctx := facetImportFixture(t)
			return fixture{api, ctx, "d1", effect{ControlPathImport, func() any {
				rows, err := api.ImportFacetValues(controlWriterCtx("acme", "optimizer", true), []*FacetValueImportRow{
					{MemberType: "device", Token: "d1", Key: "floors", Value: "3"},
					{MemberType: "device", Token: "d2", Key: "floors", Value: "bad"},
				}, false)
				require.NoError(t, err)
				require.Equal(t, []string{"SET", "INVALID"}, facetOutcomes(rows))
				return rows
			}}}
		}},
		{"fleet set", func(t *testing.T) fixture { return fleet(t, false) }},
		{"fleet unset", func(t *testing.T) fixture { return fleet(t, true) }},
		{"fleet reversal", func(t *testing.T) fixture {
			old := "v0"
			f := reversalFixture(t, &old, false, 1)
			return fixture{f.api, f.ctx, f.devs[0].Token, effect{ControlPathFleet, func() any {
				op, posted := f.reverseAndPost(t, f.ctx, revReq(f.orig.Token, "undo"))
				require.Equal(t, FleetPosted, posted[1].Outcome)
				got := f.k(t, f.devs[0])
				require.Equal(t, &old, got)
				line := f.line(t, op, 1)
				return []any{posted, line.Prior, line.PostedValue, line.PostedRevision, line.ReversesLineId}
			}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(t *testing.T, state string) []any {
				f := tc.setup(t)
				controlObservationTables(t, f.api, f.ctx)
				if !f.api.RDB.Database.Migrator().HasTable(&DeviceConfigurationRevision{}) {
					require.NoError(t, f.api.RDB.Database.AutoMigrate(&DeviceConfigurationRevision{}))
				}
				require.NoError(t, f.api.FlushControlObservations(f.ctx))
				require.Empty(t, controlEventsOf(t, f.api, f.ctx))
				device := controlDeviceID(t, f.api, f.ctx, f.device)
				var hold ControlClaim
				if state != "unheld" {
					hold = plantHold(t, f.api, f.ctx, ControlScopeDevice, controlDeviceScopeRef(device), "principal:holder", pointsAll)
				}
				var reads int
				claimHeads := (ControlClaimHead{}).TableName()
				require.NoError(t, f.api.RDB.Database.Callback().Query().Before("gorm:query").
					Register("ao4:claim_store", func(tx *gorm.DB) {
						if tx.Statement.Table == claimHeads {
							reads++
							if state == "store down" {
								_ = tx.AddError(errors.New("claim store read failed"))
							}
						}
					}))
				published := &recordingDesired{}
				f.api.DeviceDesiredPublisher = published
				out := f.run()
				require.Zero(t, reads, "an effect waited for claim-store evidence")
				require.Equal(t, 1, queuedObservations(f.api), "the committed effect must reach the observer once")
				events := observedOn(t, f.api, f.ctx, f.path)
				require.Positive(t, reads, "only the observer should consult the claim store")
				switch state {
				case "unheld":
					require.Empty(t, events)
				case "held":
					require.Len(t, events, 1)
					require.Contains(t, events[0], "WOULD_REFUSE/")
					require.Contains(t, events[0], "/"+hold.Token+"=1")
				case "store down":
					require.Len(t, events, 1)
					require.Contains(t, events[0], "UNAVAILABLE/")
					require.Contains(t, events[0], "/=1")
				}
				return []any{out, ao4AttributeSnapshot(t, f.api, f.ctx, device), published.snapshot()}
			}
			baseline := run(t, "unheld")
			for _, state := range []string{"held", "store down"} {
				t.Run(state, func(t *testing.T) {
					require.Equal(t, baseline, run(t, state))
				})
			}
		})
	}
}

func ao4AttributeSnapshot(t *testing.T, api *Api, ctx context.Context, device uint) []any {
	t.Helper()
	db := api.RDB.DB(ctx)
	var attributes []EntityAttribute
	require.NoError(t, db.Where("entity_type = ? AND entity_id = ? AND scope = ?", "device", device, "SHARED").
		Order("attr_key").Find(&attributes).Error)
	for i := range attributes {
		row := &attributes[i]
		row.CreatedAt, row.UpdatedAt, row.LastUpdated = time.Time{}, time.Time{}, time.Time{}
	}
	var generations []AttributeGeneration
	if db.Migrator().HasTable(&AttributeGeneration{}) {
		tenant, _ := core.TenantFromContext(ctx)
		require.NoError(t, db.Where("tenant_id = ? AND device_id = ?", tenant, device).
			Order("scope, attr_key").Find(&generations).Error)
	}
	for i := range generations {
		generations[i].UpdatedAt = time.Time{}
	}
	type desired struct {
		Revision int64
		Digest   string
		Document string
		Actor    string
	}
	var revisions []desired
	require.NoError(t, db.Model(&DeviceConfigurationRevision{}).Where("device_id = ?", device).
		Select("revision, digest, document, actor").Order("revision").Find(&revisions).Error)
	return []any{attributes, generations, revisions}
}
