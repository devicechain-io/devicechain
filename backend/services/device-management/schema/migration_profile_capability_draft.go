// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewProfileCapabilityDraftSchema())

type profileCapabilityDraftSnapshot struct {
	CapabilityBindingDraft *datatypes.JSON
}

func (profileCapabilityDraftSnapshot) TableName() string { return "device_profiles" }

// NewProfileCapabilityDraftSchema adds nullable draft storage to the existing
// profile table. Published bindings live in the existing version snapshot.
func NewProfileCapabilityDraftSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270123000000",
		Migrate: func(tx *gorm.DB) error {
			snapshot := &profileCapabilityDraftSnapshot{}
			if tx.Migrator().HasColumn(snapshot, "CapabilityBindingDraft") {
				return nil
			}
			return tx.Migrator().AddColumn(snapshot, "CapabilityBindingDraft")
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("profile capability drafts are retained across rolling upgrades")
		},
	}
}
