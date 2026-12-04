// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newControlJournalRetention())

func newControlJournalRetention() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270112161201",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE commands ADD COLUMN IF NOT EXISTS control_writer text`,
				`ALTER TABLE commands ADD COLUMN IF NOT EXISTS control_kind text`,
				`ALTER TABLE control_admission_journal ADD COLUMN IF NOT EXISTS inserted_at timestamptz DEFAULT now()`,
				`ALTER TABLE control_admission_journal ADD COLUMN IF NOT EXISTS policy_revision_source text`,
				`ALTER TABLE control_admission_journal ADD COLUMN IF NOT EXISTS related_effect_id text`,
				`CREATE INDEX IF NOT EXISTS control_admission_journal_inserted_at_idx ON control_admission_journal (inserted_at)`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
