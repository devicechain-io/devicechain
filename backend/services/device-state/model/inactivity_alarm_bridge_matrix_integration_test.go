// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// bridgeCase is one write a v1.15 or v1.16 pod can make during a rolling upgrade. seed, when
// set, is the alarm time already on the row (both columns agree, as the bridge keeps them).
// want is the pair the row must hold afterwards, or wantErr the refusal the write must meet.
type bridgeCase struct {
	name    string
	seed    *string
	write   string
	want    [2]*string
	wantErr string
}

func bridgeTime(s string) *string { return &s }

var (
	bridgeT1 = bridgeTime("2026-12-10 12:00:00")
	bridgeT2 = bridgeTime("2026-12-10 13:00:00")
	bridgeT3 = bridgeTime("2026-12-10 14:00:00")
)

const bridgeRow = `INSERT INTO "device-state".device_states (tenant_id, device_token`

func TestFailedAlarmTriggerSplitLeavesLegacyInsertsMirrored(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmguardrollback")
	db := api.RDB.Database.WithContext(t.Context())
	require.NoError(t, db.Exec(`DROP TRIGGER sync_inactivity_alarm_time_insert ON "device-state".device_states`).Error)
	require.NoError(t, db.Exec(inactivityAlarmSyncTrigger).Error)
	// PostgreSQL refuses to replace a constraint trigger. Occupy only the new
	// insert trigger's name, leaving the original combined trigger replaceable.
	require.NoError(t, db.Exec(`CREATE CONSTRAINT TRIGGER sync_inactivity_alarm_time_insert
		AFTER INSERT ON "device-state".device_states FOR EACH ROW WHEN (false)
		EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time()`).Error)

	err := newInactivityAlarmTriggerGuards().Migrate(db)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "42710", pgErr.Code)
	require.Contains(t, pgErr.Message, "sync_inactivity_alarm_time_insert")
	require.Contains(t, pgErr.Message, "constraint trigger")

	var mirrored bool
	require.NoError(t, db.Raw(bridgeRow+`, inactivity_alarm_time)
		VALUES ('bm', 'after-failed-split', ?)
		RETURNING inactivity_alarm_time_v2 IS NOT DISTINCT FROM inactivity_alarm_time`, sweepT0).Row().Scan(&mirrored))
	require.True(t, mirrored, "the original combined trigger must still mirror legacy inserts")
}

