// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDesiredConfigurationExclusion(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{}, &controljournal.ActivationStage{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &ControlClaimHead{}, &rdb.PurgedTenant{}, &holdIntent{}))
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "base", ValueType: "STRING"}})
	setConfigAttr(t, api, ctx, AttributeScopeShared, "base", AttributeValueString, "value")
	rev := readConfig(t, api, ctx).Desired
	require.NotNil(t, rev)
	pub := &recordingDesired{}
	api.DeviceDesiredPublisher = pub
	forceClaimsWriter(t, "acme")
	api.publishLatestConfiguration(ctx, dev)
	require.Len(t, pub.snapshot(), 1, "inherited SHADOW")
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	api.publishMintedConfiguration(ctx, dev.ID, rev)
	require.Len(t, pub.snapshot(), 1, "new revision")
	api.publishLatestConfiguration(ctx, dev)
	require.Len(t, pub.snapshot(), 1, "re-enable")
	current, err := api.SyncDeviceConfiguration(ctx, dev.Token, 0)
	require.NoError(t, err)
	require.NotNil(t, current)
	require.Len(t, pub.snapshot(), 1, "sync")
	activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
	api.publishLatestConfiguration(ctx, dev)
	require.Len(t, pub.snapshot(), 2, "return to SHADOW")
}

func TestConfigurationMintControlAdmission(t *testing.T) {
	for _, path := range []string{"sync", "repair"} {
		t.Run(path, func(t *testing.T) {
			api, ctx := configTestApi(t)
			db := api.RDB.DB(ctx)
			require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
				&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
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
	advanceRepairs := repairTime(t)
	run := func() error {
		if path == "repair" {
			advanceRepairs(refusedRepairDelay)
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
	// Neither sync nor repair is the person who wrote the stored value,
	// even when that person owns the hold.
	check(2, `{"base":"base","early":"early"}`, true)
	if path == "repair" {
		require.Equal(t, []string{"manual"}, queueKeys())
	}
	_, err := api.ReleaseControlHold(ctx, hold.Token)
	require.NoError(t, err)
	require.NoError(t, run())
	require.Empty(t, queueKeys())
	const last = `{"base":"base","early":"early","manual":"manual"}`
	check(3, last, false)

	hold = holdDevice()
	advanceProfile("held")
	if path == "repair" {
		require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: dev.ID, Scope: "SERVER", AttrKey: "unrelated"}).Error)
	}
	publishedBefore := len(pub.snapshot())
	require.NoError(t, run())
	check(3, last, true)
	if path == "sync" {
		require.Equal(t, now, reportedState(t, api, ctx).LastSyncAt.Time.UTC())
		require.Empty(t, pub.snapshot(), "an existing revision also needs a send fence")
	} else {
		require.Equal(t, []string{"held"}, queueKeys())
		require.Len(t, pub.snapshot(), publishedBefore)
	}
	_, err = api.ReleaseControlHold(ctx, hold.Token)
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
	// Fail the first read under the savepoint too. Without it PostgreSQL aborts the whole
	// transaction here, and the replay below cannot finish.
	const activationFault = "test:configuration_policy_store_unavailable"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(activationFault, func(query *gorm.DB) {
		if query.Statement.Schema != nil && query.Statement.Schema.Table == "control_admission_policies" {
			_ = query.AddError(query.Session(&gorm.Session{NewDB: true}).Exec("SELECT missing_policy_store_column").Error)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(activationFault) })
	if path == "repair" {
		// A repair may also join the device to a held group, so it waits for the evidence.
		require.ErrorIs(t, run(), errControlDeferred)
		require.Equal(t, []string{"held"}, queueKeys())
	} else {
		require.NoError(t, run(), "sync records the visit without sending with evidence unavailable")
	}
	require.NoError(t, db.Callback().Query().Remove(activationFault))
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
	if db.Dialector.Name() == "postgres" {
		// An older pod in an enforced tenant: no claims check, so no marker.
		require.Equal(t, "DCC01", rdb.SQLState(run()))
		check(5, `{"base":"base","early":"early","held":"held","manual":"manual","outage":"outage"}`, true)
	}
	activateFixture(t, api, ctx, 18, 4, control.ModeShadow)
	require.NoError(t, run())
	check(6, `{"base":"base","early":"early","held":"held","manual":"manual","outage":"outage","shadow":"shadow"}`, false)
	require.Empty(t, queueKeys())
}

// A hold refuses only the new configuration. The membership a repair recomputes must
// survive that refusal, or a later hold on the group would not cover the device.
//
// With the hold on the group, nothing covers the device until the repair itself joins it, so
// the refusal also proves that coverage is read after the recompute.
func TestRefusedRepairKeepsMembership(t *testing.T) {
	t.Run("device hold", func(t *testing.T) {
		exerciseRefusedRepair(t, func(int32) *ControlHoldPlaceRequest { return deviceHold("dev") })
	})
	t.Run("group hold", func(t *testing.T) {
		exerciseRefusedRepair(t, func(version int32) *ControlHoldPlaceRequest {
			request := groupHold("arid", version)
			request.Points = []control.Point{{Kind: control.PointAll}}
			return request
		})
	})
}

func exerciseRefusedRepair(t *testing.T, hold func(int32) *ControlHoldPlaceRequest) {
	t.Helper()
	advance := repairTime(t)
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
		&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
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
	request := hold(v)
	request.ExpiresAt = time.Now().Add(time.Hour)
	placed, err := api.PlaceControlHold(ctx, request)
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
	_, err = api.ReleaseControlHold(ctx, placed.Token)
	require.NoError(t, err)
	// The repair waits out one delay after its refusal, and no longer.
	advance(refusedRepairDelay - time.Millisecond)
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	require.EqualValues(t, 1, queued())
	advance(time.Millisecond)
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
			require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
				&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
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

// A restore or a copy can mint a revision without changing an attribute: the device already
// holds the values and only its revision is behind. Nothing has asked the claims check then.
func TestRestoreAndCopyAdmission(t *testing.T) {
	for _, tc := range restoreCopyCases {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx := configTestApi(t)
			require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
				&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}, &controljournal.ActivationStage{},
				&ControlClaimHead{}, &ControlClaimEvent{}, &rdb.PurgedTenant{}, &holdIntent{}))
			exerciseRestoreCopy(t, api, ctx, "acme", tc)
		})
	}
}

