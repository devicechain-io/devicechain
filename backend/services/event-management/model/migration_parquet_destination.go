// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/secrets"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type parquetDestinationSnapshot struct {
	TenantId         string    `gorm:"primaryKey;type:varchar(128)"`
	Incarnation      time.Time `gorm:"not null"`
	DestinationID    string    `gorm:"not null"`
	Endpoint         string    `gorm:"not null"`
	Region           string    `gorm:"not null"`
	Bucket           string    `gorm:"not null"`
	Prefix           string    `gorm:"not null"`
	Generation       int64     `gorm:"not null"`
	CredentialRef    string    `gorm:"not null"`
	ProbedGeneration int64     `gorm:"not null"`
	ProbedAt         *time.Time
}

func (parquetDestinationSnapshot) TableName(n schema.Namer) string {
	return n.TableName("parquet_destinations")
}

func NewParquetDestinationSchema() *gormigrate.Migration {
	m := secrets.NewSecretStoreSchemaAt("20270622000403")
	createSecrets := m.Migrate
	m.Migrate = func(db *gorm.DB) error {
		if err := createSecrets(db); err != nil {
			return err
		}
		return createMissingTables(db, &parquetDestinationSnapshot{})
	}
	m.Rollback = nil
	return m
}

var _ = MigrationChain.Register(NewParquetDestinationSchema())
