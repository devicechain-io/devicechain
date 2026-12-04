// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"time"

	"github.com/devicechain-io/dc-microservice/x509trust"
	"gorm.io/gorm"
)

// The set-based half of a CRL write. An upload's entries are staged in a table that lives for one
// transaction, and the stored list is made equal to the staged set by SQL: the Go side holds one
// batch of rows at a time and counts, never the entries. Writing the entries is the slow part of an
// upload, so it happens BEFORE the anchor row is locked.

// stageBatch is the staged rows per INSERT: three columns a row, far under PostgreSQL's 65 535
// parameters.
const stageBatch = 5000

// crlStageTable is the per-transaction table a CRL's entries are staged in.
const crlStageTable = "dc_crl_stage"

// crlStageRow is one staged entry.
type crlStageRow struct {
	Serial    string
	Reason    string
	RevokedAt time.Time
}

func (crlStageRow) TableName() string { return crlStageTable }

// AuditExempt: staging is scratch space for a write the journal records through the list row.
func (crlStageRow) AuditExempt() bool { return true }

// StageCrlEntries copies the CRL's entries into a TEMP table (invisible to every other session,
// dropped at commit or rollback), in batches. It takes no lock on the anchor. SQLite (the unit
// tests' database) has no ON COMMIT DROP, so the caller drops it explicitly (DropCrlStage).
func StageCrlEntries(tx *gorm.DB, entries []x509trust.RevokedEntry) error {
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("CREATE TEMP TABLE " + crlStageTable +
			" (serial varchar(64) PRIMARY KEY, reason varchar(32) NOT NULL, revoked_at timestamptz NOT NULL) ON COMMIT DROP").Error; err != nil {
			return err
		}
	} else {
		if err := tx.Exec("DROP TABLE IF EXISTS temp." + crlStageTable).Error; err != nil {
			return err
		}
		if err := tx.Exec("CREATE TEMP TABLE " + crlStageTable +
			" (serial varchar(64) PRIMARY KEY, reason varchar(32) NOT NULL, revoked_at datetime NOT NULL)").Error; err != nil {
			return err
		}
	}
	batch := make([]crlStageRow, 0, min(stageBatch, len(entries)))
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := tx.Create(&batch).Error
		batch = batch[:0]
		return err
	}
	for _, e := range entries {
		batch = append(batch, crlStageRow{Serial: e.Serial, Reason: string(e.Reason), RevokedAt: e.RevokedAt.UTC()})
		if len(batch) == stageBatch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if tx.Dialector.Name() == "postgres" {
		// A temp table has no statistics until it is analysed, and without them the planner joins it
		// to the entries by a plan that is quadratic in the list. One pass over the staged rows.
		return tx.Exec("ANALYZE " + crlStageTable).Error
	}
	return nil
}

func DropCrlStage(tx *gorm.DB) error {
	if tx.Dialector.Name() == "postgres" {
		return nil // ON COMMIT DROP
	}
	return tx.Exec("DROP TABLE IF EXISTS temp." + crlStageTable).Error
}

// CrlNewTable holds, for one transaction, the serials an upload newly revokes (staged and not yet
// in the list's stored entries). It exists only when a session kicker is wired, because its one
// reader is the live-session kick, which runs after the anchor row is locked: matching the links
// there, and not while the entries were being written, is what keeps a credential registered in
// between from being missed.
const CrlNewTable = "dc_crl_new"

// KeepNewSerials copies the staged serials the list does not hold yet into CrlNewTable. Called
// before ApplyStagedEntries inserts them.
func KeepNewSerials(tx *gorm.DB, tenant string, anchorId uint, list *DeviceRevocationList) error {
	args := []any{tenant, anchorId, list.ID, list.IssuerKey, list.IssuerName}
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("CREATE TEMP TABLE "+CrlNewTable+" ON COMMIT DROP AS SELECT s.serial FROM "+crlStageTable+
			" s WHERE NOT EXISTS (SELECT 1 FROM device_revoked_certificates e WHERE e.tenant_id = ? AND e.trust_anchor_id = ? AND e.revocation_list_id = ? AND e.kind = 'CRL' AND e.issuer_key = ? AND e.issuer_name = ? AND e.serial = s.serial)",
			args...).Error; err != nil {
			return err
		}
		return tx.Exec("ANALYZE " + CrlNewTable).Error
	}
	if err := tx.Exec("DROP TABLE IF EXISTS temp." + CrlNewTable).Error; err != nil {
		return err
	}
	return tx.Exec("CREATE TEMP TABLE "+CrlNewTable+" AS SELECT s.serial FROM "+crlStageTable+
		" s WHERE NOT EXISTS (SELECT 1 FROM device_revoked_certificates e WHERE e.tenant_id = ? AND e.trust_anchor_id = ? AND e.revocation_list_id = ? AND e.kind = 'CRL' AND e.issuer_key = ? AND e.issuer_name = ? AND e.serial = s.serial)",
		args...).Error
}