type restoreCopyCase struct {
	name string
	// fresh applies the document to a device with no revision. empty applies {} under a
	// profile that declares no key.
	copied, fresh, empty bool
}

var restoreCopyCases = []restoreCopyCase{
	{name: "restore, stale revision"},
	{name: "copy, stale revision", copied: true},
	{name: "copy, no revision", copied: true, fresh: true},
	{name: "restore, no declared key", empty: true},
	{name: "copy, no declared key", copied: true, empty: true},
	{name: "copy, no declared key and no revision", copied: true, fresh: true, empty: true},
}

func exerciseRestoreCopy(t *testing.T, api *Api, ctx context.Context, tenant string, tc restoreCopyCase) {
	t.Helper()
	clock, oldClock := time.Now().UTC(), syncClock
	syncClock = func() time.Time { return clock }
	t.Cleanup(func() { syncClock = oldClock })
	declare := func(key string) {
		t.Helper()
		keys := []ConfigurationKey{}
		if key != "" {
			keys = append(keys, ConfigurationKey{Key: key, ValueType: "STRING"})
		}
		_, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", keys)
		require.NoError(t, err)
		_, err = api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
	}
	sync := func(token string) *DeviceConfigurationRevision {
		t.Helper()
		clock = clock.Add(SyncCooldown)
		rev, err := api.SyncDeviceConfiguration(ctx, token, 0)
		require.NoError(t, err)
		return rev
	}
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "other", ValueType: "STRING"}})
	for _, token := range []string{"src", "new"} {
		_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
	}
	same := "same"
	for _, token := range []string{"dev", "src", "new"} {
		_, err := api.SetEntityAttribute(originService(ctx), &EntityAttributeSetRequest{EntityType: "device", Entity: token,
			Scope: "SHARED", AttrKey: "base", ValueType: "STRING", Value: &same})
		require.NoError(t, err)
	}
	target, document, behind := "base", `{"base":"same"}`, ""
	if tc.empty {
		target, document, behind = "", "{}", "base"
	}
	// dev: first the other document, then the target, then behind again.
	declare(behind)
	sync("dev")
	declare(target)
	// A sync never mints an empty first revision, so src needs a non-empty one before it.
	if tc.empty {
		declare("base")
		sync("src")
		sync("dev")
		declare("")
	}
	source, wanted := sync("src"), sync("dev")
	require.Equal(t, document, source.Document)
	require.Equal(t, document, wanted.Document)
	declare(behind)
	sync("dev")
	declare(target)

	token := "dev"
	if tc.fresh {
		token = "new"
	}
	latest := func() *DeviceConfigurationRevision {
		t.Helper()
		id, err := api.deviceIdByToken(ctx, token)
		require.NoError(t, err)
		rev, err := latestConfigurationRevision(api.RDB.DB(ctx), id)
		require.NoError(t, err)
		return rev
	}
	apply := func() error {
		var err error
		if tc.copied {
			_, err = api.CopyDeviceConfiguration(ctx, "src", token, nil)
		} else {
			_, err = api.RestoreDeviceConfiguration(ctx, token, wanted.Revision)
		}
		return err
	}
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	installHoldFake(api)
	forceClaimsWriter(t, tenant)
	request := deviceHold(token)
	request.ExpiresAt = time.Now().Add(time.Hour)
	hold, err := api.PlaceControlHold(ctx, request)
	require.NoError(t, err)
	before := latest()
	if tc.fresh {
		require.Nil(t, before)
	}
	if tc.fresh && tc.empty {
		// An empty first document changes nothing for the device, as at a sync.
		require.NoError(t, apply())
		require.Nil(t, latest())
		return
	}
	var refusal *ConfigurationRefusal
	require.ErrorAs(t, apply(), &refusal)
	require.Equal(t, string(control.CodeControlHold), refusal.Code)
	require.Equal(t, before, latest())
	_, err = api.ReleaseControlHold(ctx, hold.Token)
	require.NoError(t, err)
	require.NoError(t, apply())
	minted := latest()
	require.Equal(t, document, minted.Document)
	if before != nil {
		require.Equal(t, before.Revision+1, minted.Revision)
	}
	require.NoError(t, apply(), "the device already holds the document")
	require.Equal(t, minted, latest())
}

