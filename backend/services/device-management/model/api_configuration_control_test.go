// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestConfigurationMintControlAdmission(t *testing.T) {
	for _, path := range []string{"sync", "repair"} {
		t.Run(path, func(t *testing.T) {
			api, ctx := configTestApi(t)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{},
				&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &PendingAttributeRepair{}, &holdIntent{}))
			exerciseConfigurationMintControl(t, api, ctx, path, "acme", func() {
				activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
				installHoldFake(api)
			})
		})
	}
}

func exerciseConfigurationMintControl(t *testing.T, api *Api, ctx context.Context, path, tenant string, activate func()) {
	t.Helper()
	keys := []ConfigurationKey{{Key: "base", ValueType: "STRING"}}
	dev := seedConfiguredDevice(t, api, ctx, keys)
	setConfigAttr(t, api, ctx, AttributeScopeShared, "base", AttributeValueString, "base")
	setConfigAttr(t, api, ctx, AttributeScopeShared, "manual", AttributeValueString, "manual")
	for _, key := range []string{"early", "held", "outage", "shadow"} {
		setConfigAttr(t, api, originService(ctx), AttributeScopeShared, key, AttributeValueString, key)
	}
	db := api.RDB.DB(ctx)
	pub := &recordingDesired{}
	api.DeviceDesiredPublisher = pub
	now := time.Now().UTC().Truncate(time.Second)
	oldClock := syncClock
	syncClock = func() time.Time { return now }
	t.Cleanup(func() { syncClock = oldClock })

	advanceProfile := func(key string) {
		t.Helper()
		keys = append(keys, ConfigurationKey{Key: key, ValueType: "STRING"})
		_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", keys)
		require.NoError(t, err)
		_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
		if path == "repair" {
			require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SHARED", AttrKey: key}).Error)
		}
	}
	run := func() error {
		if path == "repair" {
			return api.DrainAttributeRepairs(ctx)
		}
		now = now.Add(SyncCooldown)
		_, err := api.SyncDeviceConfiguration(ctx, dev.Token, 0)
		return err
	}
	check := func(revision int64, document string, stale bool) {
		t.Helper()
		state := readConfig(t, api, ctx)
		require.Equal(t, stale, state.Stale)
		require.Equal(t, revision, state.Desired.Revision)
		require.Equal(t, revision, countRevisions(t, api, ctx))
		require.Equal(t, document, state.Desired.Document)
		require.Equal(t, ConfigurationDigest([]byte(document)), state.Desired.Digest)
	}
	queueKeys := func() []string {
		t.Helper()
		var queued []string
		require.NoError(t, db.Model(&PendingAttributeRepair{}).Order("id").Pluck("attr_key", &queued).Error)
		return queued
	}
	holdDevice := func() *ControlClaim {
		t.Helper()
		request := deviceHold(dev.Token)
		request.ExpiresAt = time.Now().Add(time.Hour)
		hold, err := api.PlaceControlHold(ctx, request)
		require.NoError(t, err)
		return hold
	}
	activate()
	forceClaimsWriter(t, tenant)
	advanceProfile("early")
	require.NoError(t, run())
	check(2, `{"base":"base","early":"early"}`, false)
	hold := holdDevice()
	advanceProfile("manual")
	require.NoError(t, run())
	const last = `{"base":"base","early":"early","manual":"manual"}`
	check(3, last, false)

	advanceProfile("held")
	if path == "repair" {
		require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SERVER", AttrKey: "unrelated"}).Error)
	}
	publishedBefore := len(pub.snapshot())
	require.NoError(t, run())
	check(3, last, true)
	if path == "sync" {
		require.Equal(t, now, reportedState(t, api, ctx).LastSyncAt.Time.UTC())
		require.Len(t, pub.snapshot(), publishedBefore+1)
		require.Equal(t, last, pub.snapshot()[publishedBefore].document)
	} else {
		require.Equal(t, []string{"held"}, queueKeys())
		require.Len(t, pub.snapshot(), publishedBefore)
	}
	_, err := api.ReleaseControlHold(ctx, hold.Token)
	require.NoError(t, err)
	require.NoError(t, run())
	require.Empty(t, queueKeys())
	const released = `{"base":"base","early":"early","held":"held","manual":"manual"}`
	check(4, released, false)

	const fault = "test:configuration_claim_store_unavailable"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(fault, func(query *gorm.DB) {
		if query.Statement.Schema != nil && query.Statement.Schema.Table == (ControlClaimHead{}).TableName() {
			// A SQL failure also aborts the current PostgreSQL savepoint.
			res := query.Session(&gorm.Session{NewDB: true}).Exec("SELECT missing_claim_store_column")
			_ = query.AddError(res.Error)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(fault) })
	if path == "repair" {
		require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SHARED", AttrKey: "held"}).Error)
	}
	if path == "repair" {
		// A repair may also join the device to a held group, so it waits for the evidence.
		require.ErrorIs(t, run(), errControlDeferred)
		require.Equal(t, []string{"held"}, queueKeys())
	} else {
		require.NoError(t, run(), "existing revision can be replayed with evidence unavailable")
	}
	advanceProfile("outage")
	require.ErrorIs(t, run(), errControlDeferred)
	check(4, released, true)
	if path == "repair" {
		require.Equal(t, []string{"held", "outage"}, queueKeys())
	}
	require.NoError(t, db.Callback().Query().Remove(fault))
	require.NoError(t, run())
	check(5, `{"base":"base","early":"early","held":"held","manual":"manual","outage":"outage"}`, false)

	holdDevice()
	attributeClaimsEnabled = false
	advanceProfile("shadow")
	require.NoError(t, run())
	check(6, `{"base":"base","early":"early","held":"held","manual":"manual","outage":"outage","shadow":"shadow"}`, false)
	require.Empty(t, queueKeys())
}

// A hold refuses only the new configuration. The membership a repair recomputes must
// survive that refusal, or a later hold on the group would not cover the device.
func TestRefusedRepairKeepsMembership(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{},
		&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &PendingAttributeRepair{}, &holdIntent{}))
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "climate", ValueType: "STRING"}})
	value := "humid"
	_, err := api.SetEntityAttribute(originService(ctx), &EntityAttributeSetRequest{EntityType: "device", Entity: "dev",
		Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: &value})
	require.NoError(t, err)
	g, v := publishAridGroup(t, api, ctx, "arid")
	require.NoError(t, api.RegisterGroupVersionForScoping(ctx, "arid", v))
	require.False(t, isMemberOf(t, api, ctx, "device", dev.ID, g.ID, v))
	revisions := countRevisions(t, api, ctx)
	require.NoError(t, db.Model(&EntityAttribute{}).Where("entity_id = ?", dev.ID).Update("value", "arid").Error)
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	installHoldFake(api)
	forceClaimsWriter(t, "acme")
	request := deviceHold("dev")
	request.ExpiresAt = time.Now().Add(time.Hour)
	hold, err := api.PlaceControlHold(ctx, request)
	require.NoError(t, err)
	require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SHARED", AttrKey: "climate"}).Error)
	queued := func() (n int64) {
		require.NoError(t, db.Model(&PendingAttributeRepair{}).Count(&n).Error)
		return n
	}
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	require.True(t, isMemberOf(t, api, ctx, "device", dev.ID, g.ID, v))
	require.Equal(t, revisions, countRevisions(t, api, ctx))
	require.EqualValues(t, 1, queued())
	_, err = api.ReleaseControlHold(ctx, hold.Token)
	require.NoError(t, err)
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	require.Equal(t, revisions+1, countRevisions(t, api, ctx))
	require.Zero(t, queued())
}

