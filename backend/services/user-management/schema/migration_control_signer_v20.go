// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlSignerV20())

type controlSignerV20Snapshot struct {
	KeyID     string `gorm:"primaryKey;size:64;check:control_signer_kid_length,length(key_id) = 64"`
	PublicKey []byte `gorm:"not null;check:control_signer_public_length,length(public_key) = 32"`
	Active    bool   `gorm:"not null;uniqueIndex:ux_control_signer_active,where:active"`
	// Always NULL. A v1.18 pod refuses every tenant purge while the catalog has a table it
	// cannot classify, even an empty one. With a tenant column it classifies this one, and
	// its purge matches no row.
	TenantID *string `gorm:"size:128;check:control_signer_instance_scope,tenant_id IS NULL"`
}

func (controlSignerV20Snapshot) TableName() string { return "iam_control_activation_signing_keys" }

// Public keys are permanent because an owner can still have a release signed
// with one after UM's local evidence is gone. Only the active flag is mutable.
//
// Never insert a row here or at startup. The first activation creates the first key, once no
// older user-management pod runs.
func NewControlSignerV20() *gormigrate.Migration {
	migration := journalMigrationV20("20270405000140", installControlSignerV20)
	bounded := migration.Migrate
	migration.Migrate = func(db *gorm.DB) error {
		// Unlike the journal tables, the signer's unit tests use this one on SQLite.
		if db.Dialector.Name() == "sqlite" {
			return db.Transaction(installControlSignerV20)
		}
		return bounded(db)
	}
	migration.Rollback = func(*gorm.DB) error { return errors.New("activation verification keys survive binary rollback") }
	return migration
}

func installControlSignerV20(tx *gorm.DB) error {
	if err := tx.AutoMigrate(&controlSignerV20Snapshot{}); err != nil {
		return err
	}
	switch tx.Dialector.Name() {
	case "postgres":
		if err := tx.Exec(`CREATE OR REPLACE FUNCTION refuse_control_signer_key_removal()
			RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				RAISE EXCEPTION 'activation verification keys are retained' USING ERRCODE = '23514';
			END;
			$$`).Error; err != nil {
			return err
		}
		// Per row: a tenant purge also runs its DELETE here, and it must pass when it matches
		// nothing.
		if err := tx.Exec(`CREATE OR REPLACE TRIGGER retain_control_signer_keys
			BEFORE DELETE OR UPDATE OF key_id, public_key ON iam_control_activation_signing_keys
			FOR EACH ROW EXECUTE FUNCTION refuse_control_signer_key_removal()`).Error; err != nil {
			return err
		}
		return tx.Exec(`CREATE OR REPLACE TRIGGER retain_control_signer_table
			BEFORE TRUNCATE ON iam_control_activation_signing_keys
			FOR EACH STATEMENT EXECUTE FUNCTION refuse_control_signer_key_removal()`).Error
	case "sqlite":
		for _, stmt := range []string{
			`CREATE TRIGGER IF NOT EXISTS retain_control_signer_keys BEFORE DELETE ON iam_control_activation_signing_keys
				BEGIN SELECT RAISE(ABORT, 'activation verification keys are retained'); END`,
			`CREATE TRIGGER IF NOT EXISTS retain_control_signer_public_key BEFORE UPDATE OF key_id, public_key ON iam_control_activation_signing_keys
				BEGIN SELECT RAISE(ABORT, 'activation verification keys are retained'); END`,
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("activation key registry requires Postgres or SQLite")
	}
}
