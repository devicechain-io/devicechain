// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/ledger"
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

// v1.16 writers leave Revision untouched and their UpdatedAt can repeat.
// Bind the opaque token to the stored values as well as the ID and counter.
// The joined tier has its own revision. Only TierID belongs to the tenant.
func (t Tenant) EditRevision() (string, error) {
	t.Tier = nil
	return ledger.Digest(t)
}

func (t TenantTier) EditRevision() (string, error) { return ledger.Digest(t) }

type catalogRow interface {
	EditRevision() (string, error)
	revisionNumber() int64
}

func (t Tenant) revisionNumber() int64     { return t.Revision }
func (t TenantTier) revisionNumber() int64 { return t.Revision }

// Lock by immutable ID, including for legacy writers whose loaded counter may
// already be stale. Select preserves the config serializer and explicit clears.
func updateCatalogRow[T catalogRow](db *gorm.DB, row *T, id uint, revision *int64, columns []string, expected *string) error {
	if len(columns) == 0 && expected == nil {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var current T
		q := tx.Model(row).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id)
		if expected == nil {
			q = q.Select("revision")
		}
		err := q.Take(&current).Error
		// A row that is gone is a miss (NOT_FOUND), with or without an expected revision;
		// a CONFLICT is a row that is still there but moved, or was replaced under the
		// same token (a different id, so the revision cannot match).
		if err != nil {
			return err
		}
		if expected != nil {
			actual, err := current.EditRevision()
			if err != nil {
				return err
			}
			if *expected != actual {
				return ErrCatalogConflict
			}
		}
		if len(columns) == 0 {
			return nil
		}
		*revision = current.revisionNumber() + 1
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
