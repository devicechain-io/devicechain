// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

type gatewayBindingSnapshot struct {
	TenantId        string `gorm:"primaryKey;size:128"`
	DeviceToken     string `gorm:"primaryKey;size:128"`
	DeviceId        uint   `gorm:"not null"`
	Generation      int64  `gorm:"not null"`
	BoundGeneration int64
	GatewayId       uint
	Confirmed       bool
	SessionId       string
	AssignmentId    string
	ExpiresAt       time.Time

	PreviousSessionId    string
	PreviousAssignmentId string
	PreviousExpiresAt    time.Time
}

func (gatewayBindingSnapshot) TableName() string { return "gateway_bindings" }

// The old writer only changes devices.gateway_id. Advance even on clear, in
// the same transaction. Never reset an existing generation on migration replay.
const rotateGateway = `INSERT INTO gateway_bindings (tenant_id, device_token, device_id, generation)
 VALUES (NEW.tenant_id, NEW.token, NEW.id, 1)
 ON CONFLICT (tenant_id, device_token) DO UPDATE SET generation = gateway_bindings.generation + 1, device_id = NEW.id,
 previous_session_id = NULL, previous_assignment_id = NULL, previous_expires_at = NULL;`

const forgetGateway = `DELETE FROM gateway_bindings WHERE tenant_id = OLD.tenant_id AND device_id = OLD.id AND device_token = OLD.token;`

var GatewayBindingsSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000001",
	Migrate: func(db *gorm.DB) error {
		if err := db.AutoMigrate(&gatewayBindingSnapshot{}); err != nil {
			return err
		}
		if db.Dialector.Name() == "sqlite" {
			return db.Exec(`CREATE TRIGGER IF NOT EXISTS create_gateway AFTER INSERT ON devices
 WHEN NEW.gateway_id IS NOT NULL BEGIN ` + rotateGateway + ` END;
 CREATE TRIGGER IF NOT EXISTS rotate_gateway AFTER UPDATE OF gateway_id ON devices
 WHEN OLD.gateway_id IS NOT NEW.gateway_id BEGIN ` + rotateGateway + ` END;
 CREATE TRIGGER IF NOT EXISTS forget_gateway AFTER DELETE ON devices BEGIN ` + forgetGateway + ` END;`).Error
		}
		return rdb.AlterBusyTable(db.Statement.Context, db, `"device-management".devices`, func(tx *gorm.DB) error {
			return tx.Exec(`CREATE OR REPLACE FUNCTION "device-management".rotate_gateway() RETURNS trigger
 LANGUAGE plpgsql SET search_path = pg_catalog, "device-management" AS $$
 BEGIN
   IF TG_OP = 'DELETE' THEN
     ` + forgetGateway + `
   ELSIF OLD.gateway_id IS DISTINCT FROM NEW.gateway_id THEN
     ` + rotateGateway + `
   END IF;
   RETURN NULL;
 END;
 $$;
 CREATE OR REPLACE TRIGGER rotate_gateway AFTER INSERT OR UPDATE OF gateway_id OR DELETE ON "device-management".devices
 FOR EACH ROW EXECUTE FUNCTION "device-management".rotate_gateway();`).Error
		})
	},
})
