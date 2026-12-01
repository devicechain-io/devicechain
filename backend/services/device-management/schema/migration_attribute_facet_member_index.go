// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// The facet value index this migration retires and the one it builds in its place.
const (
	FacetValueIndex  = "ix_entity_attributes_facet_value"
	FacetMemberIndex = "ix_entity_attributes_facet_member"
)

// sqlstateProgramLimitExceeded is what a btree build answers when one entry is over the
// per-entry size limit ("index row size exceeds btree version 4 maximum").
const sqlstateProgramLimitExceeded = "54000"

// NewAttributeFacetMemberIndexSchema replaces the facet value index, (tenant_id, entity_type,
// scope, attr_key, value), with the same index ending in entity_id, so one facet value's members
// are read in id order and can be range-scanned from a cursor.
//
// The intent seam's page (configurationKeyState) is a keyset page over devices.id, and its
// membership is a correlated semi-join on entity_attributes per selector leaf. Bounding devices
// alone left that semi-join reading every member of the facet value and sorting them on every
// page, because PostgreSQL carries no inequality across an equi-join and the old index had no
// entity_id to bound: on the 500,000-device acceptance fixture a page of 1,000 read 100,000 facet
// entries, and its slowest page sat at the 500 ms budget. The page now carries its cursor into
// every leaf (ea.entity_id > cursor, see intentseam.membersAfterPredicate), which this index turns
// into an index range: the same page reads about 1,000 entries.
//
// The new index is a strict superset of the old: the same leading columns and the same partial
// predicate, so every plan the old index served it serves, including the statements old pods
// keep issuing during a rolling upgrade. Keeping both would add an index to the busiest write
// table in the area for no read, so the old one is dropped once the new one exists, and only then.
//
// 🔴 A btree entry has a size limit (about a third of a page, after compression), and this entry
// is the old one plus eight bytes. A live value whose old entry was within those bytes of the
// limit fails this build (SQLSTATE 54000), and a migration that failed would stop the area from
// starting on every replay. So that one failure is logged and the old index kept: pages on that
// instance read their whole target as before, and every answer is the same. Any other failure is
// returned.
//
// 🔴 NO SNAPSHOT STRUCT, by this area's convention for index-only migrations (see
// NewListOrderIndexesSchema and NewAttributeDeletedEntityIndexSchema): the DDL names every column
// literally and IS the snapshot. Re-runnable (IF NOT EXISTS / IF EXISTS; migrations run with
// UseTransaction:false and replay from the top) and not CONCURRENTLY, for the reason
// NewListOrderIndexesSchema gives. Unlike NewAttributeDeletedEntityIndexSchema's tombstone-only
// index, this build writes an entry per live attribute row while it holds entity_attributes'
// write lock (reads continue), so attribute writes pause for the build; the before-upgrade notes
// say so.
//
// It changes no result: an index is an access path and nothing else.
func NewAttributeFacetMemberIndexSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270106120000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			err := tx.Exec(`CREATE INDEX IF NOT EXISTS ` + FacetMemberIndex + ` ` +
				`ON "device-management".entity_attributes (tenant_id, entity_type, scope, attr_key, value, entity_id) ` +
				`WHERE deleted_at IS NULL;`).Error
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == sqlstateProgramLimitExceeded {
				log.Warn().Str("index", FacetMemberIndex).Str("kept", FacetValueIndex).Str("detail", pg.Message).
					Msg("a stored attribute value is too large for the facet member index; keeping the facet value index, and intent seam pages read their whole target")
				return nil
			}
			if err != nil {
				return err
			}
			return tx.Exec(`DROP INDEX IF EXISTS "device-management".` + FacetValueIndex + `;`).Error
		},
		// Restores the old index before dropping the new one, so selector reads always have one.
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			if err := tx.Exec(`CREATE INDEX IF NOT EXISTS ` + FacetValueIndex + ` ` +
				`ON "device-management".entity_attributes (tenant_id, entity_type, scope, attr_key, value) ` +
				`WHERE deleted_at IS NULL;`).Error; err != nil {
				return err
			}
			return tx.Exec(`DROP INDEX IF EXISTS "device-management".` + FacetMemberIndex + `;`).Error
		},
	}
}
