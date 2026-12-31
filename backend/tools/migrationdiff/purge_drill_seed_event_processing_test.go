// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"gorm.io/gorm"
)

func seedTenantEventProcessing(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "event-processing".average_usage
	               (tenant_id, partition_id, readings, windows, late, too_old, over_limit, no_room, sampled_at)
	             VALUES (?, 'p1', 1, 1, 0, 0, 0, 0, now()), (?, 'p2', 1, 1, 0, 0, 0, 0, now())`, tenant, tenant)
	mustExec(t, db, `INSERT INTO "event-processing".device_rosters
	               (tenant, device_token, profile_token, expected_since, deleted, last_event_at)
	             VALUES (?, ?, 'p', now(), false, now())`, tenant, tenant+"-dev")
}
