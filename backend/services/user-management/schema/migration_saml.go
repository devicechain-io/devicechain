// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewSamlMigration())

// samlProtocolColumn is the protocol a connection speaks. The default is what every existing
// row is, and what a pod of an earlier release, which does not name the column, inserts.
//
// 🔴 THE CHECK IS WHAT MAKES AN EARLIER POD REFUSE A SAML ROW. Such a pod reads only the columns
// it knows, and it starts, completes or continues a sign-in only for a row that is enabled with
// an approved discovery snapshot. Here no SAML row can have any of the three, and no statement
// such a pod runs (enabling it, refreshing its discovery, approving it) can give it one. So a
// SAML connection's own trust lives in tables an earlier pod never reads.
//
// Written out rather than left to AutoMigrate, which on SQLite adds a check by rebuilding the
// table and so deletes every row that refers to it. No tabs: that driver misreads them later.
const samlProtocolColumn = "protocol varchar(16) NOT NULL DEFAULT 'oidc'" +
	" CONSTRAINT chk_iam_idp_connections_protocol CHECK (protocol = 'oidc' OR" +
	" (protocol = 'saml' AND kind = 'tenant' AND enabled = false AND jit_enabled = false" +
	" AND discovery_snapshot IS NULL AND discovery_approved_at IS NULL))"

func addSamlProtocol(tx *gorm.DB) error {
	if tx.Dialector.Name() == "postgres" {
		return tx.Exec(`ALTER TABLE "user-management".iam_idp_connections ADD COLUMN IF NOT EXISTS ` + samlProtocolColumn).Error
	}
	if tx.Migrator().HasColumn("iam_idp_connections", "protocol") {
		return nil
	}
	return tx.Exec("ALTER TABLE iam_idp_connections ADD COLUMN " + samlProtocolColumn).Error
}

// samlServedTenant is the existing row that says a connection serves a tenant. The settings
// hang off that PAIR, declared here as a has-one so the foreign key lands on the new table
// (see idpConnectionTenant.Mappings): a pod of any release that deletes the connection, stops
// it serving the tenant or erases the tenant removes the SAML trust with it.
type samlServedTenant struct {
	ConnectionID uint            `gorm:"primaryKey;autoIncrement:false"`
	TenantId     string          `gorm:"primaryKey;size:128"`
	Settings     *samlConnection `gorm:"foreignKey:ConnectionID,TenantId;references:ConnectionID,TenantId;constraint:OnDelete:CASCADE"`
}

func (samlServedTenant) TableName() string { return "iam_idp_connection_tenants" }

// samlConnection is a SAML connection's own settings. The checks keep an address nobody approved
// from being the one in use, and the switch from being on without one. ConnectionID alone is the key, so a
// connection serves one tenant; the unique pair is what the certificates refer to.
type samlConnection struct {
	ConnectionID      uint   `gorm:"primaryKey;autoIncrement:false;uniqueIndex:idx_iam_saml_connections_pair,priority:1"`
	TenantId          string `gorm:"not null;size:128;uniqueIndex:idx_iam_saml_connections_pair,priority:2"`
	TenantIncarnation uint   `gorm:"not null"`
	CreatedAt         time.Time
	UpdatedAt         time.Time

	SsoURL           string `gorm:"not null;size:2048;default:'';check:chk_iam_saml_connections_sso_url,sso_url = '' OR (sso_url_approved_at IS NOT NULL AND sso_url_approved_by <> '')"`
	SsoURLApprovedAt *time.Time
	SsoURLApprovedBy string `gorm:"not null;size:256;default:''"`
	PendingSsoURL    string `gorm:"not null;size:2048;default:''"`
	// Enabled is the switch of a SAML connection. It is not the one on iam_idp_connections,
	// which samlProtocolColumn holds off for good so that an earlier pod refuses the row.
	Enabled       bool  `gorm:"not null;default:false;check:chk_iam_saml_connections_enabled,NOT enabled OR sso_url <> ''"`
	TrustRevision int64 `gorm:"not null;default:1"`

	Certificates []samlCertificate `gorm:"foreignKey:ConnectionID,TenantId;references:ConnectionID,TenantId;constraint:OnDelete:CASCADE"`
}

func (samlConnection) TableName() string { return "iam_saml_connections" }

// samlCertificate is one signing certificate of the provider. The checks keep "active" out of
// reach of a write that names nobody who confirmed it.
type samlCertificate struct {
	ID           uint      `gorm:"primarykey"`
	ConnectionID uint      `gorm:"not null;uniqueIndex:idx_iam_saml_certificates_fingerprint,priority:1"`
	TenantId     string    `gorm:"not null;size:128;index"`
	Fingerprint  string    `gorm:"not null;size:64;uniqueIndex:idx_iam_saml_certificates_fingerprint,priority:2"`
	KeyDigest    string    `gorm:"not null;size:64"`
	Certificate  string    `gorm:"type:text;not null"`
	NotBefore    time.Time `gorm:"not null"`
	NotAfter     time.Time `gorm:"not null"`
	State        string    `gorm:"not null;size:16;check:chk_iam_saml_certificates_state,(state = 'staged' AND confirmed_at IS NULL AND retired_at IS NULL) OR (state = 'active' AND confirmed_at IS NOT NULL AND confirmed_by <> '' AND retired_at IS NULL) OR (state = 'retired' AND retired_at IS NOT NULL)"`
	StagedAt     time.Time `gorm:"not null"`
	StagedBy     string    `gorm:"not null;size:256"`
	ConfirmedAt  *time.Time
	ConfirmedBy  string `gorm:"not null;size:256;default:''"`
	RetiredAt    *time.Time
	RetiredBy    string `gorm:"not null;size:256;default:''"`
}

func (samlCertificate) TableName() string { return "iam_saml_certificates" }

// NewSamlMigration adds the protocol discriminator and the SAML trust tables. Everything in it
// is additive and re-runnable: an existing connection becomes, and stays, an OpenID Connect one.
func NewSamlMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000101",
		Migrate: func(db *gorm.DB) error {
			tables := func(tx *gorm.DB) error {
				return tx.AutoMigrate(&samlServedTenant{}, &samlConnection{}, &samlCertificate{})
			}
			_, open := db.Statement.ConnPool.(gorm.TxCommitter)
			if db.Dialector.Name() != "postgres" || open {
				if err := addSamlProtocol(db); err != nil {
					return err
				}
				return tables(db)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			// A new column needs the strongest lock, and sign-ins read this table: one statement
			// under it. The foreign key to the other table holds up its writers only.
			if err := rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive,
				[]string{`"user-management".iam_idp_connections`}, addSamlProtocol); err != nil {
				return err
			}
			return rdb.AlterBusyTable(ctx, db, `"user-management".iam_idp_connection_tenants`, tables)
		},
	}
}
