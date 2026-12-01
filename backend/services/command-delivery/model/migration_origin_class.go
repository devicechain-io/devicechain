// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

// Like the migrations beside it, this file imports none of the service's own packages. A
// migration that can reach a live model is a migration whose behaviour changes when that
// model does.
import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewCommandOriginClassSchema adds the ORIGIN CLASS of a command, a batch and a campaign
// element: how the effect arrived at the platform (a person, a rule with a cause, a campaign, an
// agent), derived from the verified token by core/control and written once by the insert (ADR-088
// C1). It is recorded, never enforced.
//
// The column is NULLable with no default, no backfill, no index and no CHECK. NULL is the true
// reading of every row that predates the column and of every row a previous-release pod inserts
// during a rolling upgrade: its insert does not name the column. A default would record a class
// nobody derived, and a validated CHECK would scan commands under an exclusive lock. The live
// models refuse an insert without a valid class (Command.BeforeCreate and its siblings), which is
// what makes "every new row is stamped" hold.
//
// No snapshot struct, by the rule the neighbouring column migrations follow: columns added to an
// EXISTING table are literal, schema-qualified DDL, since AutoMigrate over a whole-row snapshot
// would re-assert every other column. Each statement is individually re-runnable, because
// migrations run with UseTransaction:false and replay from the top after a failure.
func NewCommandOriginClassSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261129120000",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE "command-delivery".commands ADD COLUMN IF NOT EXISTS origin_class varchar(16);`,
				`ALTER TABLE "command-delivery".command_batches ADD COLUMN IF NOT EXISTS origin_class varchar(16);`,
				`ALTER TABLE "command-delivery".campaign_elements ADD COLUMN IF NOT EXISTS origin_class varchar(16);`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE "command-delivery".campaign_elements DROP COLUMN IF EXISTS origin_class;`,
				`ALTER TABLE "command-delivery".command_batches DROP COLUMN IF EXISTS origin_class;`,
				`ALTER TABLE "command-delivery".commands DROP COLUMN IF EXISTS origin_class;`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
