// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// Source commit: de93b613fc905f6acda33d75a3f1ad93e0df227f (v1.15.0).
// SNAPSHOT v1.15.0:backend/services/notification-management/model/model_policies.go NotificationPolicy,
// without its Rules association. The embedded gorm.Model (gorm v1.31.2) and TenantScoped,
// TokenReference, NamedEntity and MetadataEntity from v1.15.0:backend/core/rdb/model.go are
// expanded by hand. Never replace this with a live service model or a live embedded base.
type notificationPolicyPrev struct {
	ID                       uint `gorm:"primarykey"`
	CreatedAt                time.Time
	UpdatedAt                time.Time
	DeletedAt                gorm.DeletedAt `gorm:"index"`
	TenantId                 string         `gorm:"index;not null;size:128"`
	Token                    string         `gorm:"index;not null;size:128"`
	Name                     sql.NullString `gorm:"size:128"`
	Description              sql.NullString `gorm:"size:1024"`
	Metadata                 *datatypes.JSON
	DeviceTypeToken          sql.NullString
	ThrottleSeconds          sql.NullInt64
	Enabled                  bool
	EscalateAfterSeconds     sql.NullInt64
	MaxEscalations           sql.NullInt64
	QuietHoursTimezone       sql.NullString
	QuietHoursSlots          *datatypes.JSON
	QuietHoursBypassSeverity sql.NullString
	NotifyOnClear            bool
	NotifyOnClearSince       sql.NullTime
}

func (notificationPolicyPrev) TableName() string {
	return "notification-management.notification_policies"
}

// A frozen legacy notification-management writer keeps creating, saving, reading and
// deleting policies while v1.16 writes the replacement column.
func TestPrevReleaseNotificationPolicyWriters(t *testing.T) {
	tx := prevReleaseConn(t).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	const tenant = "prev-release-notification-policy-writer"
	require.NoError(t, tx.Unscoped().Where("tenant_id = ?", tenant).Delete(&notificationPolicyPrev{}).Error)

	bridge := func(token string) sql.NullString {
		t.Helper()
		var v sql.NullString
		require.NoError(t, tx.Raw(`SELECT device_type_token_v2 FROM "notification-management".notification_policies
			WHERE tenant_id = ? AND token = ?`, tenant, token).Scan(&v).Error)
		return v
	}

	// v1.15 api_policies.go CreateNotificationPolicy: tx.Create(policy).
	policy := &notificationPolicyPrev{
		TenantId: tenant, Token: "scoped", Name: sql.NullString{String: "Scoped", Valid: true},
		DeviceTypeToken: sql.NullString{String: "thermostat", Valid: true}, Enabled: true,
	}
	require.NoError(t, tx.Create(policy).Error)
	require.Equal(t, policy.DeviceTypeToken, bridge("scoped"), "an old insert must populate the bridge column")
	wide := &notificationPolicyPrev{TenantId: tenant, Token: "tenant-wide", Enabled: true}
	require.NoError(t, tx.Create(wide).Error)
	require.False(t, bridge("tenant-wide").Valid)

	// A v1.16 write is visible to an old SELECT * and survives its whole-row Save.
	require.NoError(t, tx.Exec(`UPDATE "notification-management".notification_policies
		SET device_type_token_v2 = 'meter' WHERE tenant_id = ? AND token = 'scoped'`, tenant).Error)

	var got []notificationPolicyPrev
	require.NoError(t, tx.Where("tenant_id = ?", tenant).Order("token").Find(&got).Error)
	require.Len(t, got, 2)
	require.Equal(t, sql.NullString{String: "meter", Valid: true}, got[0].DeviceTypeToken)
	require.False(t, got[1].DeviceTypeToken.Valid)

	got[0].ThrottleSeconds = sql.NullInt64{Int64: 60, Valid: true}
	require.NoError(t, tx.Omit("Rules").Save(&got[0]).Error)
	require.Equal(t, got[0].DeviceTypeToken, bridge("scoped"))

	// A legacy clear is visible immediately to the replacement reader.
	got[0].DeviceTypeToken = sql.NullString{}
	require.NoError(t, tx.Omit("Rules").Save(&got[0]).Error)
	require.False(t, bridge("scoped").Valid)

	// v1.15 DeleteNotificationPolicy: a hard delete by token.
	require.NoError(t, tx.Unscoped().Where("tenant_id = ? AND token = ?", tenant, "scoped").
		Delete(&notificationPolicyPrev{}).Error)
	var left int64
	require.NoError(t, tx.Unscoped().Model(&notificationPolicyPrev{}).Where("tenant_id = ?", tenant).Count(&left).Error)
	require.Equal(t, int64(1), left)
}
