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

// Source commit: 87fb2ee62f123d812927664836258f7a4b529fc8 (v1.15.0).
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

// A v1.15 notification-management pod keeps creating, saving, reading and hard-deleting
// policies on a table that has the nullable device_type_token_v2 bridge column: its
// writes omit the column, which stays NULL, and its whole-row Save leaves a value a newer
// pod wrote there alone.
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
	require.False(t, bridge("scoped").Valid, "an old insert leaves the bridge column NULL")
	wide := &notificationPolicyPrev{TenantId: tenant, Token: "tenant-wide", Enabled: true}
	require.NoError(t, tx.Create(wide).Error)
	require.False(t, bridge("tenant-wide").Valid)

	// A newer pod fills the bridge; v1.15's whole-row Save (UpdateNotificationPolicy:
	// Omit("Rules").Save(policy)) names only the columns it knows.
	require.NoError(t, tx.Exec(`UPDATE "notification-management".notification_policies
		SET device_type_token_v2 = device_type_token WHERE tenant_id = ? AND token = 'scoped'`, tenant).Error)
	policy.ThrottleSeconds = sql.NullInt64{Int64: 60, Valid: true}
	require.NoError(t, tx.Omit("Rules").Save(policy).Error)
	require.Equal(t, sql.NullString{String: "thermostat", Valid: true}, bridge("scoped"),
		"an old whole-row save leaves the bridge column as a newer pod wrote it")

	// An old SELECT * reader decodes the expanded row.
	var got []notificationPolicyPrev
	require.NoError(t, tx.Where("tenant_id = ?", tenant).Order("token").Find(&got).Error)
	require.Len(t, got, 2)
	require.Equal(t, "thermostat", got[0].DeviceTypeToken.String)
	require.Equal(t, int64(60), got[0].ThrottleSeconds.Int64)
	require.False(t, got[1].DeviceTypeToken.Valid)

	// v1.15 DeleteNotificationPolicy: a hard delete by token.
	require.NoError(t, tx.Unscoped().Where("tenant_id = ? AND token = ?", tenant, "scoped").
		Delete(&notificationPolicyPrev{}).Error)
	var left int64
	require.NoError(t, tx.Unscoped().Model(&notificationPolicyPrev{}).Where("tenant_id = ?", tenant).Count(&left).Error)
	require.Equal(t, int64(1), left)
}
