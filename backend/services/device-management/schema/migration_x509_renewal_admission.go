// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Snapshot of the selector columns added to the existing retirement queue.
// All are nullable so older writers can still insert their original row shape.
type pendingCertificateRetirementKick struct {
	CredentialId *uint64
	ServerId     *string
	ConnectionId *uint64
}

type renewalAdmissionCredential struct {
	Enabled                   bool
	CertificateRenewalPending bool
}

// NewX509RenewalAdmissionSchema appends scoped retirement and admission cleanup.
func NewX509RenewalAdmissionSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270108090247",
		Migrate: func(tx *gorm.DB) error {
			tx = tx.WithContext(core.WithSystemContext(tx.Statement.Context))
			if tx.Dialector.Name() == "postgres" {
				if err := verifyOriginalRenewalSchema(tx); err != nil {
					return err
				}
			}
			snapshot := &pendingCertificateRetirementKick{}
			for _, field := range []string{"CredentialId", "ServerId", "ConnectionId"} {
				if !tx.Migrator().HasColumn(snapshot, field) {
					if err := tx.Migrator().AddColumn(snapshot, field); err != nil {
						return err
					}
				}
			}
			// A database that already ran the original migration may have pending pins
			// staged by a pre-release callout. Keep those pins disabled for v1.11.
			return tx.Model(&renewalAdmissionCredential{}).Table(tx.NamingStrategy.TableName("DeviceCredential")).
				Where("certificate_renewal_pending AND enabled").UpdateColumn("enabled", false).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("certificate admission state cannot be rolled back during a rolling upgrade")
		},
	}
}
