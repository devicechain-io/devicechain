// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controltest gives service tests the control admission tables that the
// PostgreSQL migrations create. Several of those migrations do nothing on SQLite,
// so a SQLite fixture has to build them itself. Only test files import it.
//
// Pattern-exempt: test support.
package controltest

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
)

// policy is controljournal.Policy with the activation_epoch column both owners read.
type policy struct {
	controljournal.Policy
	ActivationEpoch *int64
}

// activationIdentity and release are the two owners' activation records; both services
// declare them with these columns.
type activationIdentity struct {
	TenantId                                      string `gorm:"primaryKey"`
	Incarnation                                   uint
	PlacementGroup                                int32
	PlacementEpoch, ErasureEpoch, Epoch, Revision int64
	RequestID, Target                             string
	BindingHash                                   []byte
	State                                         string
	PreparedAt                                    time.Time
	CommittedAt, ReleasedAt                       *time.Time
}

func (activationIdentity) TableName() string { return "control_activation_identities" }

type release struct {
	controljournal.ActivationBinding
	BindingHash, ReleaseHash, Authorization []byte
	ReleasedAt                              time.Time
}

func (release) TableName() string { return "control_activation_releases" }

// Tables creates what an admission decision reads for a tenant that was never
// activated: the delivery hold, the policy projection, the pending stage, the
// owner's records and the replaced-unit gates, all empty. Call it on a fresh database, before tenant scoping
// is registered. It has the shape of sqlitetest.Prepare.
func Tables(t testing.TB, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&controljournal.DeliveryHold{}, &policy{}, &controljournal.ActivationStage{},
		&activationIdentity{}, &release{},
		&unitswap.Gate{}); err != nil {
		t.Fatalf("control tables: %v", err)
	}
}