// The rolling-upgrade matrix: each release sets, clears and sets-from-NULL its own column, by a
// plain UPDATE and by the upsert conflict arm each release actually sends; a write that leaves
// both columns alone (the heartbeat shape) changes nothing; and a write naming both columns with
// different values is refused, on insert and on update.
var bridgeCases = []bridgeCase{
	{name: "v115 insert sets", write: bridgeRow + `, inactivity_alarm_time) VALUES ('bm', 'm', '2026-12-10 12:00:00Z')`,
		want: [2]*string{bridgeT1, bridgeT1}},
	{name: "v116 insert sets", write: bridgeRow + `, inactivity_alarm_time_v2) VALUES ('bm', 'm', '2026-12-10 12:00:00Z')`,
		want: [2]*string{bridgeT1, bridgeT1}},
	{name: "heartbeat insert", write: bridgeRow + `) VALUES ('bm', 'm')`},
	{name: "dual insert agreeing", write: bridgeRow + `, inactivity_alarm_time, inactivity_alarm_time_v2)
		VALUES ('bm', 'm', '2026-12-10 12:00:00Z', '2026-12-10 12:00:00Z')`, want: [2]*string{bridgeT1, bridgeT1}},
	{name: "dual insert conflicting", write: bridgeRow + `, inactivity_alarm_time, inactivity_alarm_time_v2)
		VALUES ('bm', 'm', '2026-12-10 12:00:00Z', '2026-12-10 13:00:00Z')`, wantErr: "conflicting inactivity_alarm_time columns"},

	{name: "v115 update sets", seed: bridgeT1, write: `UPDATE "device-state".device_states SET inactivity_alarm_time = '2026-12-10 13:00:00Z'`,
		want: [2]*string{bridgeT2, bridgeT2}},
	{name: "v115 update clears", seed: bridgeT1, write: `UPDATE "device-state".device_states SET inactivity_alarm_time = NULL`},
	{name: "v115 update sets from NULL", write: `UPDATE "device-state".device_states SET inactivity_alarm_time = '2026-12-10 12:00:00Z'`,
		want: [2]*string{bridgeT1, bridgeT1}},
	{name: "v116 update sets", seed: bridgeT1, write: `UPDATE "device-state".device_states SET inactivity_alarm_time_v2 = '2026-12-10 13:00:00Z'`,
		want: [2]*string{bridgeT2, bridgeT2}},
	{name: "v116 update clears", seed: bridgeT1, write: `UPDATE "device-state".device_states SET inactivity_alarm_time_v2 = NULL`},
	{name: "v116 update sets from NULL", write: `UPDATE "device-state".device_states SET inactivity_alarm_time_v2 = '2026-12-10 12:00:00Z'`,
		want: [2]*string{bridgeT1, bridgeT1}},

	{name: "v115 upsert sets", seed: bridgeT1, write: bridgeRow + `, inactivity_alarm_time) VALUES ('bm', 'm', '2026-12-10 13:00:00Z')
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET inactivity_alarm_time = excluded.inactivity_alarm_time`,
		want: [2]*string{bridgeT2, bridgeT2}},
	{name: "v115 upsert clears", seed: bridgeT1, write: bridgeRow + `, inactivity_alarm_time) VALUES ('bm', 'm', NULL)
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET inactivity_alarm_time = excluded.inactivity_alarm_time`},
	{name: "v116 upsert sets", seed: bridgeT1, write: bridgeRow + `, inactivity_alarm_time_v2) VALUES ('bm', 'm', '2026-12-10 13:00:00Z')
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET inactivity_alarm_time_v2 = excluded.inactivity_alarm_time_v2`,
		want: [2]*string{bridgeT2, bridgeT2}},
	{name: "v116 upsert clears", seed: bridgeT1, write: bridgeRow + `, inactivity_alarm_time_v2) VALUES ('bm', 'm', NULL)
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET inactivity_alarm_time_v2 = excluded.inactivity_alarm_time_v2`},

	{name: "unchanged update", seed: bridgeT1, write: `UPDATE "device-state".device_states
		SET inactivity_alarm_time = inactivity_alarm_time, inactivity_alarm_time_v2 = inactivity_alarm_time_v2`,
		want: [2]*string{bridgeT1, bridgeT1}},
	{name: "dual update conflicting", seed: bridgeT1, write: `UPDATE "device-state".device_states
		SET inactivity_alarm_time = '2026-12-10 13:00:00Z', inactivity_alarm_time_v2 = '2026-12-10 14:00:00Z'`,
		wantErr: "conflicting inactivity_alarm_time columns"},
	{name: "dual update agreeing", seed: bridgeT1, write: `UPDATE "device-state".device_states
		SET inactivity_alarm_time = '2026-12-10 14:00:00Z', inactivity_alarm_time_v2 = '2026-12-10 14:00:00Z'`,
		want: [2]*string{bridgeT3, bridgeT3}},
}

// runBridgeMatrix runs every case in a transaction of its own, rolled back, and returns the names
// of the cases whose outcome was wrong, each with what it saw.
func runBridgeMatrix(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	failed := map[string]string{}
	for _, c := range bridgeCases {
		if got := runBridgeCase(db, c); got != "" {
			failed[c.name] = got
		}
	}
	return failed
}

func runBridgeCase(db *gorm.DB, c bridgeCase) string {
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error.Error()
	}
	defer tx.Rollback()
	if strings.HasPrefix(c.write, "UPDATE") || c.seed != nil {
		// Seed the row agreeing on both columns, as the bridge leaves it, without the bridge.
		if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
			return err.Error()
		}
		if err := tx.Exec(bridgeRow+`, inactivity_alarm_time, inactivity_alarm_time_v2) VALUES ('bm', 'm', ?, ?)`,
			c.seed, c.seed).Error; err != nil {
			return "seed: " + err.Error()
		}
		if err := tx.Exec(`SET LOCAL session_replication_role = origin`).Error; err != nil {
			return err.Error()
		}
	}
	err := tx.Exec(c.write).Error
	if c.wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			return fmt.Sprintf("want refusal %q, got %v", c.wantErr, err)
		}
		return ""
	}
	if err != nil {
		return "write: " + err.Error()
	}
	var old, v2 *string
	if err := tx.Raw(`SELECT
		to_char(inactivity_alarm_time AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS'),
		to_char(inactivity_alarm_time_v2 AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') FROM "device-state".device_states
		WHERE tenant_id = 'bm' AND device_token = 'm'`).Row().Scan(&old, &v2); err != nil {
		return "read: " + err.Error()
	}
	show := func(p *string) string {
		if p == nil {
			return "NULL"
		}
		return *p
	}
	if show(old) != show(c.want[0]) || show(v2) != show(c.want[1]) {
		return fmt.Sprintf("got (%s, %s), want (%s, %s)", show(old), show(v2), show(c.want[0]), show(c.want[1]))
	}
	return ""
}

