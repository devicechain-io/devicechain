// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"fmt"

	"github.com/devicechain-io/dc-microservice/conflict"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only conditional catalog mutations use this wire code for an edit conflict.
// Keep it distinct from a uniqueness violation inside the service.
type catalogConflict struct{}

func (catalogConflict) Error() string { return "the catalog changed while you were editing" }
func (catalogConflict) Extensions() map[string]any {
	return map[string]any{"code": conflict.Code}
}

var ErrCatalogConflict error = catalogConflict{}

// A token can be reused after deletion. Bind the opaque revision to the row.
func editRevision(id uint, revision int64) string { return fmt.Sprintf("%d:%d", id, revision) }

func (t *Tenant) EditRevision() string     { return editRevision(t.ID, t.Revision) }
func (t *TenantTier) EditRevision() string { return editRevision(t.ID, t.Revision) }

// Lock by immutable ID, including for legacy writers whose loaded counter may
// already be stale. Select preserves the config serializer and explicit clears.
func updateCatalogRow(db *gorm.DB, row any, id uint, revision *int64, columns []string, expected *string) error {
	if len(columns) == 0 && expected == nil {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var current struct{ Revision int64 }
		err := tx.Model(row).Select("revision").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", id).Take(&current).Error
		// A row that is gone is a miss (NOT_FOUND), with or without an expected revision;
		// a CONFLICT is a row that is still there but moved, or was replaced under the
		// same token (a different id, so the revision cannot match).
		if err != nil {
			return err
		}
		if expected != nil && *expected != editRevision(id, current.Revision) {
			return ErrCatalogConflict
		}
		if len(columns) == 0 {
			return nil
		}
		*revision = current.Revision + 1
		result := tx.Model(row).Select(append(columns, "revision")).Updates(row)
		if result.Error == nil && result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return result.Error
	})
}

// Map-based writes (including service settings and lifecycle changes) advance
// the database counter in the same statement as the change.
func updateCatalogFields(tx *gorm.DB, row any, fields map[string]any) error {
	fields["revision"] = gorm.Expr("revision + 1")
	return tx.Model(row).Updates(fields).Error
}