func DropCrlNew(tx *gorm.DB) error {
	if tx.Dialector.Name() == "postgres" {
		return nil // ON COMMIT DROP
	}
	return tx.Exec("DROP TABLE IF EXISTS temp." + CrlNewTable).Error
}

// ApplyStagedEntries makes the stored entries of the list equal the staged ones. Entries the staged
// set does not carry (or carries with another reason) are deleted, and staged entries the list does
// not hold are inserted from the staging table, so only the difference is written. newly counts
// entries that were not there before at all; a changed reason is not a new revocation. Every
// statement carries the tenant, the anchor, the list and the issuer identity, so each is also an
// index lookup of the connect read's own shape.
func ApplyStagedEntries(tx *gorm.DB, tenant string, anchorId uint, list *DeviceRevocationList, keepNew bool) (newly, removed int, err error) {
	const (
		scopeE = "e.tenant_id = ? AND e.trust_anchor_id = ? AND e.revocation_list_id = ? AND e.kind = 'CRL' AND e.issuer_key = ? AND e.issuer_name = ?"
		scope  = "tenant_id = ? AND trust_anchor_id = ? AND revocation_list_id = ? AND kind = 'CRL' AND issuer_key = ? AND issuer_name = ?"
	)
	args := []any{tenant, anchorId, list.ID, list.IssuerKey, list.IssuerName}
	var n int64
	if err = tx.Raw("SELECT count(*) FROM "+crlStageTable+" s WHERE NOT EXISTS (SELECT 1 FROM device_revoked_certificates e WHERE "+
		scopeE+" AND e.serial = s.serial)", args...).Scan(&n).Error; err != nil {
		return 0, 0, err
	}
	newly = int(n)
	if keepNew && newly > 0 {
		if err = KeepNewSerials(tx, tenant, anchorId, list); err != nil {
			return 0, 0, err
		}
	}
	if err = tx.Raw("SELECT count(*) FROM device_revoked_certificates e WHERE "+scopeE+
		" AND NOT EXISTS (SELECT 1 FROM "+crlStageTable+" s WHERE s.serial = e.serial)", args...).Scan(&n).Error; err != nil {
		return 0, 0, err
	}
	removed = int(n)
	if removed > 0 {
		if err = ArchiveCrlSerials(tx, tenant, anchorId, list, true); err != nil {
			return 0, 0, err
		}
	}
	if err = tx.Exec("DELETE FROM device_revoked_certificates WHERE "+scope+
		" AND NOT EXISTS (SELECT 1 FROM "+crlStageTable+" s WHERE s.serial = device_revoked_certificates.serial AND s.reason = device_revoked_certificates.reason)",
		args...).Error; err != nil {
		return 0, 0, err
	}
	insertArgs := append(append([]any{}, args...), args...)
	if err = tx.Exec("INSERT INTO device_revoked_certificates (tenant_id, trust_anchor_id, kind, revocation_list_id, issuer_key, issuer_name, serial, reason, revoked_at, created_at) "+
		"SELECT CAST(? AS varchar(128)), CAST(? AS bigint), 'CRL', CAST(? AS bigint), CAST(? AS varchar(64)), CAST(? AS varchar(64)), s.serial, s.reason, s.revoked_at, CURRENT_TIMESTAMP "+
		"FROM "+crlStageTable+" s WHERE NOT EXISTS (SELECT 1 FROM device_revoked_certificates e WHERE "+scopeE+" AND e.serial = s.serial)",
		insertArgs...).Error; err != nil {
		return 0, 0, err
	}
	return newly, removed, nil
}

// ArchiveCrlSerials preserves serials that the current list is about to lose.
// A changed reason leaves the serial in the current list. A list deletion
// removes every serial. The caller holds the CRL-writer lock.
func ArchiveCrlSerials(tx *gorm.DB, tenant string, anchorId uint, list *DeviceRevocationList, onlyDropped bool) error {
	query := "INSERT INTO device_past_revoked_serials (tenant_id, trust_anchor_id, issuer_key, issuer_name, serial) " +
		"SELECT e.tenant_id, e.trust_anchor_id, e.issuer_key, e.issuer_name, e.serial FROM device_revoked_certificates e " +
		"WHERE e.tenant_id = ? AND e.trust_anchor_id = ? AND e.revocation_list_id = ? AND e.kind = 'CRL' " +
		"AND e.issuer_key = ? AND e.issuer_name = ?"
	if onlyDropped {
		query += " AND NOT EXISTS (SELECT 1 FROM " + crlStageTable + " s WHERE s.serial = e.serial)"
	}
	return tx.Exec(query+" ON CONFLICT DO NOTHING", tenant, anchorId, list.ID, list.IssuerKey, list.IssuerName).Error
}