// repairTime pins the clock that paces refused repairs and returns a function that moves it.
func repairTime(t *testing.T) func(time.Duration) {
	t.Helper()
	old, now := repairClock, time.Now()
	repairClock = func() time.Time { return now }
	t.Cleanup(func() { repairClock = old })
	return func(d time.Duration) { now = now.Add(d) }
}

// A refused repair takes its locks once per delay, not once per drain, and it does not
// hold up the repairs queued behind it. The delay is short enough to bound a release.
func TestRefusedRepairWaitsItsTurn(t *testing.T) {
	require.LessOrEqual(t, refusedRepairDelay, 10*time.Second)
	advance := repairTime(t)
	var r refusedRepairs
	require.False(t, r.waiting(1))
	r.refuse(1)
	require.True(t, r.waiting(1))
	require.False(t, r.waiting(2))
	advance(refusedRepairDelay)
	require.False(t, r.waiting(1))
	r.expire()
	require.Empty(t, r.until)

	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&PendingAttributeRepair{}))
	attributeClaimsEnabled = true
	t.Cleanup(func() { attributeClaimsEnabled = control.Enforced })
	for _, id := range []uint{901, 902} {
		require.NoError(t, db.Create(&PendingAttributeRepair{EntityType: "device", EntityId: id, Scope: "SERVER", AttrKey: "k"}).Error)
	}
	var rows []PendingAttributeRepair
	require.NoError(t, db.Order("id").Find(&rows).Error)
	api.refusedRepairs.refuse(rows[0].ID)
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	var left []uint
	require.NoError(t, db.Model(&PendingAttributeRepair{}).Pluck("entity_id", &left).Error)
	require.Equal(t, []uint{901}, left)
	advance(refusedRepairDelay)
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	require.NoError(t, db.Model(&PendingAttributeRepair{}).Pluck("entity_id", &left).Error)
	require.Empty(t, left)
}

// With enforcement off a drain takes one batch per tenant, as it always has.
func TestDormantRepairDrainTakesOneBatch(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&PendingAttributeRepair{}))
	rows := make([]PendingAttributeRepair, rdb.MaxLookupKeys+1)
	for i := range rows {
		rows[i] = PendingAttributeRepair{EntityType: "device", EntityId: uint(10_000 + i), Scope: "SERVER", AttrKey: "k"}
	}
	require.NoError(t, db.CreateInBatches(rows, 100).Error)
	require.False(t, attributeClaimsEnabled)
	require.NoError(t, api.DrainAttributeRepairs(ctx))
	var left int64
	require.NoError(t, db.Model(&PendingAttributeRepair{}).Count(&left).Error)
	require.EqualValues(t, 1, left)
}
