// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const journalTable = `"user-management".audit_events`

// Start opens the first coverage interval on a prepared instance. The journal
// lock drains earlier inserts before the trigger and start stamp commit together.
func Start(ctx context.Context, db *gorm.DB, revision int64) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := rdb.AlterBusyTable(ctx, db, journalTable, func(tx *gorm.DB) error {
		begin := tx.Exec(`UPDATE "user-management".audit_stream_state
			SET started_at = ?, generation = generation + 1
			WHERE singleton AND started_at IS NULL AND destination IS NOT NULL
			AND revision = ? AND revision > 0 AND tested_revision = revision`, rdb.WallNowExpr(tx, time.Now), revision)
		if begin.Error != nil {
			return begin.Error
		}
		if begin.RowsAffected != 1 {
			return errors.New("audit capture requires a tested destination and an unused interval")
		}
		return tx.Exec(`CREATE TRIGGER audit_stream_capture AFTER INSERT ON ` + journalTable + `
			FOR EACH ROW EXECUTE FUNCTION "user-management".queue_audit_v1()`).Error
	})
	if err != nil {
		return fmt.Errorf("audit capture start unverified: %w", err)
	}
	return verify(ctx, db, true)
}

// Pause physically removes capture even if the queue is unusable. A generation
// change invalidates outstanding delivery attempts but leaves their IDs intact.
// A lost commit reply can be reconciled by repeating Pause.
func Pause(ctx context.Context, db *gorm.DB) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{journalTable}, func(tx *gorm.DB) error {
		if err := tx.Exec(`DROP TRIGGER IF EXISTS audit_stream_capture ON ` + journalTable).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE "user-management".audit_stream_state
			SET stopped_at = ?, generation = generation + 1
			WHERE singleton AND started_at IS NOT NULL AND stopped_at IS NULL`, rdb.WallNowExpr(tx, time.Now)).Error
	})
	if err != nil {
		return fmt.Errorf("audit capture pause unverified: %w", err)
	}
	return verify(ctx, db, false)
}

// Read both facts from one post-commit snapshot. Disabled triggers still count
// as installed. Never report a successful change from the state row alone.
func verify(ctx context.Context, db *gorm.DB, active bool) error {
	var verified bool
	err := db.WithContext(ctx).Raw(`SELECT started_at IS NOT NULL AND (stopped_at IS NULL) = ?
		AND EXISTS (SELECT FROM pg_catalog.pg_trigger
			WHERE tgrelid = '"user-management".audit_events'::regclass
			AND tgname = 'audit_stream_capture') = ?
		FROM "user-management".audit_stream_state WHERE singleton`, active, active).Row().Scan(&verified)
	if err != nil {
		return fmt.Errorf("audit capture unverified: %w", err)
	}
	if !verified {
		return errors.New("audit capture state or trigger disagrees with requested mode")
	}
	return nil
}
