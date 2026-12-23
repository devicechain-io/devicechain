// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewCommandUnitSchema())

type commandUnitSnapshot struct {
	TenantId                        string
	CommandID                       uint
	UnitGeneration                  sql.NullInt64
	ClosureReason, ClosingOperation sql.NullString
	ScopeAnchors                    []string
}

// A parent FK or trigger would lock out command writers during installation.
// Leave the row descriptor and cached whole-row reads of old pods untouched.
func (commandUnitSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "command-delivery".command_units (
 tenant_id varchar(128) NOT NULL,
 command_id bigint NOT NULL,
 unit_generation bigint CHECK (unit_generation >= 0),
 closure_reason varchar(32),
 closing_operation varchar(36),
 scope_anchors text[],
 PRIMARY KEY (tenant_id, command_id)
)`
}

func NewCommandUnitSchema() *gormigrate.Migration {
	return commandMigrationV20("20270417000002", func(tx *gorm.DB) error {
		if err := tx.Exec(commandUnitSnapshot{}.ddl()).Error; err != nil {
			return err
		}
		return checkControlTable(tx, "command_units", "a37c314872ba08a1af9d49aba4ff43323c6551b8740d7b5bfd1035c991212985")
	})
}
