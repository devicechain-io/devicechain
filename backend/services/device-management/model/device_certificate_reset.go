// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeviceCertificateReset authorizes certificate enrollment on the existing
// device. Its own table keeps the devices row type stable for warm old pods.
type DeviceCertificateReset struct {
	TenantId    string    `gorm:"primaryKey;size:128;not null"`
	DeviceId    uint      `gorm:"primaryKey;autoIncrement:false;not null"`
	RequestedAt time.Time `gorm:"not null"`
}

func (DeviceCertificateReset) AuditExempt() bool { return true }

func deviceCertificateResetOnTx(tx *gorm.DB, device *Device) *gorm.DB {
	return tx.Where("tenant_id = ? AND device_id = ?", device.TenantId, device.ID)
}

func markDeviceCertificateReset(tx *gorm.DB, device *Device, now time.Time) error {
	row := DeviceCertificateReset{TenantId: device.TenantId, DeviceId: device.ID, RequestedAt: now}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}
