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
	mustExec(t, db, `INSERT INTO "event-processing".device_rosters
	               (tenant, device_token, profile_token, expected_since, deleted, last_event_at)
	             VALUES (?, ?, 'p', now(), false, now())`, tenant, tenant+"-dev")
}
