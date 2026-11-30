// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// ErrFleetOperationNotActivated is returned by the activation check when the database does not
// enforce the device attribute writer protocol. It is the one answer to "may a fleet operation
// post right now", and the answer is no unless the guard is provably in place.
var ErrFleetOperationNotActivated = errors.New("fleet operations are not activated: the database does not enforce the device attribute writer protocol")

// CheckFleetOperationActivation is the check every fleet-operation posting transaction makes
// before its first write, inside that transaction.
//
// It first takes ROW EXCLUSIVE on the device attribute table, the lock the posting writes need
// anyway, and only then reads the catalog. The order is the point: ALTER TABLE ... DISABLE TRIGGER
// and DROP TRIGGER take SHARE ROW EXCLUSIVE, which conflicts with ROW EXCLUSIVE, so once this
// transaction holds the lock nobody can disable the guard until it ends. Reading first and locking
// second would leave a window in which the answer goes stale before the writes it permits.
//
// The catalog must show both expected triggers (name, function name AND body hash, BEFORE ROW on
// INSERT, UPDATE and DELETE, no WHEN condition) enabled ALWAYS: the one that refuses an unmarked
// write and the one that refuses a write from a session that started with the marker set by a
// default. Without the second, removing such a default would not end the bypass: PostgreSQL applies
// defaults when a session starts, so pooled sessions opened under it stay marked, and the catalog
// inspection below, which sees only the defaults that exist NOW, would answer activated over them.
// Anything else, an unreadable catalog included, fails closed. On a database other than
// PostgreSQL (the SQLite unit fixtures) there is no guard to find and the check refuses.
func CheckFleetOperationActivation(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil {
		return errors.New("the fleet-operation activation check requires a transaction")
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return errors.New("the fleet-operation activation check requires a transaction")
	}
	if tx.Dialector.Name() != "postgres" {
		return ErrFleetOperationNotActivated
	}
	if err := tx.Exec(`LOCK TABLE "device-management".entity_attributes IN ROW EXCLUSIVE MODE`).Error; err != nil {
		return fmt.Errorf("lock the device attribute table for the activation check: %w", err)
	}
	// Keep this SELECT separate from, and after, LOCK: at READ COMMITTED it gets a
	// fresh snapshot after any disabling DDL we waited for has committed. Combining
	// the facts saves two round trips per line without caching across transactions.
	var facts struct {
		Isolation string
		Enforced  bool
		Defaults  int64
	}
	// A default for the marker at the database or role level would mark EVERY writer, which is the guard
	// switched off without touching the trigger or the function. The readiness answer reads the same
	// expression (fleetOperationProtocolDefaults), so the two cannot disagree about it.
	if err := tx.Raw(`SELECT current_setting('transaction_isolation') AS isolation,
  EXISTS (SELECT 1`+fleetOperationEnforcementCatalogSQL+`
    AND t.tgenabled = 'A')
  AND EXISTS (SELECT 1`+fleetOperationEnforcementCatalogSQL+`
    AND t.tgenabled = 'A') AS enforced,
  `+fleetOperationProtocolDefaultsSQL+` AS defaults`,
		FleetOperationEnforcementFunction, FleetOperationEnforcementFunctionMD5, FleetOperationEnforcementTrigger,
		FleetOperationOriginFunction, FleetOperationOriginFunctionMD5, FleetOperationOriginTrigger).Scan(&facts).Error; err != nil {
		return fmt.Errorf("read the facts for the activation check: %w", err)
	}
	// Under REPEATABLE READ or SERIALIZABLE an earlier statement may already have
	// fixed the snapshot: a DISABLE committed after it would be invisible even
	// though we now hold the lock. Refuse those snapshots before trusting the facts.
	if facts.Isolation != "read committed" {
		return fmt.Errorf("%w: the check needs READ COMMITTED, not %s", ErrFleetOperationNotActivated, facts.Isolation)
	}
	if !facts.Enforced {
		return ErrFleetOperationNotActivated
	}
	if facts.Defaults > 0 {
		return fmt.Errorf("%w: a default for devicechain.attr_protocol is set on the database or a role, which marks every writer", ErrFleetOperationNotActivated)
	}
	return nil
}

// fleetOperationProtocolDefaultsSQL counts the database-level and role-level defaults for the
// writer-protocol marker that apply in this database: a row of pg_db_role_setting for this
// database or for every database, for any role, that sets devicechain.attr_protocol. Any such
// default marks every writer it reaches, so the guard is off without a change to the trigger or the
// function. It is the one inspection of those defaults: the activation check embeds it in its single
// facts query and the readiness answer runs it through fleetOperationProtocolDefaults, so the
// observation and the posting-time decision cannot drift apart.
const fleetOperationProtocolDefaultsSQL = `(SELECT count(*) FROM pg_catalog.pg_db_role_setting s
WHERE (s.setdatabase = 0 OR s.setdatabase = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database()))
  AND EXISTS (SELECT 1 FROM unnest(s.setconfig) c WHERE c LIKE 'devicechain.attr_protocol=%'))`

// fleetOperationProtocolDefaults reports how many database-level or role-level defaults for the
// writer-protocol marker apply in this database, by the activation check's own expression. A
// failed read is returned as an error, never as zero.
func fleetOperationProtocolDefaults(db *gorm.DB) (int64, error) {
	var n int64
	if err := db.Raw(`SELECT ` + fleetOperationProtocolDefaultsSQL).Scan(&n).Error; err != nil {
		return 0, err
	}
	return n, nil
}
