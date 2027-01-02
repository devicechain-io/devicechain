// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDiagnosticsSchema())

// Frozen storage shapes. Device and credential IDs are historical identities.
// Old pods may delete either while the new rows still own cleanup work.
type diagnosticRequest struct {
	TenantId         string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch      time.Time `gorm:"not null"`
	DeviceID         uint      `gorm:"not null"`
	UnitGeneration   uint      `gorm:"not null"`
	RequestID        string    `gorm:"primaryKey;not null;size:128"`
	RetryID          string    `gorm:"not null;size:128"`
	Kind             string    `gorm:"not null;size:32"`
	Status           string    `gorm:"not null;size:32"`
	CreatedAt        time.Time `gorm:"not null"`
	ExpiresAt        time.Time `gorm:"not null"`
	RequestedBy      *string   `gorm:"size:320"`
	CommandToken     *string   `gorm:"size:128;check:chk_diagnostic_request,command_token <> ''"`
	SHA256           *string   `gorm:"column:sha256;size:64"`
	CurrentAttemptID *string   `gorm:"size:128"`
	CommandID        *uint
	SizeBytes        *int64
	AcceptedAt       *time.Time
}

type diagnosticAttempt struct {
	TenantId       string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch    time.Time `gorm:"not null"`
	DeviceID       uint      `gorm:"not null"`
	UnitGeneration uint      `gorm:"not null"`
	AttemptID      string    `gorm:"primaryKey;not null;size:128"`
	RequestID      string    `gorm:"not null;size:128"`
	CredentialID   uint      `gorm:"not null"`
	CreatedAt      time.Time `gorm:"not null"`
	ObjectRef      string    `gorm:"not null;type:text"`
	SecretName     string    `gorm:"not null;size:256"`
	ChargedBytes   int64     `gorm:"not null;check:chk_diagnostic_attempt,charged_bytes >= 0"`
	LeaseUntil     *time.Time
}

type diagnosticQuota struct {
	TenantId     string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch  time.Time `gorm:"not null"`
	ChargedFiles int64     `gorm:"not null;check:chk_diagnostic_quota,charged_files >= 0 AND charged_bytes >= 0"`
	ChargedBytes int64     `gorm:"not null"`
}

func (diagnosticQuota) TableName() string { return "diagnostic_quotas" }

type diagnosticConsent struct {
	TenantId       string    `gorm:"primaryKey;not null;size:128"`
	DeviceID       uint      `gorm:"primaryKey;autoIncrement:false;not null"`
	TenantEpoch    time.Time `gorm:"not null"`
	UnitGeneration uint      `gorm:"not null"`
	Enabled        bool      `gorm:"not null"`
}

type diagnosticDeletion struct {
	TenantId      string    `gorm:"primaryKey;not null;size:128"`
	TenantEpoch   time.Time `gorm:"not null"`
	AttemptID     string    `gorm:"primaryKey;not null;size:128"`
	ObjectRef     string    `gorm:"not null;type:text"`
	ChargedBytes  int64     `gorm:"not null;check:chk_diagnostic_deletion,charged_bytes >= 0"`
	NextAttemptAt time.Time `gorm:"not null"`
	LeaseUntil    *time.Time
}

// NewDiagnosticsSchema only creates new tables. Replay each index separately
// because the migration ledger can lag any committed DDL statement.
func NewDiagnosticsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270710000001",
		Migrate: func(tx *gorm.DB) error {
			for _, table := range []any{&diagnosticRequest{}, &diagnosticAttempt{}, &diagnosticQuota{}, &diagnosticDeletion{}, &diagnosticConsent{}} {
				if !tx.Migrator().HasTable(table) {
					if err := tx.Migrator().CreateTable(table); err != nil {
						return err
					}
				}
			}
			for _, stmt := range []string{
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_diagnostic_retry ON diagnostic_requests (tenant_id,tenant_epoch,device_id,unit_generation,retry_id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_diagnostic_command ON diagnostic_requests (tenant_id,command_token)`,
				`CREATE INDEX IF NOT EXISTS ix_diagnostic_accepted ON diagnostic_requests (tenant_id,device_id,accepted_at)`,
				`CREATE INDEX IF NOT EXISTS ix_diagnostic_expiry ON diagnostic_requests (tenant_id,expires_at)`,
				`CREATE INDEX IF NOT EXISTS ix_diagnostic_request ON diagnostic_attempts (tenant_id,request_id)`,
				`CREATE INDEX IF NOT EXISTS ix_diagnostic_lease ON diagnostic_attempts (tenant_id,lease_until)`,
				`CREATE INDEX IF NOT EXISTS ix_diagnostic_deletion_due ON diagnostic_deletions (tenant_id,next_attempt_at)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"diagnostic_consents", "diagnostic_deletions", "diagnostic_quotas", "diagnostic_attempts", "diagnostic_requests"})
		},
	}
}
