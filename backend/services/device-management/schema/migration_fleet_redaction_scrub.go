// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetRedactionScrubSchema())

// fleetRedactionScrubFunctionSQL clears a line's claim verdict in the same row
// write that redacts it. A previous-release eraser sets redacted_at without
// knowing claim_verdict, and every later scan skips a redacted row, so nothing
// else would ever clear it.
const fleetRedactionScrubFunctionSQL = `CREATE OR REPLACE FUNCTION "device-management".dc_fleet_line_redaction_scrub() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  NEW.claim_verdict := NULL;
  RETURN NEW;
END
$$;`

// The WHEN clause keeps the trigger off every ordinary line write: it runs
// only for a redacted row that still carries a verdict, whichever release wrote it.
const fleetRedactionScrubTriggerSQL = `DROP TRIGGER IF EXISTS dc_fleet_line_redaction_scrub ON "device-management".fleet_operation_lines;
CREATE TRIGGER dc_fleet_line_redaction_scrub BEFORE UPDATE ON "device-management".fleet_operation_lines
FOR EACH ROW WHEN (NEW.redacted_at IS NOT NULL AND NEW.claim_verdict IS NOT NULL)
EXECUTE FUNCTION "device-management".dc_fleet_line_redaction_scrub();`

// fleetRedactionScrubRowsSQL clears what an older eraser left before the trigger existed.
const fleetRedactionScrubRowsSQL = `UPDATE "device-management".fleet_operation_lines SET claim_verdict = NULL
WHERE redacted_at IS NOT NULL AND claim_verdict IS NOT NULL;`

// NewFleetRedactionScrubSchema installs the redaction trigger, then scrubs the
// rows redacted before it. Re-runnable: CREATE OR REPLACE FUNCTION, DROP
// TRIGGER IF EXISTS before CREATE TRIGGER, and the scrub touches only rows it
// has not cleared yet. Trigger first, so no redaction can land between the
// scrub and the trigger. No snapshot struct: every statement names its table
// and columns literally.
func NewFleetRedactionScrubSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270311000004",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			for _, statement := range []string{fleetRedactionScrubFunctionSQL, fleetRedactionScrubTriggerSQL, fleetRedactionScrubRowsSQL} {
				if err := db.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the redaction scrub cannot be removed while an older release may still erase lines")
		},
	}
}
