// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlRecoverySchema())

type recoveryKeySnapshot struct {
	TenantId           string
	Incarnation, Epoch int64
	BindingHash        []byte
}

const recoveryKeyDDL = `
 tenant_id varchar(128) NOT NULL CHECK (length(btrim(tenant_id)) > 0),
 incarnation bigint NOT NULL CHECK (incarnation > 0),
 epoch bigint NOT NULL CHECK (epoch > 0),
 binding_hash bytea NOT NULL CHECK (octet_length(binding_hash) = 32),`

type recoveryUndoSnapshot struct {
	recoveryKeySnapshot
	Previous, PreviousHash []byte
}

func (recoveryUndoSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_activation_undo (` + recoveryKeyDDL + `
 previous bytea NOT NULL CHECK (octet_length(previous) BETWEEN 1 AND 65536),
 previous_hash bytea NOT NULL CHECK (previous_hash = sha256(previous)),
 PRIMARY KEY (tenant_id)
)`
}

type recoveryAbortSnapshot struct {
	recoveryKeySnapshot
	RequestID     string
	Authorization []byte
}

func (recoveryAbortSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_activation_aborts (` + recoveryKeyDDL + `
 request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
 "authorization" bytea NOT NULL CHECK (octet_length("authorization") BETWEEN 1 AND 65536),
 PRIMARY KEY (tenant_id, incarnation, epoch),
 CONSTRAINT control_abort_request UNIQUE (tenant_id, incarnation, request_id)
)`
}

type recoveryHoldSnapshot struct {
	recoveryKeySnapshot
	ReturnedEpoch *int64
}

func (recoveryHoldSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "device-management".control_delivery_holds (` + recoveryKeyDDL + `
 returned_epoch bigint CHECK (returned_epoch > epoch),
 PRIMARY KEY (tenant_id)
)`
}

func NewControlRecoverySchema() *gormigrate.Migration {
	return ownerMigration("20270410000031", func(tx *gorm.DB) error {
		for _, ddl := range []string{recoveryUndoSnapshot{}.ddl(), recoveryAbortSnapshot{}.ddl(), recoveryHoldSnapshot{}.ddl(),
			`LOCK TABLE "device-management".control_activation_undo, "device-management".control_activation_aborts, "device-management".control_delivery_holds IN SHARE ROW EXCLUSIVE MODE`} {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return CheckControlRecovery(tx)
	})
}

// CheckControlRecovery pins keys, checks, indexes and column shapes on replay
// and before an owner attests to the transaction.
func CheckControlRecovery(tx *gorm.DB) error {
	tx, _, err := writerCatalogPass(tx)
	if err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_activation_undo", "08e833ae0c2571f52d0239c5ac3996527eb604bb737307139502b1d3e11ab2ba"); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_activation_aborts", "b7cd9f79105ac9e2244c0d821134d259f79ad1e102d098b9d2924cadde4a9a4c"); err != nil {
		return err
	}
	if err := checkControlTable(tx, "control_delivery_holds", "5bb68350954023eea98f7145aac313b18685cc092df822285fe662e10e86a184"); err != nil {
		return err
	}
	return nil
}
