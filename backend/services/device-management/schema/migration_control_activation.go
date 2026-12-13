// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlActivationSchema())

// controlActivationStageDDL stages a prepared activation stamp beside the active policy
// projection, in a table of its own. control_admission_policies keeps the shape the previous
// release reads with a whole-row SELECT: adding a column there would change the result type of
// the statement an old pod has already prepared, and that pod stamps the journal rows of a failed
// policy read with SHADOW at revision 0 as though the read had succeeded. A row exists only while
// an epoch is prepared; no rows are seeded. The existing SHADOW and NULL-only constraints and the
// disabled trigger stay in place.
const controlActivationStageDDL = `CREATE TABLE IF NOT EXISTS control_activation_stages (
	tenant_id varchar(128) PRIMARY KEY,
	prepared_epoch bigint NOT NULL,
	prepared_revision bigint NOT NULL,
	CONSTRAINT control_prepared_stamp CHECK (prepared_epoch > 0 AND prepared_revision > 0)
)`

func NewControlActivationSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270219000002",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(controlActivationStageDDL).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("prepared control stamps survive binary rollback")
		},
	}
}
