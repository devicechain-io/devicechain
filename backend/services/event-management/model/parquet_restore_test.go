// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
)

func TestParquetRestoreFencesSettlement(t *testing.T) {
	db := claimDB(t)
	c, pin, root := settlementFixture(t, db)
	require.NoError(t, db.Model(&ParquetExport{}).Where("tenant_id = ?", pin.TenantId).
		Updates(map[string]any{"enabled": false, "delivery": ParquetRestoreHold}).Error)
	// Even if the old lease still looks valid, the export fence wins.
	require.ErrorIs(t, c.Settle(pin, root.RootKey, settlementDigest, root.RootLength), ErrParquetLeaseLost)
	require.NoError(t, db.Model(&pin).Update("lease_until", pin.Cycle).Error)
	due, err := (ParquetClaims{DB: db}).Due(time.Now(), 1)
	require.NoError(t, err)
	require.Empty(t, due)
	_, err = c.Claim("new")
	require.ErrorIs(t, err, ErrParquetLeaseLost)
}

func TestParquetRestoreRequiresRotation(t *testing.T) {
	api, s, d := lifecycleDB(t)
	e := changeDelivery(t, api, s, 0, ParquetActive)
	require.NoError(t, s.DB.Model(&e).Updates(map[string]any{
		"enabled": false, "delivery": ParquetRestoreHold, "revision": 2,
	}).Error)
	require.NoError(t, s.DB.Model(&d).Updates(map[string]any{"generation": 2, "probed_generation": 0}).Error)
	ctx := s.DB.Statement.Context
	closed, err := api.SetParquetExport(ctx, e.Incarnation, 2, false, ParquetOptions{Action: "ABANDON"})
	require.NoError(t, err)
	key := make([]byte, 32)
	key[0] = 1
	kp, err := secrets.NewInstanceKeyProvider(key)
	require.NoError(t, err)
	_, err = secrets.SelfTest(ctx, s.DB, kp)
	require.Error(t, err)
	require.NoError(t, s.Store.Delete(ctx, d.ref()))
	result, err := secrets.SelfTest(ctx, s.DB, kp)
	require.NoError(t, err)
	require.Equal(t, secrets.SelfTestNoStoredSecrets, result)
	s.Store = secrets.NewStore(s.DB, kp)
	var restored ParquetDestination
	require.NoError(t, s.DB.First(&restored).Error)
	_, err = s.Resolve(restored)
	require.ErrorIs(t, err, ErrDestination)
	require.Error(t, s.RecordProbe(restored))
	fresh, err := s.SaveDestination(d.Incarnation, restored.Generation, target, []byte("rotated"))
	require.NoError(t, err)
	_, err = api.SetParquetExport(ctx, e.Incarnation, closed.Revision+1, true)
	require.ErrorIs(t, err, ErrDestination)
	value, err := s.Resolve(fresh)
	require.NoError(t, err)
	require.Equal(t, "rotated", string(value))
	require.NoError(t, s.RecordProbe(fresh))
	next := changeDelivery(t, api, s, closed.Revision+1, ParquetActive)
	require.NotEqual(t, e.Token, next.Token)
}

func TestParquetAbandonRequiresHold(t *testing.T) {
	db := claimDB(t)
	c, pin, _ := settlementFixture(t, db)
	api := NewApi(&rdb.RdbManager{Database: db})
	ctx := c.DB.Statement.Context
	opt := ParquetOptions{Action: "ABANDON"}
	for _, delivery := range []string{ParquetActive, ParquetPaused, ParquetDraining} {
		require.NoError(t, c.DB.Model(&ParquetExport{}).Where("tenant_id = ?", pin.TenantId).
			Updates(map[string]any{"delivery": delivery, "enabled": delivery != ParquetDraining}).Error)
		_, err := api.SetParquetExport(ctx, pin.Incarnation, 1, false, opt)
		require.ErrorIs(t, err, ErrParquetState, delivery)
	}
	require.NoError(t, c.DB.Model(&pin).Update("state", ParquetRunHold).Error)
	closed, err := api.SetParquetExport(ctx, pin.Incarnation, 1, false, opt)
	require.NoError(t, err)
	require.Equal(t, ParquetClosed, closed.Delivery)
}

