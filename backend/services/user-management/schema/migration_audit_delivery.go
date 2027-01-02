// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

var _ = MigrationChain.Register(NewAuditDeliveryMigration())

const auditQueueFunctionV1 = `CREATE OR REPLACE FUNCTION "user-management".queue_audit_v1() RETURNS trigger
	LANGUAGE plpgsql AS $$
	BEGIN
		INSERT INTO "user-management".audit_stream_pending (event_id) VALUES (NEW.id);
		RETURN NEW;
	END;
	$$`

// The shared chain installs only the trigger function. Nothing calls it, and
// it needs no tables, until the separate rollout.
// In particular this chain also runs in the provider identity database.
func NewAuditDeliveryMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270710000200",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() == "sqlite" {
				return nil
			}
			return db.Exec(auditQueueFunctionV1).Error
		},
	}
}

// Old purge workers must classify all tables as direct even while empty.
// All markers are constrained to NULL. Only journal IDs survive here.
type auditPendingSnapshot struct {
	EventID    int64     `gorm:"primaryKey;autoIncrement:false"`
	AdmittedAt time.Time `gorm:"type:timestamptz;not null;default:(clock_timestamp())"`
	TenantID   *string   `gorm:"size:128;check:audit_stream_pending_instance,tenant_id IS NULL"`
}

func (auditPendingSnapshot) TableName() string { return "audit_stream_pending" }

type auditStateSnapshot struct {
	Singleton   bool       `gorm:"primaryKey;check:audit_singleton,singleton"`
	StartedAt   *time.Time `gorm:"type:timestamptz"`
	StoppedAt   *time.Time `gorm:"type:timestamptz"`
	Incarnation string     `gorm:"not null"`
	AcceptedAt  *time.Time
	LastFailure *string
	Generation  int64   `gorm:"not null;default:0"`
	BatchIDs    *string `gorm:"type:bigint[]"`
	Sequence    int64   `gorm:"not null;default:0"`
	Attempt     int64   `gorm:"not null;default:0"`
	LeaseUntil  *time.Time
	RetryAt     *time.Time
	Failures    int `gorm:"not null;default:0"`
	// The bound receiver, its settings revision and the revision last tested.
	Destination    *string
	Revision       int64 `gorm:"not null;default:0"`
	TestedRevision *int64
	TenantID       *string `gorm:"size:128;check:audit_stream_state_instance,tenant_id IS NULL"`
}

func (auditStateSnapshot) TableName() string { return "audit_stream_state" }

// Completed intervals are immutable. The current interval lives on the singleton.
type auditCoverageSnapshot struct {
	Generation int64     `gorm:"primaryKey;autoIncrement:false"`
	StartedAt  time.Time `gorm:"not null"`
	StoppedAt  time.Time `gorm:"not null"`
	Reason     string    `gorm:"not null"`
	TenantID   *string   `gorm:"size:128;check:audit_stream_coverage_instance,tenant_id IS NULL"`
}

func (auditCoverageSnapshot) TableName() string { return "audit_stream_coverage" }

// AuditDeliveryTablesV1 is the opt-in portion of the purge drill catalog.
// The ordinary schema dump sees only the dormant function.
func AuditDeliveryTablesV1() []schema.Tabler {
	return []schema.Tabler{&auditPendingSnapshot{}, &auditStateSnapshot{}, &auditCoverageSnapshot{}}
}

// PrepareAuditDelivery runs under the instance preparation lock. The tables
// and initial state commit together. A replay cannot reset an existing batch,
// change the generation or attach a trigger to the journal.
func PrepareAuditDelivery(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`).Error; err != nil {
				return err
			}
		}
		m := tx.Migrator()
		for _, table := range AuditDeliveryTablesV1() {
			if !m.HasTable(table) {
				if err := m.CreateTable(table); err != nil {
					return err
				}
			} else if !m.HasColumn(table, "tenant_id") || !m.HasConstraint(table, table.TableName()+"_instance") {
				return errors.New("audit delivery requires the instance tenant constraint")
			}
		}
		return tx.Exec(`INSERT INTO audit_stream_state (singleton, incarnation) VALUES (true, ?)
			ON CONFLICT (singleton) DO NOTHING`, uuid.NewString()).Error
	})
}
