// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Frozen transaction and catalog checks for the three journal IDs. The
// startup advisory lock serializes creators, but the marker is written later.
func journalMigrationV20(id string, install func(*gorm.DB) error) *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: id,
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() == "sqlite" {
				return nil
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, 30*time.Second)
			defer cancel()
			for attempt := 1; ; attempt++ {
				err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					for _, stmt := range []string{`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`,
						"SET LOCAL lock_timeout = '200ms'", "SET LOCAL statement_timeout = '10s'"} {
						if err := tx.Exec(stmt).Error; err != nil {
							return err
						}
					}
					return install(tx)
				})
				if attempt == 3 || (!rdb.IsLockNotAvailable(err) && !rdb.IsDeadlock(err)) {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(100*time.Millisecond + rand.N(200*time.Millisecond)):
				}
			}
		},
		Rollback: func(*gorm.DB) error { return errors.New("control operation history survives binary rollback") },
	}
}

func installJournalTable(tx *gorm.DB, snapshot schema.Tabler, ddl ...string) error {
	table := snapshot.TableName()
	var exists bool
	if err := tx.Raw(`SELECT to_regclass(?) IS NOT NULL`, `"user-management".`+table).Scan(&exists).Error; err != nil {
		return err
	}
	if exists {
		if err := tx.Exec("LOCK TABLE " + table + " IN ACCESS EXCLUSIVE MODE").Error; err != nil {
			return err
		}
	} else {
		for _, stmt := range ddl {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
	}
	return verifyJournalTable(tx, table, ddl...)
}

func verifyJournalTable(tx *gorm.DB, table string, ddl ...string) error {
	match, err := journalMatches(tx, table, ddl...)
	if err != nil {
		return err
	}
	if !match {
		return fmt.Errorf("unexpected journal catalog for %s", table)
	}
	return nil
}

// Let the running major parse the frozen DDL. Compare against a sibling
// inside a savepoint so no probe object survives, even on a lost-marker replay.
// The receipt FK on both tables must resolve to the same real parent.
func journalMatches(tx *gorm.DB, table string, ddl ...string) (bool, error) {
	actual, err := journalCatalog(tx, table)
	if err != nil {
		return false, err
	}
	if err := tx.Exec("SAVEPOINT journal_shape").Error; err != nil {
		return false, err
	}
	prefix := strings.NewReplacer(table, "v_"+table, "ux_control_", "v_ux_control_", "ix_control_", "v_ix_control_")
	for _, stmt := range ddl {
		if err := tx.Exec(prefix.Replace(stmt)).Error; err != nil {
			return false, err
		}
	}
	expected, err := journalCatalog(tx, "v_"+table)
	if err != nil {
		return false, err
	}
	if err := tx.Exec("ROLLBACK TO SAVEPOINT journal_shape").Error; err != nil {
		return false, err
	}
	for i := range expected {
		expected[i] = strings.ReplaceAll(expected[i], "v_", "")
	}
	slices.Sort(expected)
	slices.Sort(actual)
	return len(expected) > 0 && slices.Equal(actual, expected), nil
}

func journalCatalog(tx *gorm.DB, table string) ([]string, error) {
	var rows []string
	err := tx.Raw(`WITH rel AS (SELECT ?::regclass AS id)
		SELECT json_build_array('table', relkind, relpersistence, relrowsecurity, relforcerowsecurity,
			relispartition, relhasrules, relhassubclass)::text FROM pg_class, rel WHERE oid = rel.id
		UNION ALL
		SELECT json_build_array('column', attnum, attname, atttypid, atttypmod, attcollation,
			attnotnull, atthasdef, attidentity, attgenerated, attisdropped)::text
			FROM pg_attribute, rel WHERE attrelid = rel.id AND attnum > 0
		UNION ALL
		SELECT json_build_array('constraint', conname, convalidated, confrelid,
			pg_get_constraintdef(oid))::text FROM pg_constraint, rel WHERE conrelid = rel.id
		UNION ALL
		SELECT json_build_array('index', indisvalid, indisready, indislive,
			pg_get_indexdef(indexrelid))::text FROM pg_index, rel WHERE indrelid = rel.id
		UNION ALL
		SELECT tgname::text FROM pg_trigger, rel WHERE tgrelid = rel.id AND NOT tgisinternal`,
		`"user-management".`+table).Scan(&rows).Error
	return rows, err
}
