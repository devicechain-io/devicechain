// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDesiredPublishObligationsSchema())

type desiredPublishObligationSnapshot struct {
	TenantId, Route, AttemptID, BootID, DeviceToken, Digest string
	PlacementGroup, PlacementEpoch, ErasureEpoch, Revision  int64
	Cleared                                                 bool
}

const desiredObligationTable = `"device-management".desired_publish_obligations`

func (desiredPublishObligationSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS ` + desiredObligationTable + ` (
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 route varchar(64) NOT NULL CHECK (route = 'DESIRED_CONFIGURATION'),
 attempt_id varchar(128) NOT NULL CHECK (length(btrim(attempt_id)) > 0),
 boot_id varchar(128) NOT NULL CHECK (length(btrim(boot_id)) > 0),
 placement_group bigint NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
 device_token varchar(128) NOT NULL CHECK (length(btrim(device_token)) > 0),
 revision bigint NOT NULL CHECK (revision > 0),
 digest varchar(71) NOT NULL CHECK (digest ~ '^sha256:[0-9a-f]{64}$'),
 cleared boolean NOT NULL DEFAULT false,
 PRIMARY KEY (tenant_id, route, attempt_id)
)`
}

// NewDesiredPublishObligationsSchema gives the tenant sweep a direct table whose
// unresolved rows veto erasure. Ordinary installations leave the table empty.
func NewDesiredPublishObligationsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270420000301",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			if err := db.Exec(desiredPublishObligationSnapshot{}.ddl()).Error; err != nil {
				return err
			}
			return rdb.AlterBusyTable(db.Statement.Context, db, desiredObligationTable, func(tx *gorm.DB) error {
				if err := tx.Exec(`CREATE OR REPLACE FUNCTION "device-management".dc_refuse_pending_desired_delete()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'pending configuration publish obligation blocks tenant erasure' USING ERRCODE = 'check_violation';
END;
$$`).Error; err != nil {
					return err
				}
				return tx.Exec(`CREATE OR REPLACE TRIGGER dc_refuse_pending_desired_delete
BEFORE DELETE ON ` + desiredObligationTable + ` FOR EACH ROW WHEN (NOT OLD.cleared)
EXECUTE FUNCTION "device-management".dc_refuse_pending_desired_delete()`).Error
			})
		},
		Rollback: func(*gorm.DB) error { return errors.New("configuration publish obligations must survive rollback") },
	}
}
