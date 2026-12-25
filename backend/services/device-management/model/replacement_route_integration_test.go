// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/devicealias"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestReplacementRoutesPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	api, ctx := f.api, f.ctx
	db := api.RDB.DB(ctx)
	d := seedReplacementDevice(t, api, ctx, "sensor")
	gw := seedReplacementDevice(t, api, ctx, "relay")
	old := seedCredential(t, api, ctx, d.Token, "outgoing", "outgoing-credential-"+f.tenant, true, nil)
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	swap := func() (*DeviceReplaceResult, error) {
		return api.ReplaceDevice(ctx, req, "tech", time.Now())
	}
	refused := func(t *testing.T, reason string) {
		t.Helper()
		result, err := swap()
		require.ErrorIs(t, err, unitswap.ErrBlocked)
		require.ErrorContains(t, err, reason)
		require.Nil(t, result)
		require.Zero(t, f.count(&UnitReplacement{}))
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return AdmitUnit(tx, d.ID, 0) }))
	}

	_, err := api.AssignDeviceGateway(ctx, d.Token, gw.Token)
	require.NoError(t, err)
	refused(t, "gateway child")
	_, err = api.ClearDeviceGateway(ctx, d.Token)
	require.NoError(t, err)
	channel := func(value any) {
		require.NoError(t, db.Model(&DeviceType{}).Where("id = ?", d.DeviceTypeId).Update("command_channel", value).Error)
	}
	channel(CommandChannelHTTPPull)
	refused(t, RouteHTTPPull)
	channel("FUTURE")
	refused(t, "unknown command channel")
	channel(CommandChannelPublish)

	profile := DeviceProfile{ActiveVersion: sql.NullInt32{Valid: true, Int32: 1}}
	profile.Token = "protocol"
	require.NoError(t, db.Create(&profile).Error)
	require.NoError(t, db.Model(&DeviceType{}).Where("id = ?", d.DeviceTypeId).Update("profile_id", profile.ID).Error)
	for i, route := range []string{RouteSparkplug, RouteLwM2M} {
		version := int32(i + 1)
		cmd := strings.ToLower(route) + ".write"
		snapshot, err := json.Marshal(ProfileSnapshot{Commands: []*CommandDefinition{{CommandKey: cmd}}})
		require.NoError(t, err)
		require.NoError(t, db.Create(&DeviceProfileVersion{DeviceProfileId: profile.ID, Version: version, Snapshot: snapshot}).Error)
		require.NoError(t, db.Model(&profile).Update("active_version", version).Error)
		refused(t, route)
	}
	require.NoError(t, db.Model(&DeviceType{}).Where("id = ?", d.DeviceTypeId).Update("profile_id", nil).Error)

	alias := DeviceAlias{DeviceId: d.ID, Scheme: devicealias.SchemeDevEUI, Value: "70B3D57ED0000001"}
	require.NoError(t, db.Create(&alias).Error)
	refused(t, RouteLoRaWAN)
	require.NoError(t, db.Delete(&alias).Error)
	alias = DeviceAlias{DeviceId: d.ID, Scheme: "custom.sensor", Value: "meter"}
	require.NoError(t, db.Create(&alias).Error)
	identity, generic := "ALIAS:custom.sensor", `{"idFrom":"pointer:/device/id"}`
	api.EnrollmentKeys = testEnrollmentKeys
	sender, err := api.CreateIntegration(ctx, &IntegrationCreateRequest{
		Token: "hook", Enabled: true, Type: string(IntegrationGenericJSON), Identity: &identity,
		Generic: &generic, DeviceTypeTokens: []string{gw.Token + "-type"},
	})
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return checkUnitIntegrations(tx, d, clause.Locking{Strength: "SHARE"}, &unitRoutes{strict: true})
	}))
	require.NoError(t, db.Create(&IntegrationDeviceType{IntegrationId: sender.ID, DeviceTypeId: d.DeviceTypeId}).Error)
	refused(t, "HTTP webhook")
	require.NoError(t, db.Delete(&alias).Error)

	for _, tc := range []struct {
		reason string
		remove func(*ReplacementProof)
	}{
		{RouteMQTT5, func(p *ReplacementProof) { p.MQTT5ListenerAbsent = false }},
		{RouteLwM2M, func(p *ReplacementProof) { p.LwM2MExcluded = false }},
		{RouteSparkplug, func(p *ReplacementProof) { p.SparkplugExcluded = false }},
		{"external MQTT", func(p *ReplacementProof) { p.ExternalMQTTExcluded = false }},
		{"HTTP ingest", func(p *ReplacementProof) { p.HTTPIngestExcluded = false }},
		{"delegated writer", func(p *ReplacementProof) { p.DelegatedWritersExcluded = false }},
		{"unclassified", func(p *ReplacementProof) { p.DirectMQTT = false }},
		{"unqualified writer history", func(p *ReplacementProof) { p.UntaggedEffectsSettled = false }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			proof := directMQTT
			tc.remove(&proof)
			api.Replacement = testBoundary{proof: &proof}
			refused(t, tc.reason)
		})
	}

	api.Replacement = testBoundary{}
	tip := DeviceConfigurationRevision{DeviceId: gw.ID, Revision: 1, Digest: "old", Document: "{}"}
	require.NoError(t, db.Create(&tip).Error)
	_, err = api.ReplaceDevice(ctx, &DeviceReplaceRequest{DeviceToken: gw.Token}, "tech", time.Now())
	require.ErrorContains(t, err, RouteDesiredConfiguration)
	require.Zero(t, f.count(&UnitReplacement{}))
	other := core.WithTenant(ctx, f.tenant+"-other")
	peer := seedReplacementDevice(t, api, other, d.Token)
	require.NoError(t, api.RDB.DB(other).Model(&DeviceType{}).Where("id = ?", peer.DeviceTypeId).Update("command_channel", CommandChannelHTTPPull).Error)
	// Historical reports have only logical identity. A completed report is
	// still readable at its own revision and never acquires a physical stamp.
	report := DeviceConfigurationReport{TenantId: f.tenant, DeviceId: d.ID, Revision: 9, Digest: "old", Status: "APPLIED", Source: "MQTT"}
	require.NoError(t, db.Create(&report).Error)
	result, err := swap()
	require.NoError(t, err)
	require.Equal(t, []string{old.Token}, result.Replacement.RetiredCredentialTokenList())
	require.NoError(t, db.Where("device_id = ?", d.ID).First(&old).Error)
	require.False(t, old.Enabled)
	var saved DeviceConfigurationReport
	require.NoError(t, db.Take(&saved, report.ID).Error)
	require.Equal(t, report.DeviceId, saved.DeviceId)
	require.Equal(t, report.Revision, saved.Revision)
	require.Equal(t, report.Digest, saved.Digest)
}

func TestReplacementRouteChangesPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	api, ctx := f.api, f.ctx
	db := api.RDB.DB(ctx)
	d := seedReplacementDevice(t, api, ctx, "meter")
	gw := seedReplacementDevice(t, api, ctx, "edge")
	old := seedCredential(t, api, ctx, d.Token, "original", "outgoing-credential-"+f.tenant, true, nil)
	req := &DeviceReplaceRequest{DeviceToken: d.Token}
	var binding unitswap.Binding
	api.Replacement = testBoundary{clear: func(b unitswap.Binding) error {
		binding = b
		_, err := api.AssignDeviceGateway(ctx, d.Token, gw.Token)
		return err
	}}
	result, err := api.ReplaceDevice(ctx, req, "tech", time.Now())
	require.ErrorContains(t, err, "gateway child")
	require.Nil(t, result)
	var op UnitReplacement
	require.NoError(t, operationRow(db, binding).Take(&op).Error)
	require.Nil(t, op.Generation)
	require.Zero(t, f.count(&DeviceReplacement{}))
	require.NoError(t, db.Take(&old, old.ID).Error)
	require.True(t, old.Enabled)
	require.EqualValues(t, 1, f.count(&DeviceCredential{}))
	api.Replacement = testBoundary{drain: unitswap.ErrUnavailable}
	resume := func() (*DeviceReplaceResult, error) {
		return api.ResumeReplacement(ctx, req, "tech", time.Now(), binding)
	}
	_, err = resume()
	require.ErrorContains(t, err, "gateway child")
	_, err = api.ClearDeviceGateway(ctx, d.Token)
	require.NoError(t, err)
	api.Replacement = testBoundary{}
	result, err = resume()
	require.NoError(t, err)
	require.Equal(t, binding.Next, result.Replacement.ID)
	require.Equal(t, []string{old.Token}, result.Replacement.RetiredCredentialTokenList())
}

func TestReplacementRouteDeviceWaitPostgres(t *testing.T) {
	f := newPgFixture(t)
	replacementFixture(t, f)
	d := seedReplacementDevice(t, f.api, f.ctx, "pin")
	g := seedReplacementDevice(t, f.api, f.ctx, "gw")
	tx, waiting := holdDeviceRow(t, f.api, f.ctx, d.ID)
	defer tx.Rollback()
	done := make(chan error, 1)
	go func() {
		_, err := f.api.prepareUnit(f.ctx, d, "tech", nil, nil)
		done <- err
	}()
	waiting()
	require.NoError(t, tx.Model(d).Update("gateway_id", g.ID).Error)
	require.NoError(t, tx.Commit().Error)
	require.ErrorContains(t, <-done, "gateway child")
	require.Zero(t, f.count(&UnitReplacement{}))
}
