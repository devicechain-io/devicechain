// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const journalTable = `"user-management".audit_events`

func (m Manager) Start(ctx context.Context, revision int64) error {
	return Start(ctx, m.DB, revision)
}

func (m Manager) Resume(ctx context.Context, revision int64) error {
	return openCoverage(ctx, m.DB, revision, false)
}

func (m Manager) Pause(ctx context.Context) error {
	return Pause(ctx, m.DB)
}

// Start opens the first coverage interval on a prepared instance. The journal
// lock drains earlier inserts before the trigger and start stamp commit together.
func Start(ctx context.Context, db *gorm.DB, revision int64) error {
	return openCoverage(ctx, db, revision, true)
}

func openCoverage(ctx context.Context, db *gorm.DB, revision int64, first bool) error {
	if !instanceScope(ctx) {
		return ErrDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := rdb.AlterBusyTable(ctx, db, journalTable, func(tx *gorm.DB) error {
		if err := beginInterval(tx, revision, first); err != nil {
			return err
		}
		operation := "audit_stream_start"
		if !first {
			operation = "audit_stream_resume"
		}
		if err := recordControl(tx, operation, 1); err != nil {
			return err
		}
		return tx.Exec(`CREATE TRIGGER audit_stream_capture AFTER INSERT ON ` + journalTable + `
			FOR EACH ROW EXECUTE FUNCTION "user-management".queue_audit_v1()`).Error
	})
	if err != nil {
		return fmt.Errorf("audit capture start unverified: %w", err)
	}
	return verify(ctx, db, true)
}

func beginInterval(tx *gorm.DB, revision int64, first bool) error {
	begin := tx.Exec(`UPDATE audit_stream_state
		SET started_at = ?, stopped_at = NULL, generation = generation + 1
		WHERE singleton AND (started_at IS NULL) = ? AND (started_at IS NULL OR stopped_at IS NOT NULL)
		AND destination IS NOT NULL AND revision = ? AND revision > 0 AND tested_revision = revision`,
		rdb.WallNowExpr(tx, time.Now), first, revision)
	if begin.Error != nil {
		return begin.Error
	}
	if begin.RowsAffected != 1 {
		return ErrStale
	}
	return nil
}

// Pause physically removes capture even if the queue is unusable. A generation
// change invalidates outstanding delivery attempts but leaves their IDs intact.
// A lost commit reply can be reconciled by repeating Pause.
func Pause(ctx context.Context, db *gorm.DB) error {
	return pause(ctx, db, nil)
}

// PauseAt fences the operator request while retaining the unconditional emergency pause.
func (m Manager) PauseAt(ctx context.Context, generation int64) error {
	return pause(ctx, m.DB, &generation)
}

func pause(ctx context.Context, db *gorm.DB, generation *int64) error {
	if !instanceScope(ctx) {
		return ErrDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{journalTable}, func(tx *gorm.DB) error {
		if err := tx.Exec(`DROP TRIGGER IF EXISTS audit_stream_capture ON ` + journalTable).Error; err != nil {
			return err
		}
		closed := tx.Exec(`WITH closed AS (UPDATE "user-management".audit_stream_state
			SET stopped_at = ?, generation = generation + 1, lease_until = NULL
			WHERE singleton AND started_at IS NOT NULL AND stopped_at IS NULL AND (? OR generation = ?)
			RETURNING generation, started_at, stopped_at)
			INSERT INTO "user-management".audit_stream_coverage (generation, started_at, stopped_at, reason)
			SELECT generation, started_at, stopped_at, 'pause' FROM closed`, rdb.WallNowExpr(tx, time.Now), generation == nil, generation)
		if closed.Error != nil {
			return closed.Error
		}
		if closed.RowsAffected == 0 && generation != nil {
			return ErrStale // Rolls back the trigger drop too.
		}
		return recordControl(tx, "audit_stream_pause", closed.RowsAffected)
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

// Discard checks the exact committed count inside the paused generation.
// Advancing the sequence prevents reuse of an ambiguously accepted batch ID.
func (m Manager) Discard(ctx context.Context, generation int64, confirmation string) error {
	return m.reset(ctx, generation, func(tx *gorm.DB) error {
		removed := tx.Exec("DELETE FROM audit_stream_pending")
		if removed.Error != nil {
			return removed.Error
		}
		if removed.RowsAffected == 0 || confirmation != "DISCARD "+strconv.FormatInt(removed.RowsAffected, 10) {
			return ErrStale
		}
		if err := tx.Exec("UPDATE audit_stream_state SET sequence = sequence + 1 WHERE singleton").Error; err != nil {
			return err
		}
		return recordControl(tx, "audit_stream_discard", removed.RowsAffected)
	})
}

// ResetIncarnation releases the selection after a restore. The queue already
// contains the selected IDs. Confirm the old identity to prevent a second reset.
func (m Manager) ResetIncarnation(ctx context.Context, generation int64, confirmation string) error {
	return m.reset(ctx, generation, func(tx *gorm.DB) error {
		// Compare under the reset lock without passing typed text to SQL tracing.
		var old string
		if err := tx.Raw("SELECT incarnation FROM audit_stream_state WHERE singleton").Row().Scan(&old); err != nil {
			return err
		}
		if confirmation != "RESET "+old {
			return ErrStale
		}
		if err := tx.Exec("UPDATE audit_stream_state SET incarnation = ?, sequence = 0, accepted_at = NULL WHERE singleton", uuid.NewString()).Error; err != nil {
			return err
		}
		return recordControl(tx, "audit_stream_reset", 0)
	})
}

func (m Manager) reset(ctx context.Context, generation int64, change func(*gorm.DB) error) error {
	if !instanceScope(ctx) {
		return ErrDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return m.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock before touching the pending IDs. Resume and late replies
		// must see the whole decision or none of it.
		saved := tx.Exec(`UPDATE audit_stream_state SET generation = generation + 1,
			batch_ids = NULL, lease_until = NULL, retry_at = NULL, failures = 0, last_failure = NULL
			WHERE singleton AND started_at IS NOT NULL AND stopped_at IS NOT NULL AND generation = ?`, generation)
		if saved.Error != nil {
			return saved.Error
		}
		if saved.RowsAffected != 1 {
			return ErrStale
		}
		return change(tx)
	})
}

func recordControl(tx *gorm.DB, operation string, count int64) error {
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	actor := "system"
	if claims, ok := auth.ClaimsFromContext(tx.Statement.Context); ok {
		actor = claims.Username
	}
	table := "audit_stream_state"
	if operation == "audit_stream_discard" {
		table = "audit_stream_pending"
	}
	return tx.Create(&rdb.AuditEvent{OccurredTime: now, Category: rdb.AuditCategoryMutation,
		Actor: actor, Operation: operation, TableName: table, RowsAffected: count}).Error
}