// Every write either release can make during the rolling upgrade is bridged exactly as before the
// guards, through the triggers the migration chain installs.
func TestTheGuardedAlarmBridgeCoversBothReleasesWrites(t *testing.T) {
	api := newPostgresProjectionApi(t, "bridgematrix")
	db := api.RDB.Database
	if failed := runBridgeMatrix(t, db); len(failed) > 0 {
		t.Fatalf("the installed bridge mishandles: %v", failed)
	}

	// The pre-guard trigger is the reference: it answers the same matrix the same way.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DROP TRIGGER sync_inactivity_alarm_time_insert ON "device-state".device_states`).Error; err != nil {
			return err
		}
		return tx.Exec(inactivityAlarmSyncTrigger).Error
	}))
	if failed := runBridgeMatrix(t, db); len(failed) > 0 {
		t.Fatalf("the pre-guard bridge mishandles: %v", failed)
	}
}

// Negative controls: each planted guard defect turns exactly the cases it breaks red, so every
// case above is shown to be able to fail.
func TestEachPlantedAlarmBridgeGuardDefectIsCaught(t *testing.T) {
	api := newPostgresProjectionApi(t, "bridgedefects")
	db := api.RDB.Database
	const (
		insertGuard = `NEW.inactivity_alarm_time IS DISTINCT FROM NEW.inactivity_alarm_time_v2`
		updateGuard = `NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time
			OR NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2`
	)
	defects := []struct {
		name, insertWhen, updateWhen string
		breaks                       []string
	}{
		{name: "N1 NULL-unsafe insert guard",
			insertWhen: `NEW.inactivity_alarm_time <> NEW.inactivity_alarm_time_v2`, updateWhen: updateGuard,
			breaks: []string{"v115 insert sets", "v116 insert sets"}},
		{name: "N2 insert guard skips a conflicting pair",
			insertWhen: `NEW.inactivity_alarm_time IS NULL OR NEW.inactivity_alarm_time_v2 IS NULL`, updateWhen: updateGuard,
			breaks: []string{"dual insert conflicting"}},
		{name: "N3 update guard ignores the v1.15 column",
			insertWhen: insertGuard, updateWhen: `NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2`,
			breaks: []string{"v115 update sets", "v115 update clears", "v115 update sets from NULL", "v115 upsert sets", "v115 upsert clears"}},
		{name: "N4 update guard ignores the v1.16 column",
			insertWhen: insertGuard, updateWhen: `NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time`,
			breaks: []string{"v116 update sets", "v116 update clears", "v116 update sets from NULL", "v116 upsert sets", "v116 upsert clears"}},
		{name: "N5 NULL-unsafe update guard",
			insertWhen: insertGuard, updateWhen: `NEW.inactivity_alarm_time <> OLD.inactivity_alarm_time
				OR NEW.inactivity_alarm_time_v2 <> OLD.inactivity_alarm_time_v2`,
			breaks: []string{"v115 update clears", "v115 update sets from NULL", "v116 update clears",
				"v116 update sets from NULL", "v115 upsert clears", "v116 upsert clears"}},
		{name: "N6 update guard skips a write to both columns",
			insertWhen: insertGuard, updateWhen: `(NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time)
				<> (NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2)`,
			breaks: []string{"dual update conflicting"}},
	}
	for _, d := range defects {
		t.Run(d.name, func(t *testing.T) {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				for _, stmt := range []string{
					`CREATE OR REPLACE TRIGGER sync_inactivity_alarm_time BEFORE UPDATE OF inactivity_alarm_time, inactivity_alarm_time_v2
						ON "device-state".device_states FOR EACH ROW WHEN (` + d.updateWhen + `)
						EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time()`,
					`CREATE OR REPLACE TRIGGER sync_inactivity_alarm_time_insert BEFORE INSERT
						ON "device-state".device_states FOR EACH ROW WHEN (` + d.insertWhen + `)
						EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time()`,
				} {
					if err := tx.Exec(stmt).Error; err != nil {
						return err
					}
				}
				return nil
			}))
			failed := runBridgeMatrix(t, db)
			names := make([]string, 0, len(failed))
			for name := range failed {
				names = append(names, name)
			}
			slices.Sort(names)
			want := slices.Clone(d.breaks)
			slices.Sort(want)
			require.Equal(t, want, names, "cases turned red by %s: %v", d.name, failed)
		})
	}

	// The control: the migration's own guards, reinstalled over the last defect, pass again.
	require.NoError(t, newInactivityAlarmTriggerGuards().Migrate(db))
	if failed := runBridgeMatrix(t, db); len(failed) > 0 {
		t.Fatalf("after re-running the migration over a planted defect: %v", failed)
	}
}
