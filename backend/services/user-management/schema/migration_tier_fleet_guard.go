// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ = MigrationChain.Register(NewTierFleetGuardMigration())

type tierFleetGuardSnapshot struct {
	Config   *string
	Revision int64
}

func (tierFleetGuardSnapshot) TableName() string { return "iam_tenant_tiers" }

// v1.16 Save includes the config it read, even for a rename. It cannot
// advance revision. Every live v1.17 config replacement (including a clear)
// advances it in the same UPDATE through iam.updateCatalogRow. The only
// revision-free config UPDATE, the rate-key rename migration, runs before
// this one and never touches the five keys.
//
// Take the five v1.17 keys exclusively from the locked row for legacy
// writes. Removing them from the incoming object first also protects a
// clear from a stale copy. Other settings remain writable by either version.
// An empty or JSON-null config on either side reads as no settings, so a
// legacy save over a row stored as an empty string cannot fail on the cast.
func NewTierFleetGuardMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270314120000",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() == "sqlite" {
				return nil
			}
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(`CREATE OR REPLACE FUNCTION preserve_tier_fleet_limits() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    fleet CONSTANT text[] := ARRAY[
        'fleetTargetsPerOperation', 'fleetUnpostedLines', 'fleetEvidenceOpenLines',
        'fleetRetainedLines', 'fleetAttemptsPerSecond'
    ];
    incoming jsonb := COALESCE(NULLIF(NULLIF(btrim(NEW.config), '')::jsonb, 'null'), '{}');
    retained jsonb;
BEGIN
    IF jsonb_typeof(incoming) <> 'object' THEN
        RAISE EXCEPTION 'expected a tier config object';
    END IF;
    SELECT jsonb_object_agg(key, value) INTO retained
    FROM jsonb_each(NULLIF(NULLIF(btrim(OLD.config), '')::jsonb, 'null'))
    WHERE key = ANY(fleet);
    IF retained IS NOT NULL OR jsonb_exists_any(incoming, fleet) THEN
        NEW.config := NULLIF((incoming - fleet) || COALESCE(retained, '{}'), '{}')::text;
    END IF;
    RETURN NEW;
END;
$$`).Error; err != nil {
					return err
				}
				return tx.Exec(`CREATE OR REPLACE TRIGGER preserve_tier_fleet_limits
BEFORE UPDATE OF config ON ? FOR EACH ROW
WHEN (NEW.revision = OLD.revision AND NEW.config IS DISTINCT FROM OLD.config)
EXECUTE FUNCTION preserve_tier_fleet_limits()`, clause.Table{Name: tierFleetGuardSnapshot{}.TableName()}).Error
			})
		},
	}
}
