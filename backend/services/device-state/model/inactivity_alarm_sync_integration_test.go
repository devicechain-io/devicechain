// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
)

// seedUnbridgedRows writes rows whose two alarm-time columns differ, as a v1.15 writer left them
// before the mirror existed. The trigger is installed by the chain, so the seed runs with it
// disabled for its own transaction only.
func seedUnbridgedRows(t *testing.T, api *Api, tokens ...string) {
	t.Helper()
	tx := api.RDB.Database.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
		t.Fatal(err)
	}
	for _, tok := range tokens {
		if err := tx.Exec(`INSERT INTO "device-state".device_states
			(created_at, updated_at, tenant_id, device_token, inactivity_alarm_time, inactivity_alarm_time_v2)
			VALUES (now(), now(), 'bt', ?, ?, NULL)`, tok, sweepT0).Error; err != nil {
			t.Fatalf("seed %s: %v", tok, err)
		}
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
}

func bridgedAlarmTime(t *testing.T, api *Api, token string) bool {
	t.Helper()
	var ds DeviceState
	if err := api.RDB.DB(core.WithTenant(context.Background(), "bt")).Where("device_token = ?", token).First(&ds).Error; err != nil {
		t.Fatal(err)
	}
	return ds.InactivityAlarmTime.Valid && ds.InactivityAlarmTime.Time.Equal(sweepT0)
}

// A row a writer holds on another connection is skipped, not waited for, and reconciled by a
// later pass once the writer lets go; the migration succeeds. Negative controls: while the row
// stays held through every pass the migration FAILS (a mismatch left behind would be a wrong
// deprecated field) and leaves that row alone, and a single pass, the shape the bridge shipped
// with first, fails on the same lock the retrying migration rides out.
func TestTheAlarmSyncRidesOutARowAWriterHolds(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsync")
	seedUnbridgedRows(t, api, "held", "free")
	release := holdRowLock(t, api, "held")
	db := api.RDB.Database

	err := newInactivityAlarmTimeSync(2, 50*time.Millisecond).Migrate(db)
	if err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("with the row held through every pass the migration must fail, got %v", err)
	}
	if !bridgedAlarmTime(t, api, "free") {
		t.Fatal("the control: the free row was not reconciled")
	}
	if bridgedAlarmTime(t, api, "held") {
		t.Fatal("the held row was written while its lock was held")
	}
	if err := newInactivityAlarmTimeSync(1, 0).Migrate(db); err == nil {
		t.Fatal("the control: a single pass succeeded with the row held, so no retry was exercised")
	}

	// The writer lets go partway through the passes: a later pass finishes the row.
	go func() {
		time.Sleep(300 * time.Millisecond)
		release()
	}()
	if err := newInactivityAlarmTimeSync(20, 100*time.Millisecond).Migrate(db); err != nil {
		t.Fatalf("after the writer let go: %v", err)
	}
	if !bridgedAlarmTime(t, api, "held") {
		t.Fatal("the held row was not reconciled after the writer let go")
	}

	// Re-runnable: a second run finds nothing to do.
	if err := NewInactivityAlarmTimeSyncSchema().Migrate(db); err != nil {
		t.Fatalf("second run: %v", err)
	}
}

// A cancelled context ends the wait between passes instead of sleeping it out.
func TestTheAlarmSyncStopsWaitingWhenCancelled(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsynccancel")
	seedUnbridgedRows(t, api, "held")
	holdRowLock(t, api, "held")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := newInactivityAlarmTimeSync(10, time.Minute).Migrate(api.RDB.Database.WithContext(ctx))
	if err == nil {
		t.Fatal("a cancelled migration must fail")
	}
	if waited := time.Since(start); waited > 30*time.Second {
		t.Fatalf("the migration slept through its cancellation (%v)", waited)
	}
}
