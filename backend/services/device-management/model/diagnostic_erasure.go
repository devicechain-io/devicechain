// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Resolve the owner even for a system delete, before taking any device
// locks. Dormant tenants have no quota row and need no new one on delete.
func lockDiagnosticDelete(tx *gorm.DB, id uint) (bool, error) {
	tenant, err := entityTenantOnTx(tx, &Device{}, id)
	if err != nil {
		return false, err
	}
	var rows []DiagnosticQuota
	result := tx.Where("tenant_id = ?", tenant).Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows)
	return len(rows) == 1, result.Error
}

func eraseDeviceDiagnostics(tx *gorm.DB, tenant string, id uint, locked bool) error {
	ctx := core.WithTenant(core.WithoutSystemContext(tx.Statement.Context), tenant)
	tx = tx.WithContext(ctx)
	var requests []DiagnosticRequest
	if err := tx.Where("device_id = ?", id).Find(&requests).Error; err != nil {
		return err
	}
	if len(requests) == 0 {
		return nil
	}
	if !locked {
		// The first reservation committed between the absent quota read
		// and the device lock. Restart in quota -> device order.
		return errDevicesBusy
	}
	var attempts []DiagnosticAttempt
	if err := tx.Where("device_id = ?", id).Find(&attempts).Error; err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, tx.NowFunc)
	if err != nil {
		return err
	}
	for _, a := range attempts {
		if err := queueDiagnosticDeletion(tx, a, now); err != nil {
			return err
		}
	}
	for i := range requests {
		if err := tx.Delete(&requests[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

// reconcileDiagnosticDevice repairs one historical device per tenant turn.
// A legacy delete takes the device lock too, so a committed absence is final.
func reconcileDiagnosticDevice(db *gorm.DB) error {
	tenant, ok := core.TenantFromContext(db.Statement.Context)
	if !ok || core.IsSystemContext(db.Statement.Context) {
		return core.ErrNoTenant
	}
	return unitTransaction(db, func(tx *gorm.DB) error {
		var quota DiagnosticQuota
		res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&quota)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		var ids []uint
		if err := tx.Model(&DiagnosticRequest{}).Where("device_id NOT IN (?)", tx.Model(&Device{}).Select("id")).
			Limit(1).Pluck("device_id", &ids).Error; err != nil || len(ids) == 0 {
			return err
		}
		return eraseDeviceDiagnostics(tx, tenant, ids[0], true)
	}, readCommittedTx(db)...)
}
