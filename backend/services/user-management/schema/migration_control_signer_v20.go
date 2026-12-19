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
}

func (controlSignerV20Snapshot) TableName() string { return "iam_control_activation_signing_keys" }

// Public keys are permanent because an owner can still have a release signed
// with one after UM's local evidence is gone. Only the active flag is mutable.
func NewControlSignerV20() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270405000140",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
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
					return tx.Exec(`CREATE OR REPLACE TRIGGER retain_control_signer_keys
						BEFORE DELETE OR TRUNCATE OR UPDATE OF key_id, public_key ON iam_control_activation_signing_keys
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
			})
		},
		Rollback: func(*gorm.DB) error { return errors.New("activation verification keys survive binary rollback") },
	}
}
