// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/stretchr/testify/require"
)

func TestClaimsWriterAndCleanupOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	id := controlDeviceID(t, api, ctx, "d-arid")
	orphan := controlDeviceID(t, api, ctx, "d-humid")
	_, err := api.PlaceControlHold(ctx, pgDeviceHold("d-arid"))
	require.NoError(t, err)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	activateFixture(t, api, ctx, 17, 3, control.ModeEnforce)
	raw := db.Begin()
	defer raw.Rollback()
	tx := asRunnerTx(raw.WithContext(ctx))
	write := func(kind control.Kind) error {
		value := "changed"
		_, err := api.applyAttributePatchTx(ctx, tx, "device", id, AttributePatch{
			{Scope: "SHARED", Key: "climate", ValueType: "STRING", Value: &value, LastUpdated: time.Now()},
		}, attributeStampFor(ctx), attributeControlAttempt{kind: kind})
		return err
	}
	var refusal *ConfigurationRefusal
	require.ErrorAs(t, write(control.KindBulk), &refusal)
	require.Equal(t, control.CodeControlHold, refusal.Code)
	require.NoError(t, write(control.KindDirect))
	var acquired bool
	require.NoError(t, db.Raw("SELECT pg_try_advisory_xact_lock(?)", controlClaimsKey(tenant)).Scan(&acquired).Error)
	require.False(t, acquired, "an exclusive claim writer must wait for the effect transaction")

	// The outer transaction keeps local settings. Clear the admitted write's
	// marker before each cleanup so neither can borrow another writer's stamp.
	const clearMarker = "SELECT set_config('devicechain.control_write', '', true)"
	require.NoError(t, tx.Exec(clearMarker).Error)
	require.NoError(t, tx.Exec("DELETE FROM devices WHERE id = ? AND tenant_id = ?", orphan, tenant).Error)
	require.NoError(t, markAttributeOrphanSweep(tx))
	n, err := api.deleteAttributeOrphanBatch(tx, api.RDB.EvidencePlacementOf(ctx), "entity_attributes")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, tx.Exec(clearMarker).Error)
	require.NoError(t, refuseDeleteOfGateway(tx, id))
	require.NoError(t, api.deleteEntityAttributesOnTx(tx, api.RDB.EvidencePlacementOf(ctx), entity.TypeDevice, id))
	var left int64
	require.NoError(t, tx.Unscoped().Model(&EntityAttribute{}).Where("entity_id IN ?", []uint{id, orphan}).Count(&left).Error)
	require.Zero(t, left)
}
