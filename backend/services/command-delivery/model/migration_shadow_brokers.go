// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewShadowBrokersSchema())

type shadowBrokerSnapshot struct {
	BootID, Generation string
	TenantID           *string `gorm:"size:128;check:tenant_id IS NULL"`
}

func (shadowBrokerSnapshot) TableName() string { return "command_shadow_brokers" }

// Retain the evidence by process key. A cascading FK would also make
// every legacy shutdown take a lock on this table. Only a registration
// which just inserted both parents can add a pin, never a later census.
func (shadowBrokerSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".command_shadow_brokers (
 boot_id text PRIMARY KEY,
 generation text NOT NULL CHECK (generation <> ''),
 tenant_id varchar(128) CHECK (tenant_id IS NULL)
);
CREATE OR REPLACE FUNCTION "command-delivery".dc_pin_brokers() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
 IF TG_OP <> 'INSERT' THEN
  RAISE EXCEPTION 'immutable broker generation';
 END IF;
 IF NOT EXISTS (SELECT FROM "command-delivery".command_shadow_boots b
 JOIN "command-delivery".command_shadow_publishers p USING (boot_id, pod_uid)
 WHERE b.boot_id = NEW.boot_id AND b.xmin = pg_current_xact_id()::xid AND p.xmin = pg_current_xact_id()::xid) THEN
  RAISE EXCEPTION 'broker generation requires fresh registration';
 END IF;
 RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER dc_pin_brokers BEFORE INSERT OR UPDATE OR DELETE ON "command-delivery".command_shadow_brokers
 FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_pin_brokers();
CREATE OR REPLACE TRIGGER dc_keep_brokers BEFORE TRUNCATE ON "command-delivery".command_shadow_brokers
 FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_pin_brokers()`
}

func NewShadowBrokersSchema() *gormigrate.Migration {
	return commandMigrationV20("20270417000001", func(tx *gorm.DB) error {
		if err := tx.Exec(shadowBrokerSnapshot{}.ddl()).Error; err != nil {
			return err
		}
		return checkControlTable(tx, "command_shadow_brokers", "15e76d9653dc1d626db7e4adb26901b5573c0f23f68fd6ac8b4c9da57f572564")
	})
}
