// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// attributeOriginSnapshot is this migration's own snapshot of ONLY the columns it adds to
// entity_attribute_generations. Never substitute the live AttributeGeneration: the migration adds
// these three columns and nothing else, whatever the live model later grows.
type attributeOriginSnapshot struct {
	OriginClass      sql.NullString `gorm:"size:16"`
	OriginWriter     sql.NullString `gorm:"type:text"`
	OriginGeneration sql.NullInt64
}

func (attributeOriginSnapshot) TableName() string { return "entity_attribute_generations" }

// NewAttributeOriginSchema records, on a device SHARED attribute's generation head, the ORIGIN of
// the write that set the head (ADR-088 C1): its class (core/control), a writer reference, and the
// generation the stamp was written for.
//
// All three are NULLable with no default and no backfill. NULL is the true reading of every head
// that predates the columns and of every head a previous-release pod inserts during a rolling
// upgrade.
//
// 🔴 origin_generation IS WHAT KEEPS AN OLD POD'S BUMP FROM INHERITING A CLASS. A v1.10 pod's
// bump is an upsert whose conflict arm sets generation and updated_at only, so it leaves a newer
// pod's class in place on a head it has just moved. A head's stamp is therefore valid only while
// origin_generation = generation (AttributeGeneration.Origin), and a stale one reads unrecorded.
//
// It does not touch entity_attributes, so the frozen writer-protocol function body and its
// activation hash are unchanged. Each column is added on its own and only when absent, so the
// migration is re-runnable after a partial first pass (migrations run with UseTransaction:false).
func NewAttributeOriginSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270104120000",
		Migrate: func(tx *gorm.DB) error {
			for _, field := range []string{"OriginClass", "OriginWriter", "OriginGeneration"} {
				if tx.Migrator().HasColumn(&attributeOriginSnapshot{}, field) {
					continue
				}
				if err := tx.Migrator().AddColumn(&attributeOriginSnapshot{}, field); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the attribute origin columns cannot be rolled back during a rolling upgrade")
		},
	}
}
