// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewPolicyScopeSyncSchema())

// policyScopeSyncPolicy freezes the columns this migration reconciles.
type policyScopeSyncPolicy struct {
	DeviceTypeToken   sql.NullString
	DeviceTypeTokenV2 sql.NullString
}

func (policyScopeSyncPolicy) TableName() string {
	return `"notification-management".notification_policies`
}

var policyScopeSyncTable = (policyScopeSyncPolicy{}).TableName()

const policyScopeSyncFunction = `CREATE OR REPLACE FUNCTION "notification-management".sync_policy_device_type_token() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.device_type_token IS NULL THEN
            NEW.device_type_token := NEW.device_type_token_v2;
        ELSIF NEW.device_type_token_v2 IS NULL THEN
            NEW.device_type_token_v2 := NEW.device_type_token;
        ELSIF NEW.device_type_token IS DISTINCT FROM NEW.device_type_token_v2 THEN
            RAISE EXCEPTION 'conflicting device_type_token columns';
        END IF;
    ELSIF NEW.device_type_token IS DISTINCT FROM OLD.device_type_token THEN
        IF NEW.device_type_token_v2 IS DISTINCT FROM OLD.device_type_token_v2
            AND NEW.device_type_token_v2 IS DISTINCT FROM NEW.device_type_token THEN
            RAISE EXCEPTION 'conflicting device_type_token columns';
        END IF;
        NEW.device_type_token_v2 := NEW.device_type_token;
    ELSIF NEW.device_type_token_v2 IS DISTINCT FROM OLD.device_type_token_v2 THEN
        NEW.device_type_token := NEW.device_type_token_v2;
    END IF;
    RETURN NEW;
END;
$$;`

var policyScopeSyncTrigger = `CREATE OR REPLACE TRIGGER sync_policy_device_type_token BEFORE INSERT OR UPDATE OF device_type_token, device_type_token_v2
ON ` + policyScopeSyncTable + ` FOR EACH ROW EXECUTE FUNCTION "notification-management".sync_policy_device_type_token();`

// policyScopeSyncIndex serves the deprecated deviceTypeToken search filter from the column it
// now reads. The legacy column keeps its own index for the older release's readers. Partial:
// an equality filter never matches NULL, and almost every policy has no scope.
var policyScopeSyncIndex = `CREATE INDEX IF NOT EXISTS ix_notification_policies_device_type_token_v2 ON ` +
	policyScopeSyncTable + ` (device_type_token_v2) WHERE device_type_token_v2 IS NOT NULL`

var policyScopeSyncBackfill = `UPDATE ` + policyScopeSyncTable + ` SET device_type_token_v2 = device_type_token
WHERE device_type_token IS DISTINCT FROM device_type_token_v2`

// NewPolicyScopeSyncSchema installs the mirror before reconciling existing rows.
// The trigger changes NEW in the writing transaction, so both releases see the
// same committed value. UPDATE detects changes on either side, including NULL clears.
// Replaying old-to-new reconciliation only touches rows that still differ.
func NewPolicyScopeSyncSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261210120000",
		Migrate: func(db *gorm.DB) error {
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL lock_timeout = '5s'`).Error; err != nil {
					return err
				}
				if err := tx.Exec(policyScopeSyncFunction).Error; err != nil {
					return err
				}
				if err := tx.Exec(policyScopeSyncTrigger).Error; err != nil {
					return err
				}
				return tx.Exec(policyScopeSyncIndex).Error
			}); err != nil {
				return err
			}
			return db.Exec(policyScopeSyncBackfill).Error
		},
	}
}