// While a hold waits for commands already being sent, no path may mint a revision: the
// pending hold may cover the device, and its decision is not known yet.
func TestConfigurationMintWaitsForPendingHold(t *testing.T) {
	for _, path := range []string{"sync", "repair"} {
		t.Run(path, func(t *testing.T) {
			api, ctx := configTestApi(t)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{},
				&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &PendingAttributeRepair{}, &holdIntent{}))
			dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "base", ValueType: "STRING"}})
			setConfigAttr(t, api, ctx, AttributeScopeShared, "base", AttributeValueString, "base")
			setConfigAttr(t, api, originService(ctx), AttributeScopeShared, "extra", AttributeValueString, "extra")
			_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", []ConfigurationKey{{Key: "base", ValueType: "STRING"}, {Key: "extra", ValueType: "STRING"}})
			require.NoError(t, err)
			_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
			require.NoError(t, err)
			require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SHARED", AttrKey: "extra"}).Error)
			before := countRevisions(t, api, ctx)
			activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
			forceClaimsWriter(t, "acme")
			installHoldFake(api).onSeal = blockSeal
			_, err = api.PlaceControlHold(ctx, deviceHold(dev.Token))
			require.ErrorIs(t, err, errControlDeferred)
			now := time.Now().UTC()
			oldClock := syncClock
			syncClock = func() time.Time { return now }
			t.Cleanup(func() { syncClock = oldClock })
			mint := func() {
				now = now.Add(SyncCooldown)
				if path == "sync" {
					_, _ = api.SyncDeviceConfiguration(ctx, dev.Token, 0)
				} else {
					_ = api.DrainAttributeRepairs(ctx)
				}
			}
			mint()
			require.Equal(t, before, countRevisions(t, api, ctx))
			require.NoError(t, api.recoverHold(controlFactContext(ctx), "", true))
			mint()
			require.Equal(t, before+1, countRevisions(t, api, ctx))
		})
	}
}
