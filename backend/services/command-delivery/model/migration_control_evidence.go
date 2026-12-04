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

// NewCommandControlEvidenceSchema adds the CONTROL-ADMISSION EVIDENCE of a command: what
// device-management's control admission said it WOULD do with the effect at the moment the
// command was enqueued (ADR-088 C3, the recording-only release). Nothing reads either column to
// decide anything: no enqueue is refused and no dispatch is held, delayed or cancelled by them.
//
//	control_would_refuse  ADMITTED, MANUAL_OVER_HOLD, or the refusal code a later release would
//	                      give (CONTROL_HOLD, CONTROL_CLAIM). NULL means NO EVIDENCE, and only
//	                      that: the question was not asked or not answered. The empty string is
//	                      never written, so "judged and admitted" is always told apart from
//	                      "not judged".
//	control_generation    the tenant's claim generation the answer was judged at. NULL exactly
//	                      when control_would_refuse is NULL.
//
// Both are NULLable with no default, no backfill, no index and no CHECK. NULL is the true reading
// of every row that predates the columns and of every row a previous-release pod inserts during a
// rolling upgrade: its insert names neither column. A default would record an answer nobody gave.
// There is no CHECK because a later release adds values, and a pod of this release must keep
// reading rows a newer one wrote.
//
// No snapshot struct, by the rule the neighbouring column migrations follow: columns added to an
// EXISTING table are literal, schema-qualified DDL, since AutoMigrate over a whole-row snapshot
// would re-assert every other column. Each statement is individually re-runnable, because
// migrations run with UseTransaction:false and replay from the top after a failure.
func NewCommandControlEvidenceSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261201120000",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE "command-delivery".commands ADD COLUMN IF NOT EXISTS control_would_refuse varchar(32);`,
				`ALTER TABLE "command-delivery".commands ADD COLUMN IF NOT EXISTS control_generation bigint;`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE "command-delivery".commands DROP COLUMN IF EXISTS control_generation;`,
				`ALTER TABLE "command-delivery".commands DROP COLUMN IF EXISTS control_would_refuse;`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
