// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type swappingDevice struct {
	*fakeDevices
	generation uint
}

func (d *swappingDevice) DeviceUnitOf(ctx context.Context, tenant, token string) (DeviceFacts, bool, error) {
	facts, found, err := d.DeviceOf(ctx, tenant, token)
	facts.Unit = &unitswap.ResolvedUnit{Tenant: tenant, DeviceID: uint(facts.Incarnation), Generation: d.generation}
	return facts, found, err
}

func TestOTAWorkAcrossPhysicalReplacement(t *testing.T) {
	e := newUpdateEnv(t)
	api, ctx := e.api, tenantCtx("acme")
	artifact := e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	req := otaRequest(t, ctx, api, "dev-2", artifact.Token)
	verify := func(g *Grant) *Capability {
		t.Helper()
		parsed, err := url.Parse(g.URL)
		require.NoError(t, err)
		c, err := api.VerifyCapability(ctx, parsed.Query().Get("cap"), artifact.Token)
		require.NoError(t, err)
		return c
	}

	legacy, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	legacyGrant, err := api.GrantDownload(ctx, req.DeviceToken, legacy.AssignmentToken)
	require.NoError(t, err)
	legacyCap := verify(legacyGrant)
	require.Nil(t, legacyCap.UnitGeneration)
	_, err = api.ResolveDownload(ctx, legacyCap)
	require.NoError(t, err)
	device := &swappingDevice{fakeDevices: e.devices}
	api.Devices, api.PhysicalUnits = device, true
	api.RDB.Microservice.FunctionalArea = unitswap.Updates
	req = otaRequest(t, ctx, api, "dev-1", artifact.Token)
	req.LineID++
	req.UnitGeneration = sql.NullInt64{Valid: true}
	old, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	replay, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.Equal(t, old, replay)
	require.Len(t, e.desired.sent, 2, "replay published another assignment")
	queued, err := api.CurrentUpdates(ctx, req.DeviceToken)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, req.UnitGeneration, queued[0].Assignment.UnitGeneration)
	grant, err := api.GrantDownload(ctx, req.DeviceToken, old.AssignmentToken)
	require.NoError(t, err)
	oldCap := verify(grant)
	require.Equal(t, new(int64), oldCap.UnitGeneration)
	_, err = api.ResolveDownload(ctx, oldCap)
	require.NoError(t, err)

	binding := unitswap.Binding{Tenant: "acme", Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 1, Next: 7, Operation: "8b13afd7-547a-43fc-a814-fc4b6e66596c"}
	owner := unitswap.Owner{Store: api.RDB, CloseWork: func(*gorm.DB, unitswap.Binding) error { return nil }}
	_, err = owner.Close(ctx, binding)
	require.NoError(t, err)
	_, err = api.AssignArtifact(ctx, req.DeviceToken, artifact.Token)
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	device.generation = 7
	_, err = owner.Release(ctx, binding, device.generation)
	require.NoError(t, err)

	t.Run("assignment", func(t *testing.T) {
		views, err := api.CurrentUpdates(ctx, req.DeviceToken)
		require.NoError(t, err)
		require.Empty(t, views)
		verdict, err := api.ApplyReport(ctx, req.DeviceToken, progress(&queued[0], 1, ota.StageReceived, "boot-a"))
		require.NoError(t, err)
		require.Equal(t, VerdictUnknownAssignment, verdict)
		_, err = api.GrantDownload(ctx, req.DeviceToken, old.AssignmentToken)
		require.ErrorAs(t, err, new(*GrantRefusal))
	})
	t.Run("receipt", func(t *testing.T) {
		receipt, err := api.ReadOTAReceipt(ctx, req)
		require.NoError(t, err)
		require.Equal(t, &old, receipt)
		reply, err := api.AssignWithOTAReceipt(ctx, req)
		require.NoError(t, err)
		require.Equal(t, old, reply)
	})
	t.Run("publication", func(t *testing.T) {
		before := len(e.desired.sent)
		require.ErrorIs(t, api.PublishSyncAnswer(ctx, req.DeviceToken, queued), unitswap.ErrBlocked)
		require.ErrorIs(t, api.PublishGrant(ctx, req.DeviceToken, old.AssignmentToken, grant), unitswap.ErrBlocked)
		require.Len(t, e.desired.sent, before)
	})
	_, err = api.ResolveDownload(ctx, oldCap)
	require.ErrorIs(t, err, ErrDownloadStale)

	req.UnitGeneration.Int64 = int64(device.generation)
	_, err = api.AssignWithOTAReceipt(ctx, req)
	require.ErrorIs(t, err, ErrOTAReceiptConflict)
	req.LineID++
	current, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	grant, err = api.GrantDownload(ctx, req.DeviceToken, current.AssignmentToken)
	require.NoError(t, err)
	require.NoError(t, api.PublishGrant(ctx, req.DeviceToken, current.AssignmentToken, grant))
	cap := verify(grant)
	_, err = api.ResolveDownload(ctx, cap)
	require.NoError(t, err)
	cap.UnitGeneration = oldCap.UnitGeneration
	_, err = api.ResolveDownload(ctx, cap)
	require.ErrorIs(t, err, ErrDownloadStale)

	parsed, err := url.Parse(grant.URL)
	require.NoError(t, err)
	body, mac, _ := strings.Cut(parsed.Query().Get("cap"), ".")
	enc := base64.RawURLEncoding
	payload, err := enc.DecodeString(body)
	require.NoError(t, err)
	tampered := enc.EncodeToString([]byte(strings.Replace(string(payload), `"u":7`, `"u":0`, 1))) + "." + mac
	_, err = api.VerifyCapability(ctx, tampered, artifact.Token)
	require.ErrorIs(t, err, ErrCapabilityInvalid)

	view, err := api.AssignmentByToken(ctx, current.AssignmentToken)
	require.NoError(t, err)
	for i, stage := range []ota.ReportStage{ota.StageReceived, ota.StageDownloading, ota.StageDownloaded,
		ota.StageVerified, ota.StageInstalling, ota.StageRebooting} {
		e.mustApply(t, "acme", req.DeviceToken, progress(view, uint64(i+1), stage, "boot-b"), ota.VerdictApplied)
	}
	e.mustApply(t, "acme", req.DeviceToken, running(view, 7, "boot-after-install"), ota.VerdictApplied)
	require.Equal(t, ota.StateUpdated, e.state(t, "acme", view))
}
