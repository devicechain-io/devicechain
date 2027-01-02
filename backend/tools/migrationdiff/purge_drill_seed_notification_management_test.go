// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"gorm.io/gorm"
)

func seedTenantNotificationManagement(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	// One text message and the day it was counted on. Neither has a foreign key, and both outlive
	// their channel, so each is reached by its own tenant column.
	mustExec(t, db, `INSERT INTO "notification-management".sms_sends
		(id, tenant_id, channel_id, alarm_token, cycle_us, step, step_ref, reserved_at, status)
		VALUES (?, ?, ?, 'drill-alarm', 1, 'RAISED', 1, now(), 'ACCEPTED')`, base+40, tenant, base+41)
	mustExec(t, db, `INSERT INTO "notification-management".sms_daily (tenant_id, day, ceiling, used)
		VALUES (?, '2027-01-01', 10, 1)`, tenant)
}