func TestParquetAbandonCaptureFence(t *testing.T) {
	db := claimDB(t)
	c, pin, _ := settlementFixture(t, db)
	other := firstClaim(t, seedClaim(t, db, "b", 1))
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "a", ExportID: "old", BatchID: 1, Count: 1}).Error)
	var pending []ParquetMarker
	for i := 0; i < rdb.KeyBatchSize; i++ {
		pending = append(pending, ParquetMarker{TenantId: "a", ExportID: "x", BatchID: int64(i + 3), Count: 1})
	}
	require.NoError(t, db.CreateInBatches(pending, 100).Error)
	history := ParquetRun{TenantId: "a", ExportID: "x", State: ParquetRunPublished, Part: 1}
	require.NoError(t, db.Create(&history).Error)
	require.NoError(t, c.Transition(pin, ParquetRunHold, nil, "CONFLICT"))
	api := NewApi(&rdb.RdbManager{Database: db})
	api.ParquetExportEnabled = true
	ctx := c.DB.Statement.Context
	abandon := ParquetOptions{Action: "ABANDON"}
	_, err := api.SetParquetExport(ctx, pin.Incarnation, 0, false, abandon)
	require.ErrorIs(t, err, ErrParquetRevision)
	// Lose the request after the fence, then again after a full page.
	held, err := api.changeParquetPage(ctx, pin.TenantId, pin.Incarnation, 1, ParquetClosed, "", abandon)
	require.NoError(t, err)
	var fence ParquetExport
	require.NoError(t, c.DB.Take(&fence).Error)
	require.False(t, fence.Enabled, "an insert between pages would capture another marker")
	require.Equal(t, ParquetRestoreHold, fence.Delivery)
	_, err = api.SetParquetExport(ctx, pin.Incarnation, 1, false)
	require.ErrorIs(t, err, ErrParquetState)
	held, err = api.changeParquetPage(ctx, pin.TenantId, pin.Incarnation, 1, ParquetClosed, "", abandon)
	require.NoError(t, err)
	var neighbor ParquetMarker
	require.NoError(t, db.Where("tenant_id = ? AND export_id = ? AND batch_id = ?", other.TenantId, other.ExportID, 1).
		Take(&neighbor).Error, "abandon removed another tenant's marker")
	require.Equal(t, ParquetRestoreHold, held.Delivery)
	var remaining int64
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("export_id = ?", pin.ExportID).Count(&remaining).Error)
	require.EqualValues(t, 2, remaining)
	closed, err := api.SetParquetExport(ctx, pin.Incarnation, 1, false, abandon)
	require.NoError(t, err)
	require.Equal(t, ParquetClosed, closed.Delivery)
	require.False(t, closed.Enabled)
	require.EqualValues(t, 2, closed.Revision)
	var markers []ParquetMarker
	require.NoError(t, db.Order("tenant_id").Find(&markers).Error)
	require.Equal(t, []ParquetMarker{
		{TenantId: "a", ExportID: "old", BatchID: 1, Count: 1},
		{TenantId: "b", ExportID: "x", BatchID: 1, Count: 1},
	}, markers)
	var links []ParquetRunMarker
	require.NoError(t, db.Find(&links).Error)
	require.Equal(t, []ParquetRunMarker{{TenantId: "b", ExportID: "x", BatchID: 1, RunID: other.RunID}}, links)
	var runs []string
	require.NoError(t, c.DB.Model(&ParquetRun{}).Pluck("run_id", &runs).Error)
	require.Equal(t, []string{history.RunID}, runs)
	for _, row := range []any{&ParquetJob{}, &ParquetPart{}, &ParquetGap{}} {
		var n int64
		require.NoError(t, c.DB.Model(row).Count(&n).Error)
		require.Zero(t, n)
	}
}
